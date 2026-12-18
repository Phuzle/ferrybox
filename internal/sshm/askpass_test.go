package sshm

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// fakeNotifier records notifications instead of showing them.
type fakeNotifier struct {
	mu   sync.Mutex
	sent []string
}

func (n *fakeNotifier) Notify(_ context.Context, title, body string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent = append(n.sent, title+": "+body)
	return nil
}

func (n *fakeNotifier) all() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.sent)
}

// eventually polls cond for up to 5 s.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

type wsHost struct{ ws daemon.Workspace }

func (h wsHost) Workspace() daemon.Workspace { return h.ws }
func (h wsHost) DB() *db.DB                  { return nil }
func (h wsHost) Logger() *slog.Logger        { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// shortDir is a temporary folder with a path short enough for a unix
// socket (t.TempDir's can pass macOS's 104 bytes).
func shortDir(t *testing.T) string {
	d, err := os.MkdirTemp("", "fbap")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

type askpassEnv struct {
	a     *Askpass
	st    *store.Memory
	n     *fakeNotifier
	now   time.Time
	nowMu sync.Mutex
	stop  func(context.Context) error
}

func (e *askpassEnv) advance(d time.Duration) {
	e.nowMu.Lock()
	e.now = e.now.Add(d)
	e.nowMu.Unlock()
}

func startAskpass(t *testing.T, hold time.Duration) *askpassEnv {
	t.Helper()
	e := &askpassEnv{st: store.NewMemory(), n: &fakeNotifier{}, now: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)}
	e.a = &Askpass{
		OpenStore:  func(string) (store.Store, error) { return e.st, nil },
		Notifier:   e.n,
		HoldFor:    hold,
		Executable: "/opt/ferrybox/bin/ferrybox",
		Now: func() time.Time {
			e.nowMu.Lock()
			defer e.nowMu.Unlock()
			return e.now
		},
	}
	stop, err := e.a.Start(context.Background(), wsHost{daemon.Workspace{Dir: shortDir(t)}})
	if err != nil {
		t.Fatal(err)
	}
	e.stop = stop
	t.Cleanup(func() { stop(context.Background()) })
	return e
}

func TestClassifyPrompt(t *testing.T) {
	for _, c := range []struct {
		text, ssh string
		want      PromptKind
	}{
		{"root@10.0.0.1's password: ", "", KindPassword},
		{"Password: ", "", KindPassword},
		{"Enter passphrase for key '/home/me/.ssh/id_ed25519': ", "", KindPassphrase},
		{"The authenticity of host 'web (10.0.0.1)' can't be established.\nED25519 key fingerprint is SHA256:abc.\nAre you sure you want to continue connecting (yes/no/[fingerprint])? ", "", KindHostKey},
		{"Allow use of key /x?\nKey fingerprint SHA256:abc.", "confirm", KindConfirm},
		{"Verification code: ", "", KindOther},
	} {
		if got := ClassifyPrompt(c.text, c.ssh); got != c.want {
			t.Errorf("ClassifyPrompt(%q, %q) = %s, want %s", c.text, c.ssh, got, c.want)
		}
	}
}

func TestAskpassEnv(t *testing.T) {
	e := startAskpass(t, time.Hour)
	env := e.a.Env("web\nx", "forward 3\x1b")
	want := []string{
		"SSH_ASKPASS=/opt/ferrybox/bin/ferrybox", "SSH_ASKPASS_REQUIRE=force", "FERRYBOX_ASKPASS=1",
		"FERRYBOX_ASKPASS_SOCKET=" + e.a.sock, "FERRYBOX_ASKPASS_HOST=web x", "FERRYBOX_ASKPASS_JOB=forward 3 ",
	}
	if !slices.Equal(env, want) {
		t.Errorf("Env:\n%q\nwant\n%q", env, want)
	}
	SavePassword(e.st, "web", []byte("hunter2"))
	if strings.Contains(strings.Join(e.a.Env("web", "j"), "\n"), "hunter2") {
		t.Error("the password is in the environment")
	}
}

// A question is held until answered; the answer goes only to helpers with
// the token; a second helper with the same question joins the prompt.
func TestAskpassHoldAnswer(t *testing.T) {
	e := startAskpass(t, time.Hour)
	q := AskRequest{Host: "web", Job: "forward 1 #10", Prompt: "me@web's password: "}
	r1, err := e.a.Ask(q)
	if err != nil || r1.State != StatePending || r1.Kind != KindPassword || r1.ID == "" || r1.Token == "" {
		t.Fatalf("Ask: %+v %v", r1, err)
	}
	q2 := q
	q2.Job = "install #11"
	if r2, _ := e.a.Ask(q2); r2.ID != r1.ID || r2.Token != r1.Token {
		t.Errorf("same question did not join: %+v", r2)
	}
	ps := e.a.Prompts()
	if len(ps) != 1 || ps[0].ID != r1.ID || ps[0].Host != "web" || !ps[0].Expires.Equal(ps[0].Created.Add(time.Hour)) {
		t.Fatalf("Prompts: %+v", ps)
	}
	eventually(t, "the notification", func() bool { return len(e.n.all()) == 1 })
	if n := e.n.all()[0]; !strings.Contains(n, "ferrybox: web") || !strings.Contains(n, "ferrybox prompts answer "+r1.ID) || strings.Contains(n, "#10") {
		t.Errorf("notification %q", n)
	}

	if _, err := e.a.Wait(context.Background(), r1.ID, "wrong", time.Second); !errors.Is(err, ErrNoPrompt) {
		t.Errorf("wrong token: %v", err)
	}
	if res, _ := e.a.Wait(context.Background(), r1.ID, r1.Token, 10*time.Millisecond); res.State != StatePending || res.Answer != "" {
		t.Errorf("wait before the answer: %+v", res)
	}
	got := make(chan AskResponse)
	go func() {
		res, _ := e.a.Wait(context.Background(), r1.ID, r1.Token, time.Minute)
		got <- res
	}()
	if err := e.a.Answer(r1.ID, []byte("s3cret pass"), false); err != nil {
		t.Fatal(err)
	}
	if res := <-got; res.State != StateAnswered || res.Answer != "s3cret pass" {
		t.Errorf("waiter got %+v", res)
	}
	if res, _ := e.a.Wait(context.Background(), r1.ID, r1.Token, time.Second); res.Answer != "s3cret pass" {
		t.Errorf("second helper got %+v", res)
	}
	if len(e.a.Prompts()) != 0 {
		t.Error("answered prompt still listed")
	}
	if err := e.a.Answer(r1.ID, []byte("again"), false); !errors.Is(err, ErrNoPrompt) {
		t.Errorf("answered twice: %v", err)
	}
	if hosts, _ := PasswordHosts(e.st); len(hosts) != 0 {
		t.Errorf("saved without -save: %v", hosts)
	}
}

func TestAskpassAnswerChecks(t *testing.T) {
	e := startAskpass(t, time.Hour)
	hk, _ := e.a.Ask(AskRequest{Host: "web", Job: "j", Prompt: "Are you sure you want to continue connecting (yes/no/[fingerprint])? "})
	for _, bad := range []string{"maybe", "", "YES"} {
		if err := e.a.Answer(hk.ID, []byte(bad), false); err == nil {
			t.Errorf("host key answer %q accepted", bad)
		}
	}
	if err := e.a.Answer(hk.ID, []byte("yes"), true); err == nil {
		t.Error("saved a host key answer")
	}
	if err := e.a.Answer(hk.ID, []byte("SHA256:abc"), false); err != nil {
		t.Errorf("fingerprint answer: %v", err)
	}
	c, _ := e.a.Ask(AskRequest{Host: "web", Job: "j", Prompt: "Allow use of key?", SSHPrompt: "confirm"})
	if c.Kind != KindConfirm || e.a.Answer(c.ID, []byte("sure"), false) == nil {
		t.Errorf("confirm: %+v", c)
	}
	pw, _ := e.a.Ask(AskRequest{Host: "web", Job: "j", Prompt: "Password: "})
	for _, bad := range []string{"a\nb", "a\rb", "a\x00b"} {
		if err := e.a.Answer(pw.ID, []byte(bad), false); err == nil {
			t.Errorf("answer %q accepted", bad)
		}
	}
	// -save keeps it in the store, replacing an older one.
	SavePassword(e.st, "web", []byte("old"))
	if err := e.a.Answer(pw.ID, []byte("new pass"), true); err != nil {
		t.Fatal(err)
	}
	if v, _ := e.st.Get(passwordID("web")); string(v) != "new pass" {
		t.Errorf("saved %q", v)
	}
	if hosts, _ := PasswordHosts(e.st); !slices.Equal(hosts, []string{"web"}) {
		t.Errorf("PasswordHosts %v", hosts)
	}
}

// A saved password answers at once, once per ssh (job); when it is asked
// again (refused), the question is held with a note.
func TestAskpassSavedPassword(t *testing.T) {
	e := startAskpass(t, time.Hour)
	if err := SavePassword(e.st, "web", []byte("hunter2")); err != nil {
		t.Fatal(err)
	}
	q := AskRequest{Host: "web", Job: "forward 1 #10", Prompt: "Password: "}
	if r, _ := e.a.Ask(q); r.State != StateAnswered || r.Answer != "hunter2" {
		t.Fatalf("saved password not used: %+v", r)
	}
	r, _ := e.a.Ask(q)
	if r.State != StatePending || r.Answer != "" {
		t.Fatalf("saved password offered twice: %+v", r)
	}
	if ps := e.a.Prompts(); len(ps) != 1 || ps[0].Note != "the saved password was refused" {
		t.Errorf("prompts %+v", ps)
	}
	q.Job = "forward 1 #12"
	if r, _ := e.a.Ask(q); r.State != StateAnswered || r.Answer != "hunter2" {
		t.Errorf("new ssh did not get the saved password: %+v", r)
	}
	// Other hosts and kinds never get it.
	if r, _ := e.a.Ask(AskRequest{Host: "db", Job: "x", Prompt: "Password: "}); r.State != StatePending {
		t.Errorf("db got %+v", r)
	}
	if r, _ := e.a.Ask(AskRequest{Host: "web", Job: "y", Prompt: "Enter passphrase for key: "}); r.State != StatePending {
		t.Errorf("passphrase got %+v", r)
	}
	if err := DeletePassword(e.st, "web"); err != nil {
		t.Fatal(err)
	}
	if err := DeletePassword(e.st, "web"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("delete twice: %v", err)
	}
	for _, bad := range []string{"", "a b", strings.Repeat("h", MaxPasswordHost+1)} {
		if SavePassword(e.st, bad, []byte("x")) == nil {
			t.Errorf("host %q accepted", bad)
		}
	}
	if SavePassword(e.st, "web", []byte("two\nlines")) == nil || SavePassword(e.st, "web", nil) == nil {
		t.Error("bad password accepted")
	}
}

// Dismissed or expired: the ssh fails, and the same question for the host
// fails at once (no new notification) until hold_for passes.
func TestAskpassDismissExpire(t *testing.T) {
	e := startAskpass(t, time.Hour)
	q := AskRequest{Host: "web", Job: "j", Prompt: "Password: "}
	r, _ := e.a.Ask(q)
	if err := e.a.Dismiss(r.ID); err != nil {
		t.Fatal(err)
	}
	if res, _ := e.a.Wait(context.Background(), r.ID, r.Token, time.Second); res.State != StateDismissed {
		t.Errorf("after dismiss: %+v", res)
	}
	eventually(t, "one notification", func() bool { return len(e.n.all()) == 1 })
	if again, _ := e.a.Ask(q); again.State != StateDismissed {
		t.Errorf("asked again after dismiss: %+v", again)
	}
	if other, _ := e.a.Ask(AskRequest{Host: "db", Job: "j", Prompt: "Password: "}); other.State != StatePending {
		t.Errorf("another host held back: %+v", other)
	}
	e.advance(time.Hour + time.Second)
	if again, _ := e.a.Ask(q); again.State != StatePending {
		t.Errorf("after hold_for: %+v", again)
	}
	if err := e.a.Dismiss("nope"); !errors.Is(err, ErrNoPrompt) {
		t.Errorf("dismiss unknown: %v", err)
	}

	short := startAskpass(t, 50*time.Millisecond)
	r, _ = short.a.Ask(q)
	if res, _ := short.a.Wait(context.Background(), r.ID, r.Token, 5*time.Second); res.State != StateExpired {
		t.Errorf("not expired: %+v", res)
	}
	if again, _ := short.a.Ask(q); again.State != StateDismissed {
		t.Errorf("asked again after expiry: %+v", again)
	}
}

func TestAskpassStopAndNone(t *testing.T) {
	e := startAskpass(t, time.Hour)
	if r, _ := e.a.Ask(AskRequest{Host: "web", Job: "j", Prompt: "Confirm user presence for key ED25519-SK", SSHPrompt: "none"}); r.State != StateAnswered {
		t.Errorf("none: %+v", r)
	}
	eventually(t, "the none notification", func() bool { return len(e.n.all()) == 1 })
	r, _ := e.a.Ask(AskRequest{Host: "web", Job: "j", Prompt: "Password: "})
	e.stop(context.Background())
	if res, _ := e.a.Wait(context.Background(), r.ID, r.Token, time.Second); res.State != StateStopped {
		t.Errorf("after stop: %+v", res)
	}
	var before Askpass
	if _, err := before.Ask(AskRequest{Prompt: "x"}); !errors.Is(err, errNotStarted) {
		t.Errorf("before start: %v", err)
	}
	if _, err := e.a.Ask(AskRequest{Prompt: strings.Repeat("x", 5000)}); err == nil {
		t.Error("long prompt accepted")
	}
}

// serveAskpass serves a's routes on a unix socket, as the daemon does.
func serveAskpass(t *testing.T, a *Askpass) string {
	t.Helper()
	sock := a.sock
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: api.NewHandler(statusBackend{}, a.Routes()...)}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return sock
}

