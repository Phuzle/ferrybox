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
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// fakeNotifier records notifications instead of showing them.
type fakeNotifier struct {
	mu        sync.Mutex
	sent      []string
	events    []notify.Event
	dismissed []string // keys from DismissKey
}

func (n *fakeNotifier) Post(_ context.Context, e notify.Event) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent = append(n.sent, e.Title+": "+e.Body)
	n.events = append(n.events, e)
	return nil
}

func (n *fakeNotifier) DismissKey(_ context.Context, key string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.dismissed = append(n.dismissed, key)
	return nil
}

func (n *fakeNotifier) dismissedKeys() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.dismissed)
}

func (n *fakeNotifier) kinds() []notify.Kind {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []notify.Kind
	for _, e := range n.events {
		out = append(out, e.Kind)
	}
	return out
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
	pid   int
}

func (e *askpassEnv) advance(d time.Duration) {
	e.nowMu.Lock()
	e.now = e.now.Add(d)
	e.nowMu.Unlock()
}

// register registers a fake ssh for host and returns its pid.
func (e *askpassEnv) register(host, job string) (int, *AskpassRun) {
	e.pid++
	r := e.a.Prepare(host, job)
	// Started reads the real process; a fake pid is registered directly.
	e.a.mu.Lock()
	r.pid = e.pid
	e.a.runs[e.pid] = r
	e.a.mu.Unlock()
	return e.pid, r
}

// testSettings is ssh -G for the tests: host H logs in as "me" to
// H.example.net.
func testSettings(_ context.Context, host string) (map[string]string, error) {
	return map[string]string{"user": "me", "hostname": host + ".example.net", "hostkeyalias": "none"}, nil
}