// The askpass helper, as ssh runs it: asks the daemon over the socket,
// waits, and prints the answer (never in argv or env).
func TestAskpassHelper(t *testing.T) {
	e := startAskpass(t, time.Hour)
	serveAskpass(t, e.a)
	run := func(env map[string]string, args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := RunAskpassHelper(args, func(k string) string { return env[k] }, &out, &errOut)
		return code, out.String(), errOut.String()
	}
	envFor := func(host string) map[string]string {
		m := map[string]string{}
		for _, kv := range e.a.Env(host, "forward 1") {
			k, v, _ := strings.Cut(kv, "=")
			m[k] = v
		}
		return m
	}

	type result struct {
		code     int
		out, err string
	}
	answerFirst := func(answer string, dismiss bool) {
		eventually(t, "a prompt", func() bool { return len(e.a.Prompts()) == 1 })
		p := e.a.Prompts()[0]
		if dismiss {
			e.a.Dismiss(p.ID)
		} else if err := e.a.Answer(p.ID, []byte(answer), false); err != nil {
			t.Error(err)
		}
	}

	// A password: held, answered, printed for ssh.
	done := make(chan result)
	go func() {
		c, o, er := run(envFor("web"), "me@web's password: ")
		done <- result{c, o, er}
	}()
	answerFirst("pa ss", false)
	if r := <-done; r.code != 0 || r.out != "pa ss\n" {
		t.Errorf("password: %+v", r)
	}

	// Through the socket API: the listing shows it, no answer in it.
	go func() {
		c, o, er := run(envFor("db"), "Password: ")
		done <- result{c, o, er}
	}()
	eventually(t, "a prompt", func() bool { return len(e.a.Prompts()) == 1 })
	var list PromptsResponse
	cl := api.NewSocketClient(e.a.sock)
	if err := cl.Get(context.Background(), "/v1/prompts", &list); err != nil || len(list.Prompts) != 1 || list.Prompts[0].Host != "db" || !strings.HasPrefix(list.Prompts[0].Job, "forward 1 #") {
		t.Fatalf("GET /v1/prompts: %+v %v", list, err)
	}
	id := list.Prompts[0].ID
	if err := cl.Do(context.Background(), http.MethodPost, "/v1/prompts/"+id+"/answer", AnswerRequest{Answer: "x\ny"}, nil); err == nil {
		t.Error("two-line answer accepted")
	}
	if err := cl.Do(context.Background(), http.MethodPost, "/v1/prompts/"+id+"/dismiss", nil, nil); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.code != 1 || r.out != "" || !strings.Contains(r.err, "dismissed") {
		t.Errorf("dismissed: %+v", r)
	}
	var se *api.StatusError
	if err := cl.Do(context.Background(), http.MethodPost, "/v1/prompts/"+id+"/answer", AnswerRequest{Answer: "late"}, nil); !errors.As(err, &se) || se.Code != http.StatusNotFound {
		t.Errorf("answer after dismiss: %v", err)
	}
	// The listing is socket-only: not on the HTTP address.
	h := api.NewHTTPHandler(statusBackend{}, e.a.Routes()...)
	rec := &recorder{header: http.Header{}}
	req, _ := http.NewRequest(http.MethodGet, "/v1/prompts", nil)
	h.ServeHTTP(rec, req)
	if rec.code != http.StatusNotFound {
		t.Errorf("GET /v1/prompts on HTTP: %d", rec.code)
	}

	// A confirm question: the exit status is the answer.
	confirm := envFor("web")
	confirm["SSH_ASKPASS_PROMPT"] = "confirm"
	go func() {
		c, o, er := run(confirm, "Allow use of key?")
		done <- result{c, o, er}
	}()
	answerFirst("yes", false)
	if r := <-done; r.code != 0 || r.out != "" {
		t.Errorf("confirm yes: %+v", r)
	}
	go func() {
		c, o, er := run(confirm, "Allow use of key again?")
		done <- result{c, o, er}
	}()
	answerFirst("no", false)
	if r := <-done; r.code != 1 {
		t.Errorf("confirm no: %+v", r)
	}

	// No daemon: fails, prints nothing.
	if c, o, _ := run(map[string]string{AskpassSocketEnv: filepath.Join(shortDir(t), "none.sock")}, "Password: "); c != 1 || o != "" {
		t.Errorf("no daemon: %d %q", c, o)
	}
	if c, _, _ := run(map[string]string{}, "Password: "); c != 1 {
		t.Errorf("no socket env: %d", c)
	}
}

type recorder struct {
	header http.Header
	code   int
}

func (r *recorder) Header() http.Header { return r.header }
func (r *recorder) Write(b []byte) (int, error) {
	if r.code == 0 {
		r.code = 200
	}
	return len(b), nil
}
func (r *recorder) WriteHeader(c int) { r.code = c }