func startAskpass(t *testing.T, hold time.Duration) *askpassEnv {
	t.Helper()
	e := &askpassEnv{st: store.NewMemory(), n: &fakeNotifier{}, now: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC), pid: 90000}
	e.a = &Askpass{
		OpenStore:  func(string) (store.Store, error) { return e.st, nil },
		Notify:     e.n,
		HoldFor:    hold,
		Executable: "/opt/ferrybox/bin/ferrybox",
		Settings:   testSettings,
		SweepEvery: time.Hour,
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

// A new hold_for is for the questions asked from then on.
func TestAskpassHoldForChanges(t *testing.T) {
	e := startAskpass(t, time.Hour)
	held := func(job string) time.Duration {
		t.Helper()
		pid, _ := e.register("web", job)
		r, err := e.a.Ask(pid, true, AskRequest{Prompt: "The authenticity of " + job + " (yes/no)? "})
		if err != nil {
			t.Fatal(err)
		}
		e.a.mu.Lock()
		defer e.a.mu.Unlock()
		return e.a.prompts[r.ID].Expires.Sub(e.a.prompts[r.ID].Created)
	}
	if d := held("one"); d != time.Hour {
		t.Errorf("at first: %v", d)
	}
	for hold, want := range map[string]time.Duration{"4h": 4 * time.Hour, "": DefaultHoldFor, "72h": 72 * time.Hour} {
		e.a.SettingsChanged(daemon.Config{HoldFor: hold})
		if d := held("hold " + hold); d != want {
			t.Errorf("hold_for %q: %v, want %v", hold, d, want)
		}
	}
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

func TestPromptTarget(t *testing.T) {
	for _, c := range []struct{ text, user, host string }{
		{"me@web.example.net's password: ", "me", "web.example.net"},
		{"a@b@10.0.0.1's password: ", "a@b", "10.0.0.1"},
		{"me@::1's password: ", "me", "::1"},
		{"(me@web) Password: ", "me", "web"},
		{"Password: ", "", ""},
		{"me@web's password: and more", "", ""},
		{"Enter passphrase for me@web's password: ", "", ""},
	} {
		if u, h := PromptTarget(c.text); u != c.user || h != c.host {
			t.Errorf("PromptTarget(%q) = %q %q", c.text, u, h)
		}
	}
	if got := cleanPrompt("a\x1b[31mred\x07\tb‮c\nd\x9b"); got != "a?[31mred? b?c\nd?" {
		t.Errorf("cleanPrompt %q", got)
	}
}

func TestAskpassEnv(t *testing.T) {
	e := startAskpass(t, time.Hour)
	_, run := e.register("web", "forward 3")
	want := []string{"SSH_ASKPASS=/opt/ferrybox/bin/ferrybox", "SSH_ASKPASS_REQUIRE=force", "FERRYBOX_ASKPASS=1", "FERRYBOX_ASKPASS_SOCKET=" + e.a.sock}
	if env := run.Env(); !slices.Equal(env, want) {
		t.Errorf("Env:\n%q\nwant\n%q", env, want)
	}
	SavePassword(e.st, "web", []byte("hunter2"))
	if strings.Contains(strings.Join(run.Env(), "\n"), "hunter2") {
		t.Error("the password is in the environment")
	}
	// Nil-safe for an Askpass that is not set.
	var none *Askpass
	r := none.Prepare("web", "x")
	r.Started(5)
	if r.Env() != nil || r.Waiting() {
		t.Error("nil run")
	}
	r.Done(false)
	// Unregistered pids get nothing.
	if _, err := e.a.Ask(4242, true, AskRequest{Prompt: "me@web.example.net's password: "}); !errors.Is(err, ErrNotOurSSH) {
		t.Errorf("unregistered: %v", err)
	}
	pid, run2 := e.register("web", "y")
	run2.Done(false)
	if _, err := e.a.Ask(pid, true, AskRequest{Prompt: "x"}); !errors.Is(err, ErrNotOurSSH) {
		t.Errorf("after Done: %v", err)
	}
}

// A question is held until answered; the answer goes only to helpers with
// a token; a second ssh with the same question joins the prompt with its
// own token.
func TestAskpassHoldAnswer(t *testing.T) {
	e := startAskpass(t, time.Hour)
	pid1, run1 := e.register("web", "forward 1")
	pid2, _ := e.register("web", "install")
	q := AskRequest{Prompt: "me@web.example.net's password: "}
	r1, err := e.a.Ask(pid1, true, q)
	if err != nil || r1.State != StatePending || r1.Kind != KindPassword || r1.ID == "" || r1.Token == "" {
		t.Fatalf("Ask: %+v %v", r1, err)
	}
	if !run1.Waiting() {
		t.Error("run not waiting")
	}
	r2, _ := e.a.Ask(pid2, true, q)
	if r2.ID != r1.ID || r2.Token == r1.Token || r2.Token == "" {
		t.Errorf("same question: %+v vs %+v", r2, r1)
	}
	ps := e.a.Prompts()
	if len(ps) != 1 || ps[0].ID != r1.ID || ps[0].Host != "web" || ps[0].Job != "forward 1" || !ps[0].Expires.Equal(ps[0].Created.Add(time.Hour)) {
		t.Fatalf("Prompts: %+v", ps)
	}
	eventually(t, "the notification", func() bool { return len(e.n.all()) == 1 })
	if n := e.n.all()[0]; !strings.Contains(n, "ferrybox: web") || !strings.Contains(n, "ferrybox prompts answer "+r1.ID) || strings.Contains(n, "example.net") {
		t.Errorf("notification %q", n)
	}

	for _, bad := range []string{"", "wrong", r1.Token[:len(r1.Token)-1]} {
		if _, err := e.a.Wait(context.Background(), r1.ID, bad, time.Second); !errors.Is(err, ErrNoPrompt) {
			t.Errorf("token %q: %v", bad, err)
		}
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
	if res, _ := e.a.Wait(context.Background(), r1.ID, r2.Token, time.Second); res.Answer != "s3cret pass" {
		t.Errorf("second helper got %+v", res)
	}
	if len(e.a.Prompts()) != 0 || run1.Waiting() {
		t.Error("answered prompt still listed")
	}
	// Its notification is dismissed with it.
	// (Twice is fine: notify dismisses again if it sees the prompt done.)
	eventually(t, "the notification dismissed", func() bool { return slices.Contains(e.n.dismissedKeys(), "prompt:"+r1.ID) })
	if err := e.a.Answer(r1.ID, []byte("again"), false); !errors.Is(err, ErrNoPrompt) {
		t.Errorf("answered twice: %v", err)
	}
	if hosts, _ := PasswordHosts(e.st); len(hosts) != 0 {
		t.Errorf("saved without -save: %v", hosts)
	}
}

func TestAskpassAnswerChecks(t *testing.T) {
	e := startAskpass(t, time.Hour)
	pid, _ := e.register("web", "j")
	hk, _ := e.a.Ask(pid, true, AskRequest{Prompt: "Are you sure you want to continue connecting (yes/no/[fingerprint])? "})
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
	c, _ := e.a.Ask(pid, true, AskRequest{Prompt: "Allow use of key?", SSHPrompt: "confirm"})
	if c.Kind != KindConfirm || e.a.Answer(c.ID, []byte("sure"), false) == nil {
		t.Errorf("confirm: %+v", c)
	}
	pw, _ := e.a.Ask(pid, true, AskRequest{Prompt: "me@web.example.net's password: "})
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

// T-31 item 1: only the host's own ssh, asking for the user and host ssh -G
// gives, gets the saved password or may save one. A jump host's question
// (a hop under the registered ssh) or one naming another user or host is
// held, and -save is refused.
func TestAskpassSavedPasswordOnlyForTheHost(t *testing.T) {
	e := startAskpass(t, time.Hour)
	SavePassword(e.st, "web", []byte("hunter2"))
	pid, _ := e.register("web", "forward 1")
	for _, c := range []struct {
		prompt string
		direct bool
		note   string
	}{
		{"me@jumpbox's password: ", false, "jump host"},
		{"me@web.example.net's password: ", false, "jump host"}, // a hop, whatever it says
		{"root@web.example.net's password: ", true, "another user or host"},
		{"me@evil.example.net's password: ", true, "another user or host"},
		{"Password: ", true, "another user or host"},
	} {
		r, err := e.a.Ask(pid, c.direct, AskRequest{Prompt: c.prompt})
		if err != nil || r.State != StatePending || r.Answer != "" {
			t.Fatalf("%q direct=%v got %+v %v", c.prompt, c.direct, r, err)
		}
		var p PromptView
		for _, v := range e.a.Prompts() {
			if v.ID == r.ID {
				p = v
			}
		}
		if !strings.Contains(p.Note, c.note) {
			t.Errorf("%q note %q", c.prompt, p.Note)
		}
		if err := e.a.Answer(r.ID, []byte("jump pass"), true); err == nil || !strings.Contains(err.Error(), "not saved") {
			t.Errorf("%q: -save accepted: %v", c.prompt, err)
		}
		e.a.Answer(r.ID, []byte("jump pass"), false)
	}
	if v, _ := e.st.Get(passwordID("web")); string(v) != "hunter2" {
		t.Errorf("saved password changed to %q", v)
	}
	// The host's own question gets it; HostKeyAlias counts as the host.
	if r, _ := e.a.Ask(pid, true, AskRequest{Prompt: "me@web.example.net's password: "}); r.Answer != "hunter2" {
		t.Errorf("own question: %+v", r)
	}
	e.a.Settings = func(context.Context, string) (map[string]string, error) {
		return map[string]string{"user": "me", "hostname": "10.1.1.1", "hostkeyalias": "webalias"}, nil
	}
	pid2, _ := e.register("web", "forward 2")
	if r, _ := e.a.Ask(pid2, true, AskRequest{Prompt: "(me@webalias) Password: "}); r.Answer != "hunter2" {
		t.Errorf("alias, keyboard-interactive: %+v", r)
	}
}

// A saved password answers at once, once per ssh; a server's refusal is
// remembered (T-31 item 3): not offered again, to this ssh or the next,
// until another password is saved.
func TestAskpassSavedPasswordRefused(t *testing.T) {
	e := startAskpass(t, time.Hour)
	SavePassword(e.st, "web", []byte("hunter2"))
	q := AskRequest{Prompt: "me@web.example.net's password: "}
	pid, _ := e.register("web", "forward 1")
	if r, _ := e.a.Ask(pid, true, q); r.State != StateAnswered || r.Answer != "hunter2" {
		t.Fatalf("saved password not used: %+v", r)
	}
	r, _ := e.a.Ask(pid, true, q)
	if r.State != StatePending || r.Answer != "" {
		t.Fatalf("saved password offered twice: %+v", r)
	}
	if ps := e.a.Prompts(); len(ps) != 1 || !strings.Contains(ps[0].Note, "refused") {
		t.Errorf("prompts %+v", ps)
	}
	e.a.Dismiss(r.ID)
	e.advance(2 * time.Hour) // past the dismissal

	// The next ssh (a forward's restart) does not try it again.
	pid2, _ := e.register("web", "forward 1")
	r, _ = e.a.Ask(pid2, true, q)
	if r.State != StatePending || r.Answer != "" {
		t.Fatalf("refused password retried: %+v", r)
	}
	e.a.Dismiss(r.ID)
	e.advance(2 * time.Hour)

	// Another password saved: offered again.
	SavePassword(e.st, "web", []byte("correct"))
	pid3, _ := e.register("web", "forward 1")
	if r, _ := e.a.Ask(pid3, true, q); r.Answer != "correct" {
		t.Errorf("new saved password: %+v", r)
	}
	// Other hosts and kinds never get it.
	pid4, _ := e.register("db", "x")
	if r, _ := e.a.Ask(pid4, true, AskRequest{Prompt: "me@db.example.net's password: "}); r.State != StatePending {
		t.Errorf("db got %+v", r)
	}
	if r, _ := e.a.Ask(pid3, true, AskRequest{Prompt: "Enter passphrase for key: "}); r.State != StatePending {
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
// fails at once (checked before the saved password) until hold_for passes.
// Expiry follows the wall clock.
func TestAskpassDismissExpire(t *testing.T) {
	e := startAskpass(t, time.Hour)
	pid, _ := e.register("web", "j")
	q := AskRequest{Prompt: "me@web.example.net's password: "}
	r, _ := e.a.Ask(pid, true, q)
	if err := e.a.Dismiss(r.ID); err != nil {
		t.Fatal(err)
	}
	if res, _ := e.a.Wait(context.Background(), r.ID, r.Token, time.Second); res.State != StateDismissed {
		t.Errorf("after dismiss: %+v", res)
	}
	eventually(t, "one notification", func() bool { return len(e.n.all()) == 1 })
	SavePassword(e.st, "web", []byte("hunter2"))
	if again, _ := e.a.Ask(pid, true, q); again.State != StateDismissed || again.Answer != "" {
		t.Errorf("asked again after dismiss: %+v", again)
	}
	pidDB, _ := e.register("db", "j")
	if other, _ := e.a.Ask(pidDB, true, AskRequest{Prompt: "Password: "}); other.State != StatePending {
		t.Errorf("another host held back: %+v", other)
	}
	e.advance(time.Hour + time.Second)
	if again, _ := e.a.Ask(pid, true, q); again.State != StateAnswered {
		t.Errorf("after hold_for: %+v", again)
	}
	if err := e.a.Dismiss("nope"); !errors.Is(err, ErrNoPrompt) {
		t.Errorf("dismiss unknown: %v", err)
	}

	// Expiry: by the wall clock, at the next sweep.
	pidX, _ := e.register("x", "j")
	r, _ = e.a.Ask(pidX, true, AskRequest{Prompt: "Verification code: "})
	e.a.sweep() // db's prompt (an hour old) expires, x's not
	if ps := e.a.Prompts(); len(ps) != 1 || ps[0].ID != r.ID {
		t.Fatalf("after the first sweep: %+v", ps)
	}
	e.advance(time.Hour)
	e.a.sweep()
	if res, _ := e.a.Wait(context.Background(), r.ID, r.Token, time.Second); res.State != StateExpired {
		t.Errorf("not expired: %+v", res)
	}
	eventually(t, "expired prompt's notification dismissed", func() bool { return slices.Contains(e.n.dismissedKeys(), "prompt:"+r.ID) })
	if again, _ := e.a.Ask(pidX, true, AskRequest{Prompt: "Verification code: "}); again.State != StateDismissed {
		t.Errorf("asked again after expiry: %+v", again)
	}
}

func TestAskpassStopAndNone(t *testing.T) {
	e := startAskpass(t, time.Hour)
	pid, _ := e.register("web", "j")
	if r, _ := e.a.Ask(pid, true, AskRequest{Prompt: "Confirm user presence for key ED25519-SK \x1b]0;pwn\x07", SSHPrompt: "none"}); r.State != StateAnswered {
		t.Errorf("none: %+v", r)
	}
	eventually(t, "the none notification", func() bool { return len(e.n.all()) == 1 })
	if n := e.n.all()[0]; strings.Contains(n, "ED25519") || strings.Contains(n, "pwn") {
		t.Errorf("prompt text in the notification: %q", n)
	}
	r, _ := e.a.Ask(pid, true, AskRequest{Prompt: "me@web.example.net's password: "})
	e.stop(context.Background())
	if res, _ := e.a.Wait(context.Background(), r.ID, r.Token, time.Second); res.State != StateStopped {
		t.Errorf("after stop: %+v", res)
	}
	var before Askpass
	if _, err := before.Ask(1, true, AskRequest{Prompt: "x"}); !errors.Is(err, errNotStarted) {
		t.Errorf("before start: %v", err)
	}
	if _, err := e.a.Ask(pid, true, AskRequest{Prompt: strings.Repeat("x", 5000)}); err == nil {
		t.Error("long prompt accepted")
	}
}

// serveAskpass serves a's routes on a unix socket, as the daemon does
// (with the connection in the request context).
func serveAskpass(t *testing.T, a *Askpass) string {
	t.Helper()
	sock := a.sock
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: api.NewHandler(statusBackend{}, a.Routes()...), ConnContext: api.ConnContext}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return sock
}

// The kernel's peer pid, and a process's parent.
func TestPeerPID(t *testing.T) {
	dir := shortDir(t)
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := net.Dial("unix", filepath.Join(dir, "s"))
		if err == nil {
			time.Sleep(time.Second)
			c.Close()
		}
	}()
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	pid, err := PeerPID(c)
	if err != nil || pid != os.Getpid() {
		t.Fatalf("PeerPID = %d %v, want %d", pid, err, os.Getpid())
	}
	me, err := procInfo(os.Getpid())
	if err != nil || me.ppid != os.Getppid() || me.name == "" {
		t.Fatalf("procInfo = %+v %v, want ppid %d", me, err, os.Getppid())
	}
	if again, _ := procInfo(os.Getpid()); again.startID != me.startID {
		t.Errorf("start stamp changed: %d then %d", me.startID, again.startID)
	}
	if d := time.Since(me.start); d < 0 || d > time.Hour {
		t.Errorf("started %v ago", d)
	}
	// A child started now has a later start, and another stamp.
	child := exec.Command("sleep", "5")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer child.Process.Kill()
	ci, err := procInfo(child.Process.Pid)
	if err != nil || ci.ppid != os.Getpid() || ci.startID == me.startID || ci.start.Before(me.start) {
		t.Errorf("child procInfo = %+v %v", ci, err)
	}

	// S1: a client that started after its connection was accepted (a
	// reused pid) is refused, and so is one with no accept time.
	a := &Askpass{}
	if _, _, err := a.whoAsks(c, me.start.Add(-time.Second)); err == nil || !strings.Contains(err.Error(), "reused pid") {
		t.Errorf("late client: %v", err)
	}
	if _, _, err := a.whoAsks(c, time.Time{}); !errors.Is(err, ErrNotOurSSH) {
		t.Errorf("no accept time: %v", err)
	}
	// N5: not under ssh: refused at once.
	start := time.Now()
	if _, _, err := a.whoAsks(c, time.Now()); !errors.Is(err, ErrNotOurSSH) || time.Since(start) > time.Second {
		t.Errorf("not under ssh: %v after %v", err, time.Since(start))
	}
	// Started records the real start stamp.
	e := startAskpass(t, time.Hour)
	run := e.a.Prepare("web", "x")
	run.Started(child.Process.Pid)
	if run.startID != ci.startID || e.a.runs[child.Process.Pid] != run {
		t.Errorf("Started: %d, want %d", run.startID, ci.startID)
	}
	run.Done(false)
	if e.a.runs[child.Process.Pid] != nil {
		t.Error("Done kept the run")
	}
	gone := e.a.Prepare("web", "x")
	gone.Started(1 << 30) // no such process: not registered
	if gone.pid != 0 {
		t.Error("registered a pid it could not identify")
	}
}

// The askpass helper, as ssh runs it: asks the daemon over the socket,
// waits, and prints the answer (never in argv or env). A client that is not
// under a registered ssh gets 403 and nothing else (T-31 item 2).
func TestAskpassHelper(t *testing.T) {
	e := startAskpass(t, time.Hour)
	serveAskpass(t, e.a)
	env := map[string]string{AskpassSocketEnv: e.a.sock}
	run := func(env map[string]string, args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := RunAskpassHelper(args, func(k string) string { return env[k] }, &out, &errOut)
		return code, out.String(), errOut.String()
	}

	// The real check: this test process is no ssh's helper.
	SavePassword(e.st, "web", []byte("hunter2"))
	e.register("web", "forward 1")
	if c, o, er := run(env, "me@web.example.net's password: "); c != 1 || o != "" || !strings.Contains(er, "only the ssh runs of the daemon") {
		t.Errorf("unregistered client: %d %q %q", c, o, er)
	}
	cl := api.NewSocketClient(e.a.sock)
	var se *api.StatusError
	if err := cl.Do(context.Background(), http.MethodPost, "/v1/askpass", AskRequest{Prompt: "me@web.example.net's password: "}, nil); !errors.As(err, &se) || se.Code != http.StatusForbidden {
		t.Errorf("direct POST: %v", err)
	}
	if err := cl.Do(context.Background(), http.MethodPost, "/v1/askpass", map[string]string{"prompt": "x", "host": "web"}, nil); err == nil {
		t.Error("host in the request accepted")
	}

	// As the helper of a registered ssh.
	var mu sync.Mutex
	asker := 0
	e.a.peer = func(net.Conn) (int, bool, error) {
		mu.Lock()
		defer mu.Unlock()
		if asker == 0 {
			return 0, false, ErrNotOurSSH
		}
		return asker, true, nil
	}
	pidDB, _ := e.register("db", "forward 2")
	mu.Lock()
	asker = pidDB
	mu.Unlock()

	type result struct {
		code     int
		out, err string
	}
	answerFirst := func(answer string) {
		eventually(t, "a prompt", func() bool { return len(e.a.Prompts()) == 1 })
		if err := e.a.Answer(e.a.Prompts()[0].ID, []byte(answer), false); err != nil {
			t.Error(err)
		}
	}
	done := make(chan result)
	go func() {
		c, o, er := run(env, "me@db.example.net's password: ")
		done <- result{c, o, er}
	}()
	answerFirst("pa ss")
	if r := <-done; r.code != 0 || r.out != "pa ss\n" {
		t.Errorf("password: %+v", r)
	}

	// Through the socket API: the listing shows it, no answer in it.
	go func() {
		c, o, er := run(env, "Verification code: ")
		done <- result{c, o, er}
	}()
	eventually(t, "a prompt", func() bool { return len(e.a.Prompts()) == 1 })
	var list PromptsResponse
	if err := cl.Get(context.Background(), "/v1/prompts", &list); err != nil || len(list.Prompts) != 1 || list.Prompts[0].Host != "db" || list.Prompts[0].Job != "forward 2" {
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
	if err := cl.Do(context.Background(), http.MethodPost, "/v1/prompts/"+id+"/answer", AnswerRequest{Answer: "late"}, nil); !errors.As(err, &se) || se.Code != http.StatusNotFound {
		t.Errorf("answer after dismiss: %v", err)
	}
	// The helper's routes are socket-only: not on the HTTP address. (The
	// prompts listing is on HTTP for the dashboard, with its own rules:
	// askpass_dashboard_test.go.)
	h := api.NewHTTPHandler(statusBackend{}, e.a.Routes()...)
	for _, path := range []string{"/v1/askpass", "/v1/askpass/" + id + "/wait"} {
		rec := &recorder{header: http.Header{}}
		req, _ := http.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
		h.ServeHTTP(rec, req)
		if rec.code != http.StatusNotFound {
			t.Errorf("POST %s on HTTP: %d", path, rec.code)
		}
	}

	// A confirm question: the exit status is the answer.
	confirm := map[string]string{AskpassSocketEnv: e.a.sock, "SSH_ASKPASS_PROMPT": "confirm"}
	go func() {
		c, o, er := run(confirm, "Allow use of key?")
		done <- result{c, o, er}
	}()
	answerFirst("yes")
	if r := <-done; r.code != 0 || r.out != "" {
		t.Errorf("confirm yes: %+v", r)
	}
	go func() {
		c, o, er := run(confirm, "Allow use of key again?")
		done <- result{c, o, er}
	}()
	answerFirst("no")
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

// S2, T-37: an ssh that got the saved password and whose stderr shows the
// server refused it marks it refused for the next ssh; one that ended
// without that evidence (a network drop, a stop mid-login, a second factor
// left unanswered) does not; saving another password clears it.
func TestAskpassRefusedAcrossRestarts(t *testing.T) {
	e := startAskpass(t, time.Hour)
	SavePassword(e.st, "web", []byte("hunter2"))
	q := AskRequest{Prompt: "me@web.example.net's password: "}
	pid, run := e.register("web", "forward 1")
	if r, _ := e.a.Ask(pid, true, q); r.Answer != "hunter2" {
		t.Fatalf("first: %+v", r)
	}
	run.Done(false) // logged in, or no evidence either way
	for _, why := range []string{"network drop", "stopped mid-login", "second factor unanswered"} {
		pid, run = e.register("web", "forward 1")
		if r, _ := e.a.Ask(pid, true, q); r.Answer != "hunter2" {
			t.Fatalf("after a run that ended without a refusal (%s): %+v", why, r)
		}
		run.Done(false)
	}
	pid, run = e.register("web", "forward 1")
	e.a.Ask(pid, true, q)
	run.Done(true) // "Permission denied" after the one try
	for i := 0; i < 3; i++ {
		pid, run = e.register("web", "forward 1")
		r, _ := e.a.Ask(pid, true, q)
		if r.State != StatePending || r.Answer != "" || !strings.Contains(noteOf(e.a, r.ID), "refused earlier") {
			t.Fatalf("restart %d resent the refused password: %+v", i, r)
		}
		e.a.Dismiss(r.ID)
		e.advance(2 * time.Hour)
		run.Done(true)
	}
	// A run that did not get the saved password marks nothing.
	pid, run = e.register("web", "forward 1")
	run.Done(true)
	SavePassword(e.st, "web", []byte("new one"))
	pid, _ = e.register("web", "forward 1")
	if r, _ := e.a.Ask(pid, true, q); r.Answer != "new one" {
		t.Errorf("after saving another: %+v", r)
	}
}

// LoginLines: what in ssh's stderr counts as the server refusing the login.
func TestLoginLines(t *testing.T) {
	for _, c := range []struct {
		name  string
		lines []string
		want  bool
	}{
		{"authenticated", []string{"Authenticated to web ([10.0.0.1]:22) using \"password\"."}, false},
		{"gave up", []string{"me@web: Permission denied (publickey,password)."}, true},
		{"wrong password", []string{"Permission denied, please try again."}, true},
		{"server hung up", []string{"Received disconnect from 10.0.0.1 port 22:2: Too many authentication failures", "Disconnected from 10.0.0.1 port 22"}, true},
		{"network drop", []string{"Connection closed by 10.0.0.1 port 22"}, false},
		{"timeout", []string{"ssh: connect to host web port 22: Operation timed out"}, false},
		{"stopped", nil, false},
		{"second factor refused", []string{
			"Authenticated using \"password\" with partial success.",
			"me@web: Permission denied (keyboard-interactive).",
		}, false},
	} {
		var l LoginLines
		for _, s := range c.lines {
			l.Line(s)
		}
		if got := l.Refused(); got != c.want {
			t.Errorf("%s: Refused() = %v, want %v", c.name, got, c.want)
		}
	}
}

// N4: a dismissal holds back the same user@host's question only: a
// dismissed jump host question does not fail the target's own.
func TestAskpassDismissByTarget(t *testing.T) {
	e := startAskpass(t, time.Hour)
	pid, _ := e.register("web", "forward 1")
	r, _ := e.a.Ask(pid, false, AskRequest{Prompt: "me@jumpbox's password: "})
	e.a.Dismiss(r.ID)
	if again, _ := e.a.Ask(pid, false, AskRequest{Prompt: "me@jumpbox's password: "}); again.State != StateDismissed {
		t.Errorf("same question: %+v", again)
	}
	if own, _ := e.a.Ask(pid, true, AskRequest{Prompt: "me@web.example.net's password: "}); own.State != StatePending {
		t.Errorf("the target's own question: %+v", own)
	}
}

// blockingStore lets a test hold Put, or fail it once.
type blockingStore struct {
	*store.Memory
	block   chan struct{}
	failPut bool
}

func (b *blockingStore) Put(id string, v []byte) error {
	if b.block != nil {
		<-b.block
	}
	if b.failPut {
		b.failPut = false
		return errors.New("keychain says no")
	}
	return b.Memory.Put(id, v)
}

// N3: while -save writes, the prompt cannot be dismissed or expire; a
// failed write puts the old password back.
func TestAskpassSaveClaimsPrompt(t *testing.T) {
	e := startAskpass(t, time.Hour)
	bs := &blockingStore{Memory: e.st}
	e.a.st = bs
	SavePassword(bs, "web", []byte("old"))
	pid, _ := e.register("web", "forward 1")
	r, _ := e.a.Ask(pid, true, AskRequest{Prompt: "me@web.example.net's password: "})
	if r.State != StateAnswered { // old is offered first
		t.Fatalf("%+v", r)
	}
	r, _ = e.a.Ask(pid, true, AskRequest{Prompt: "me@web.example.net's password: "})

	bs.block = make(chan struct{})
	done := make(chan error)
	go func() { done <- e.a.Answer(r.ID, []byte("new pass"), true) }()
	eventually(t, "the save to start", func() bool {
		e.a.mu.Lock()
		defer e.a.mu.Unlock()
		return e.a.prompts[r.ID].saving
	})
	if err := e.a.Dismiss(r.ID); err == nil {
		t.Error("dismissed while saving")
	}
	e.advance(2 * time.Hour)
	e.a.sweep()
	if err := e.a.Answer(r.ID, []byte("other"), false); err == nil {
		t.Error("answered twice while saving")
	}
	close(bs.block)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if res, _ := e.a.Wait(context.Background(), r.ID, r.Token, time.Second); res.State != StateAnswered || res.Answer != "new pass" {
		t.Errorf("after the save: %+v", res)
	}
	if v, _ := bs.Get(passwordID("web")); string(v) != "new pass" {
		t.Errorf("saved %q", v)
	}

	bs.failPut = true
	if err := SavePassword(bs, "web", []byte("third")); err == nil {
		t.Fatal("failed Put reported success")
	}
	if v, _ := bs.Get(passwordID("web")); string(v) != "new pass" {
		t.Errorf("after a failed save: %q", v)
	}
}

// T-37 nits: procInfo keeps the errno (a gone process vs one that is not
// ours), and start carries a monotonic reading, so wall-clock jumps do not
// move it against time.Now.
func TestProcInfoErrnoAndClock(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("procInfo is for macOS and Linux")
	}
	me, err := procInfo(os.Getpid())
	if err != nil {
		t.Skipf("procInfo unavailable here: %v", err)
	}
	if !strings.Contains(me.start.String(), " m=") {
		t.Errorf("start %v has no monotonic reading", me.start)
	}
	if d := time.Since(me.start); d < 0 || d > time.Hour {
		t.Errorf("started %v ago", d)
	}
	_, err = procInfo(1 << 30)
	switch runtime.GOOS {
	case "darwin":
		if !errors.Is(err, syscall.ESRCH) {
			t.Errorf("no such process: %v, want ESRCH", err)
		}
		if os.Getuid() != 0 {
			if _, err := procInfo(1); !errors.Is(err, syscall.EPERM) {
				t.Errorf("launchd: %v, want EPERM", err)
			}
		}
	case "linux":
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("no such process: %v, want not-exist", err)
		}
	}
}

// noteOf is prompt id's note, as `ferrybox prompts ls` shows it.
func noteOf(a *Askpass, id string) string {
	for _, p := range a.Prompts() {
		if p.ID == id {
			return p.Note
		}
	}
	return ""
}
