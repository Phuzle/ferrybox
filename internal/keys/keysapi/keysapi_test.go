package keysapi

import (
	"bufio"
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

func TestMain(m *testing.M) {
	if os.Getenv("FB_FAKE_ASKPASS_HELPER") == "1" { // run by the fake ssh as SSH_ASKPASS
		os.Exit(sshm.RunAskpassHelper(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
	}
	if os.Getenv("FB_KEYSAPI_FAKE_SSH") == "1" {
		os.Exit(fakeSSH(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeSSH stands in for ssh in install and uninstall: -G prints a strict
// config; otherwise it reads the key line on stdin and answers
// FB_FAKE_ANSWER as the remote script would. Mode "askpass" first asks
// for a password with SSH_ASKPASS ("pw" logs in); "fail" is refused.
func fakeSSH(args []string) int {
	if slices.Contains(args, "-G") {
		fmt.Println("stricthostkeychecking yes")
		return 0
	}
	host := ""
	for i, a := range args {
		if a == "--" && i+1 < len(args) {
			host = args[i+1]
		}
	}
	switch os.Getenv("FB_FAKE_SSH_MODE") {
	case "askpass":
		helper := exec.Command(os.Getenv("SSH_ASKPASS"), "me@"+host+".example.net's password: ")
		helper.Env = append(os.Environ(), "FB_FAKE_ASKPASS_HELPER=1")
		out, err := helper.Output()
		if err != nil || strings.TrimSpace(string(out)) != "pw" {
			fmt.Fprintln(os.Stderr, "me@"+host+": Permission denied (password).")
			return 255
		}
	case "fail":
		fmt.Fprintln(os.Stderr, "me@"+host+": Permission denied (publickey).")
		return 255
	}
	if d, err := time.ParseDuration(os.Getenv("FB_FAKE_SLEEP")); err == nil {
		time.Sleep(d) // a slow server: jobs overlap
	}
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if !strings.HasPrefix(line, "ssh-") {
		fmt.Println("ferrybox:badkey")
		return 1
	}
	fmt.Println("ferrybox:" + os.Getenv("FB_FAKE_ANSWER"))
	return 0
}

// recorder records notifications.
type recorder struct {
	mu     sync.Mutex
	events []notify.Event
}

func (r *recorder) Post(_ context.Context, e notify.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
	return nil
}

func (r *recorder) all() []notify.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

// syncBuffer is a log sink safe for the job goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type host struct {
	ws  daemon.Workspace
	d   *db.DB
	log *slog.Logger
}

func (h host) Workspace() daemon.Workspace { return h.ws }
func (h host) DB() *db.DB                  { return h.d }
func (h host) Logger() *slog.Logger        { return h.log }

type backend struct{}

func (backend) Status(context.Context) (api.Status, error) { return api.Status{}, nil }

type env struct {
	t     *testing.T
	s     *Service
	m     *keys.Manager
	srv   *httptest.Server
	notes *recorder
	log   *syncBuffer
	ask   *sshm.Askpass
	now   time.Time
	// bodies are every response body, for the leak check.
	mu     sync.Mutex
	bodies []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir, err := os.MkdirTemp("", "fb") // short: the askpass socket lives here
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	home := filepath.Join(dir, "home")
	os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	e := &env{t: t, notes: &recorder{}, log: &syncBuffer{}, now: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)}
	logger := slog.New(slog.NewTextHandler(e.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	h := host{ws: daemon.Workspace{Dir: dir}, log: logger}
	secrets := store.NewMemory()

	// The askpass hold, with its routes on the workspace socket, as in the
	// daemon. Its helper is this test binary, run by the fake ssh.
	e.ask = &sshm.Askpass{
		OpenStore:  func(string) (store.Store, error) { return secrets, nil },
		Notify:     e.notes,
		HoldFor:    time.Hour,
		Executable: os.Args[0],
		Settings: func(_ context.Context, host string) (map[string]string, error) {
			return map[string]string{"user": "me", "hostname": host + ".example.net", "hostkeyalias": "none"}, nil
		},
		SweepEvery: time.Hour,
	}
	stopAsk, err := e.ask.Start(context.Background(), h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopAsk(context.Background()) })
	l, err := net.Listen("unix", h.ws.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	sockSrv := &http.Server{Handler: api.NewHandler(backend{}, e.ask.Routes()...), ConnContext: api.ConnContext}
	go sockSrv.Serve(l)
	t.Cleanup(func() { sockSrv.Close() })

	// The daemon answers only a helper whose parent is a program named ssh.
	sshBin := filepath.Join(dir, "ssh")
	if err := os.Symlink(os.Args[0], sshBin); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FB_KEYSAPI_FAKE_SSH", "1")
	t.Setenv("FB_FAKE_SSH_MODE", "")
	t.Setenv("FB_FAKE_ANSWER", "added")

	e.m = keys.NewManager(secrets, keys.NewMemRepo(), home)
	e.s = &Service{Manager: e.m, Askpass: e.ask, Notify: e.notes, Remote: keys.Remote{SSH: sshBin},
		Now: func() time.Time { return e.now }}
	stop, err := e.s.Start(context.Background(), h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(context.Background()) })
	e.srv = httptest.NewServer(api.NewHTTPHandler(backend{}, e.s.Routes()...))
	t.Cleanup(e.srv.Close)
	return e
}

// do sends a request and decodes the JSON answer into out (if not nil).
func (e *env) do(method, path string, body any, out any) int {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		j, _ := json.Marshal(b)
		rd = bytes.NewReader(j)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	e.mu.Lock()
	e.bodies = append(e.bodies, string(data))
	e.mu.Unlock()
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			e.t.Fatalf("%s %s: %v: %s", method, path, err, data)
		}
	}
	return resp.StatusCode
}

// waitNotes waits for n notifications: a job's comes just after its state.
func (e *env) waitNotes(n int) []notify.Event {
	e.t.Helper()
	for end := time.Now().Add(20 * time.Second); len(e.notes.all()) < n && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	return e.notes.all()
}

func (e *env) waitJob(id string, what string, ok func(Job) bool) Job {
	e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var j Job
	for time.Now().Before(deadline) {
		if code := e.do("GET", "/v1/key-jobs/"+id, nil, &j); code != 200 {
			e.t.Fatalf("job %s: %d", id, code)
		}
		if ok(j) {
			return j
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.t.Fatalf("job never %s: %+v", what, j)
	return j
}

func TestNewListShowPub(t *testing.T) {
	e := newEnv(t)
	var k keys.Key
	if code := e.do("POST", "/v1/keys", NewRequest{Name: "laptop", Comment: "me@mac"}, &k); code != 201 {
		t.Fatalf("new: %d", code)
	}
	if k.Name != "laptop" || k.Type != keys.Ed25519 || k.Location != keys.InStore || k.Hosts == nil || !strings.HasPrefix(k.PublicKey, "ssh-ed25519 ") {
		t.Errorf("new key %+v", k)
	}
	if code := e.do("POST", "/v1/keys", NewRequest{Name: "laptop"}, nil); code != http.StatusConflict {
		t.Errorf("same name: %d", code)
	}
	if code := e.do("POST", "/v1/keys", NewRequest{Type: keys.RSA, Bits: 1024}, nil); code != 400 {
		t.Errorf("weak rsa: %d", code)
	}
	if code := e.do("POST", "/v1/keys", NewRequest{Type: keys.Ed25519SK}, nil); code != 400 {
		t.Errorf("security key over the API: %d", code)
	}
	if code := e.do("POST", "/v1/keys", `{"name":"x","private":"y"}`, nil); code != 400 {
		t.Errorf("unknown field: %d", code)
	}
	if code := e.do("POST", "/v1/keys", NewRequest{Name: "bad name/.."}, nil); code != 400 {
		t.Errorf("invalid name: %d", code)
	}
	if code := e.do("POST", "/v1/keys/import", ImportRequest{Data: k.PublicKey, Name: "-bad"}, nil); code != 400 {
		t.Errorf("invalid import name: %d", code)
	}

	var list ListResponse
	if code := e.do("GET", "/v1/keys", nil, &list); code != 200 || len(list.Keys) != 1 || list.SSHDir == nil || list.SecretStore != "memory" {
		t.Errorf("list: %d %+v", code, list)
	}
	var shown keys.Key
	if code := e.do("GET", "/v1/keys/"+k.ID[:6], nil, &shown); code != 200 || shown.ID != k.ID {
		t.Errorf("show by id prefix: %d %+v", code, shown)
	}
	if code := e.do("GET", "/v1/keys/nope", nil, nil); code != 404 {
		t.Errorf("show unknown: %d", code)
	}
	var pub map[string]string
	if code := e.do("GET", "/v1/keys/laptop/pub", nil, &pub); code != 200 || pub["public_key"] != k.PublicKey {
		t.Errorf("pub: %d %v", code, pub)
	}
	// Export stays in the CLI: there is no route that returns a private key.
	for _, p := range []string{"/v1/keys/laptop/export", "/v1/keys/laptop/private"} {
		if code := e.do("GET", p, nil, nil); code != 404 {
			t.Errorf("GET %s: %d", p, code)
		}
	}
}

func TestImport(t *testing.T) {
	e := newEnv(t)
	g, err := keys.Generate(nil, keys.Ed25519, 0, "dropped@box", nil)
	if err != nil {
		t.Fatal(err)
	}
	var k keys.Key
	if code := e.do("POST", "/v1/keys/import", ImportRequest{Data: string(g.PEM), FileName: "id_work"}, &k); code != 201 {
		t.Fatalf("import: %d", code)
	}
	if k.Name != "id_work" || k.Location != keys.InStore || k.Path != "" {
		t.Errorf("imported %+v", k)
	}
	if code := e.do("POST", "/v1/keys/import", ImportRequest{Data: string(g.PEM)}, nil); code != http.StatusConflict {
		t.Errorf("same key again: %d", code)
	}
	// A .pub alone is public-only.
	g2, _ := keys.Generate(nil, keys.Ed25519, 0, "", nil)
	if code := e.do("POST", "/v1/keys/import", ImportRequest{Data: keys.AuthorizedLine(g2.Pub, "dev@box"), FileName: "other.pub"}, &k); code != 201 || k.Location != keys.PublicOnly || k.Name != "other" {
		t.Errorf("pub import: %d %+v", code, k)
	}
	for name, c := range map[string]struct {
		body any
		code int
	}{
		"empty":    {ImportRequest{}, 400},
		"garbage":  {ImportRequest{Data: "hello"}, 400},
		"too big":  {ImportRequest{Data: strings.Repeat("A", MaxUpload+1)}, http.StatusRequestEntityTooLarge},
		"huge":     {`{"data":"` + strings.Repeat("A", MaxBody) + `"}`, http.StatusRequestEntityTooLarge},
		"not json": {"{", 400},
	} {
		if code := e.do("POST", "/v1/keys/import", c.body, nil); code != c.code {
			t.Errorf("%s: %d, want %d", name, code, c.code)
		}
	}
}

// No response and no log line holds a passphrase or private key material:
// keys made and imported with passphrases, wrong passphrases, and errors.
func TestNoSecretsInResponsesOrLogs(t *testing.T) {
	e := newEnv(t)
	newPass := strings.Join([]string{"new", "pass", "phrase", "7f3a"}, "-")
	importPass := strings.Join([]string{"import", "secret", "c91e"}, "-")
	g, err := keys.Generate(nil, keys.Ed25519, 0, "enc@box", []byte(importPass))
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := keys.Generate(nil, keys.RSA, 3072, "plain@box", nil)

	e.do("POST", "/v1/keys", NewRequest{Name: "withpass", Passphrase: newPass}, nil)
	e.do("POST", "/v1/keys", NewRequest{Name: "asfile", Passphrase: newPass, File: true}, nil)
	e.do("POST", "/v1/keys/import", ImportRequest{Data: string(g.PEM), Name: "nopass"}, nil)                         // passphrase needed
	e.do("POST", "/v1/keys/import", ImportRequest{Data: string(g.PEM), Name: "wrong", Passphrase: newPass}, nil)     // wrong one
	e.do("POST", "/v1/keys/import", ImportRequest{Data: string(g.PEM), Name: "enc", Passphrase: importPass}, nil)    // right one
	e.do("POST", "/v1/keys/import", ImportRequest{Data: string(plain.PEM), Name: "plain", Passphrase: newPass}, nil) // plain key
	e.do("POST", "/v1/keys/import", ImportRequest{Data: string(plain.PEM)[:200], Name: "cut"}, nil)                  // damaged
	e.do("POST", "/v1/keys/import", `{"data": "`+strings.ReplaceAll(string(plain.PEM), "\n", `\n`)+`", "bogus": 1}`, nil)
	for _, ref := range []string{"withpass", "asfile", "enc", "plain"} {
		e.do("GET", "/v1/keys/"+ref, nil, nil)
		e.do("GET", "/v1/keys/"+ref+"/pub", nil, nil)
		e.do("POST", "/v1/keys/"+ref+"/install", InstallRequest{Host: "web"}, nil)
		e.do("DELETE", "/v1/keys/"+ref, nil, nil)
	}
	e.do("GET", "/v1/keys", nil, nil)
	e.do("GET", "/v1/key-jobs", nil, nil)
	e.s.wg.Wait()

	// The private halves: every key made or imported here.
	var signers []crypto.Signer
	for ref, pass := range map[string]string{"withpass": newPass, "asfile": newPass, "enc": importPass, "plain": ""} {
		k, err := e.m.Resolve(ref)
		if err != nil {
			t.Fatalf("%s was not made: %v", ref, err)
		}
		pem, _, err := e.m.PrivatePEM(k)
		if err != nil {
			t.Fatal(err)
		}
		p, err := keys.ParsePrivate(pem, []byte(pass))
		if err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
		signers = append(signers, p.Key)
	}
	signers = append(signers, g.Private, plain.Private)
	secrets := []string{newPass, importPass, "PRIVATE KEY", "openssh-key-v1", "b3BlbnNzaC1rZXktdjE"}
	for _, sg := range signers {
		var raw []byte
		switch k := sg.(type) {
		case ed25519.PrivateKey:
			raw = k.Seed()
		case *rsa.PrivateKey:
			raw = k.D.Bytes()
		default:
			t.Fatalf("key type %T", sg)
		}
		// Encodings a leak could take, cut to 24 characters: an offset
		// in a longer base64 run would still contain one of these.
		for i := range 3 {
			for _, enc := range []string{base64.StdEncoding.EncodeToString(raw[i:]), base64.RawURLEncoding.EncodeToString(raw[i:]), hex.EncodeToString(raw)} {
				secrets = append(secrets, enc[4:28])
			}
		}
	}
	e.mu.Lock()
	all := append(slices.Clone(e.bodies), e.log.String())
	e.mu.Unlock()
	for _, ev := range e.notes.all() {
		all = append(all, ev.Title+ev.Body)
	}
	for _, text := range all {
		for _, s := range secrets {
			if strings.Contains(text, s) {
				t.Errorf("secret %.20q… in %.300q", s, text)
			}
		}
	}
	if len(e.bodies) < 20 || !strings.Contains(e.log.String(), "key created") {
		t.Errorf("the check saw too little: %d bodies, log %q", len(e.bodies), e.log.String())
	}
}

func TestRemoveNeedsConfirm(t *testing.T) {
	e := newEnv(t)
	var k, other keys.Key
	e.do("POST", "/v1/keys", NewRequest{Name: "old"}, &k)
	e.do("POST", "/v1/keys", NewRequest{Name: "keep"}, &other)

	var first RemoveResponse
	if code := e.do("DELETE", "/v1/keys/old", nil, &first); code != http.StatusConflict || first.Confirm == "" || first.Key.ID != k.ID ||
		!strings.Contains(first.Error, "cannot be recovered") {
		t.Fatalf("first delete: %d %+v", code, first)
	}
	if _, err := e.m.Resolve("old"); err != nil {
		t.Fatal("removed without a confirmation")
	}
	// A token is for one key and one use, and runs out.
	var tokKeep RemoveResponse
	e.do("DELETE", "/v1/keys/keep", nil, &tokKeep)
	if code := e.do("DELETE", "/v1/keys/old?confirm="+tokKeep.Confirm, nil, nil); code != http.StatusConflict {
		t.Errorf("another key's token: %d", code)
	}
	if code := e.do("DELETE", "/v1/keys/keep?confirm="+tokKeep.Confirm, nil, nil); code != http.StatusConflict {
		t.Errorf("a token used (on the wrong key) is spent: %d", code)
	}
	if code := e.do("DELETE", "/v1/keys/old?confirm=made-up", nil, nil); code != http.StatusConflict {
		t.Errorf("made-up token: %d", code)
	}
	var late RemoveResponse
	e.do("DELETE", "/v1/keys/old", nil, &late)
	e.now = e.now.Add(ConfirmFor + time.Second)
	if code := e.do("DELETE", "/v1/keys/old?confirm="+late.Confirm, nil, nil); code != http.StatusConflict {
		t.Errorf("expired token: %d", code)
	}
	if code := e.do("DELETE", "/v1/keys/old?confirm="+first.Confirm, nil, nil); code != http.StatusConflict {
		t.Errorf("first token after expiry: %d", code)
	}
	var fresh RemoveResponse
	e.do("DELETE", "/v1/keys/old", nil, &fresh)
	if code := e.do("DELETE", "/v1/keys/old?confirm="+fresh.Confirm, nil, nil); code != http.StatusNoContent {
		t.Fatalf("confirmed delete: %d", code)
	}
	if _, err := e.m.Resolve("old"); err == nil {
		t.Error("still there after a confirmed delete")
	}
	if code := e.do("DELETE", "/v1/keys/old?confirm="+fresh.Confirm, nil, nil); code != 404 {
		t.Errorf("delete again: %d", code)
	}
	if _, err := e.m.Resolve("keep"); err != nil {
		t.Error("the other key went too")
	}
}

func TestInstallJobs(t *testing.T) {
	e := newEnv(t)
	var k keys.Key
	e.do("POST", "/v1/keys", NewRequest{Name: "deploy"}, &k)
	for _, bad := range []InstallRequest{{Host: ""}, {Host: "-oProxyCommand=x"}, {Host: "a b"}, {Host: "web", Force: true}} {
		if code := e.do("POST", "/v1/keys/deploy/install", bad, nil); code != 400 {
			t.Errorf("install %+v: %d", bad, code)
		}
	}
	if code := e.do("POST", "/v1/keys/nope/install", InstallRequest{Host: "web"}, nil); code != 404 {
		t.Errorf("unknown key: %d", code)
	}

	var j Job
	if code := e.do("POST", "/v1/keys/deploy/install", InstallRequest{Host: "web"}, &j); code != http.StatusAccepted || j.ID == "" || j.State != JobRunning {
		t.Fatalf("install: %d %+v", code, j)
	}
	j = e.waitJob(j.ID, "done", func(j Job) bool { return j.State != JobRunning })
	if j.State != JobDone || j.Result != keys.Added || j.Finished == nil {
		t.Fatalf("install job %+v", j)
	}
	if k, _ = e.m.Resolve("deploy"); !slices.Equal(k.Hosts, []string{"web"}) {
		t.Errorf("hosts after install: %v", k.Hosts)
	}
	ev := e.waitNotes(1)
	if len(ev) != 1 || ev[0].Kind != notify.KeyInstalled || !strings.Contains(ev[0].Title, "web") || ev[0].Link != "/keys/"+k.ID {
		t.Errorf("notifications %+v", ev)
	}

	// A refused login fails the job and says so.
	t.Setenv("FB_FAKE_SSH_MODE", "fail")
	e.do("POST", "/v1/keys/deploy/install", InstallRequest{Host: "db"}, &j)
	j = e.waitJob(j.ID, "failed", func(j Job) bool { return j.State != JobRunning })
	if j.State != JobFailed || !strings.Contains(j.Error, "Permission denied") {
		t.Errorf("failed job %+v", j)
	}
	if ev := e.waitNotes(2); len(ev) != 2 || ev[1].Kind != notify.KeyInstallFailed {
		t.Errorf("notifications %+v", ev)
	}

	// Uninstall: a job too, with no notification.
	t.Setenv("FB_FAKE_SSH_MODE", "")
	t.Setenv("FB_FAKE_ANSWER", "removed")
	if j, _ = e.uninstall("deploy", InstallRequest{Host: "web", Force: true}); j.ID == "" {
		t.Fatal("no uninstall job")
	}
	j = e.waitJob(j.ID, "done", func(j Job) bool { return j.State != JobRunning })
	if j.State != JobDone || j.Result != keys.Removed || j.Action != "uninstall" {
		t.Errorf("uninstall job %+v", j)
	}
	if k, _ = e.m.Resolve("deploy"); len(k.Hosts) != 0 {
		t.Errorf("hosts after uninstall: %v", k.Hosts)
	}
	if len(e.notes.all()) != 2 {
		t.Error("uninstall sent a notification")
	}
	var jobs map[string][]Job
	if code := e.do("GET", "/v1/key-jobs", nil, &jobs); code != 200 || len(jobs["jobs"]) != 3 {
		t.Errorf("jobs: %d %v", code, jobs)
	}
	if code := e.do("GET", "/v1/key-jobs/nope", nil, nil); code != 404 {
		t.Errorf("unknown job: %d", code)
	}
}

// uninstall asks, then confirms, as the dashboard does.
func (e *env) uninstall(key string, req InstallRequest) (Job, HostConfirm) {
	e.t.Helper()
	var ask HostConfirm
	if code := e.do("POST", "/v1/keys/"+key+"/uninstall", req, &ask); code != http.StatusConflict || ask.Confirm == "" {
		e.t.Fatalf("uninstall did not ask: %d %+v", code, ask)
	}
	var j Job
	if code := e.do("POST", "/v1/keys/"+key+"/uninstall?confirm="+ask.Confirm, req, &j); code != http.StatusAccepted {
		e.t.Fatalf("confirmed uninstall: %d", code)
	}
	return j, ask
}

func over(j Job) bool { return j.Finished != nil }

// Uninstall can cut a login, so from the dashboard it takes a one-use token
// for exactly that key, host and force; the socket (the CLI) runs at once.
func TestUninstallNeedsConfirm(t *testing.T) {
	e := newEnv(t)
	e.do("POST", "/v1/keys", NewRequest{Name: "deploy"}, nil)
	e.do("POST", "/v1/keys", NewRequest{Name: "other"}, nil)
	t.Setenv("FB_FAKE_ANSWER", "removed")
	ask := func(req InstallRequest) HostConfirm {
		t.Helper()
		var a HostConfirm
		if code := e.do("POST", "/v1/keys/deploy/uninstall", req, &a); code != http.StatusConflict || a.Confirm == "" || a.Host != "web" || a.Key.Name != "deploy" {
			t.Fatalf("ask %+v: %d %+v", req, code, a)
		}
		return a
	}
	plain := InstallRequest{Host: "web"}
	force := InstallRequest{Host: "web", Force: true}
	for name, try := range map[string]struct {
		key  string
		req  InstallRequest
		wait time.Duration
	}{
		"another key":      {key: "other", req: plain},
		"another host":     {key: "deploy", req: InstallRequest{Host: "db"}},
		"force afterwards": {key: "deploy", req: force},
		"too late":         {key: "deploy", req: plain, wait: confirm.For},
	} {
		a := ask(plain)
		e.now = e.now.Add(try.wait)
		if code := e.do("POST", "/v1/keys/"+try.key+"/uninstall?confirm="+a.Confirm, try.req, nil); code != http.StatusConflict {
			t.Errorf("%s: %d", name, code)
		}
		if code := e.do("POST", "/v1/keys/deploy/uninstall?confirm="+a.Confirm, plain, nil); code != http.StatusConflict {
			t.Errorf("%s: the token was not spent: %d", name, code)
		}
	}
	var jobs map[string][]Job
	if e.do("GET", "/v1/key-jobs", nil, &jobs); len(jobs["jobs"]) != 0 {
		t.Fatalf("a question started a job: %+v", jobs)
	}
	j, _ := e.uninstall("deploy", plain)
	if j = e.waitJob(j.ID, "done", over); j.State != JobDone || j.LastKey {
		t.Errorf("job %+v", j)
	}

	sock := httptest.NewServer(api.NewHandler(backend{}, e.s.Routes()...))
	defer sock.Close()
	resp, err := http.Post(sock.URL+"/v1/keys/deploy/uninstall", "application/json", strings.NewReader(`{"host":"web"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Errorf("on the socket: %d", resp.StatusCode)
	}
}

// The last key is refused with a mark the dashboard can read; force, with
// its own token, removes it.
func TestUninstallLastKey(t *testing.T) {
	e := newEnv(t)
	e.do("POST", "/v1/keys", NewRequest{Name: "deploy"}, nil)
	var j Job
	e.do("POST", "/v1/keys/deploy/install", InstallRequest{Host: "web"}, &j)
	e.waitJob(j.ID, "done", over)

	t.Setenv("FB_FAKE_ANSWER", "last")
	j, _ = e.uninstall("deploy", InstallRequest{Host: "web"})
	if j = e.waitJob(j.ID, "refused", over); j.State != JobFailed || !j.LastKey {
		t.Fatalf("job %+v", j)
	}
	if k, _ := e.m.Resolve("deploy"); !slices.Equal(k.Hosts, []string{"web"}) {
		t.Errorf("hosts after a refusal: %v", k.Hosts)
	}
	t.Setenv("FB_FAKE_ANSWER", "removed")
	j, ask := e.uninstall("deploy", InstallRequest{Host: "web", Force: true})
	if !strings.Contains(ask.Error, "even when no key is left") {
		t.Errorf("force asks %q", ask.Error)
	}
	if j = e.waitJob(j.ID, "done", over); j.State != JobDone || j.LastKey {
		t.Errorf("forced job %+v", j)
	}
}

// Forget takes a host that is gone off the list and never goes there.
func TestForgetHost(t *testing.T) {
	e := newEnv(t)
	e.do("POST", "/v1/keys", NewRequest{Name: "deploy"}, nil)
	var j Job
	const gone = "ssh://me@gone.example:2222"
	for _, h := range []string{"web", gone} {
		e.do("POST", "/v1/keys/deploy/install", InstallRequest{Host: h}, &j)
		e.waitJob(j.ID, "done", over)
	}
	const path = "/v1/keys/deploy/forget"
	if code := e.do("POST", path, ForgetRequest{Host: "db"}, nil); code != 404 {
		t.Errorf("a host not on the list: %d", code)
	}
	var ask HostConfirm
	if code := e.do("POST", path, ForgetRequest{Host: gone}, &ask); code != http.StatusConflict || ask.Confirm == "" {
		t.Fatalf("ask: %d %+v", code, ask)
	}
	if code := e.do("POST", "/v1/keys/deploy/uninstall?confirm="+ask.Confirm, InstallRequest{Host: gone}, nil); code != http.StatusConflict {
		t.Errorf("a forget token uninstalls: %d", code)
	}
	e.do("POST", path, ForgetRequest{Host: gone}, &ask)
	t.Setenv("FB_FAKE_SSH_MODE", "fail")
	var k keys.Key
	if code := e.do("POST", path+"?confirm="+ask.Confirm, ForgetRequest{Host: gone}, &k); code != 200 || !slices.Equal(k.Hosts, []string{"web"}) {
		t.Errorf("forget: %d %v", code, k.Hosts)
	}
	var jobs map[string][]Job
	if e.do("GET", "/v1/key-jobs", nil, &jobs); len(jobs["jobs"]) != 2 {
		t.Errorf("forget started a job: %+v", jobs)
	}
}

// Two installs of one key at once both keep their host (review item 1: the
// job's stale copy of the key used to overwrite the other's host).
func TestParallelInstallsKeepBothHosts(t *testing.T) {
	e := newEnv(t)
	e.do("POST", "/v1/keys", NewRequest{Name: "x"}, nil)
	t.Setenv("FB_FAKE_SLEEP", "300ms")
	var ids []string
	for _, h := range []string{"vps", "db", "web"} {
		var j Job
		if code := e.do("POST", "/v1/keys/x/install", InstallRequest{Host: h}, &j); code != http.StatusAccepted {
			t.Fatalf("install on %s: %d", h, code)
		}
		ids = append(ids, j.ID)
	}
	for _, id := range ids {
		if j := e.waitJob(id, "done", func(j Job) bool { return j.State != JobRunning }); j.State != JobDone {
			t.Fatalf("job %+v", j)
		}
	}
	k, _ := e.m.Resolve("x")
	if !slices.Equal(k.Hosts, []string{"db", "vps", "web"}) {
		t.Errorf("hosts after 3 parallel installs: %v", k.Hosts)
	}
}

func TestJobAndTokenCaps(t *testing.T) {
	e := newEnv(t)
	e.do("POST", "/v1/keys", NewRequest{Name: "x"}, nil)
	t.Setenv("FB_FAKE_SLEEP", "1s")
	for i := range MaxRunning {
		if code := e.do("POST", "/v1/keys/x/install", InstallRequest{Host: fmt.Sprintf("h%d", i)}, nil); code != http.StatusAccepted {
			t.Fatalf("job %d: %d", i, code)
		}
	}
	if code := e.do("POST", "/v1/keys/x/install", InstallRequest{Host: "one-more"}, nil); code != http.StatusTooManyRequests {
		t.Errorf("job past MaxRunning: %d", code)
	}

	var last RemoveResponse
	for range maxConfirms + 10 {
		e.do("DELETE", "/v1/keys/x", nil, &last)
	}
	e.s.mu.Lock()
	n := len(e.s.confirms)
	e.s.mu.Unlock()
	if n > maxConfirms {
		t.Errorf("%d remove tokens kept", n)
	}
	if code := e.do("DELETE", "/v1/keys/x?confirm="+last.Confirm, nil, nil); code != http.StatusNoContent {
		t.Errorf("newest token after the cap: %d", code)
	}
}

// ssh's password question goes to the askpass hold: the job shows
// waiting-for-you until the prompt is answered, then finishes.
func TestInstallPromptGoesThroughTheHold(t *testing.T) {
	e := newEnv(t)
	e.do("POST", "/v1/keys", NewRequest{Name: "deploy"}, nil)
	t.Setenv("FB_FAKE_SSH_MODE", "askpass")
	var j Job
	if code := e.do("POST", "/v1/keys/deploy/install", InstallRequest{Host: "web"}, &j); code != http.StatusAccepted {
		t.Fatalf("install: %d", code)
	}
	e.waitJob(j.ID, "waiting", func(j Job) bool { return j.State == JobWaiting })
	prompts := e.ask.Prompts()
	if len(prompts) != 1 || prompts[0].Host != "web" || !strings.Contains(prompts[0].Job, "key install deploy") {
		t.Fatalf("prompts %+v", prompts)
	}
	if err := e.ask.Answer(prompts[0].ID, []byte("pw"), false); err != nil {
		t.Fatal(err)
	}
	j = e.waitJob(j.ID, "done", func(j Job) bool { return j.State != JobRunning && j.State != JobWaiting })
	if j.State != JobDone || j.Result != keys.Added {
		t.Errorf("job after the answer %+v", j)
	}
	if strings.Contains(e.log.String(), "pw\n") {
		t.Error("the answer is in the log")
	}
}

func TestHideUnhide(t *testing.T) {
	e := newEnv(t)
	var k keys.Key
	if code := e.do("POST", "/v1/keys", NewRequest{Name: "laptop"}, &k); code != 201 {
		t.Fatalf("new: %d", code)
	}
	// An org-managed key in ~/.ssh, not imported.
	g, _ := keys.Generate(nil, keys.Ed25519, 0, "", nil)
	if err := os.WriteFile(filepath.Join(e.m.SSHDir, "org_managed.pub"), []byte(keys.AuthorizedLine(g.Pub, "org")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var h keys.HiddenKey
	if code := e.do("POST", "/v1/keys/hide", HideRequest{Key: "laptop"}, &h); code != 200 || h.Fingerprint != k.Fingerprint || h.Label != "laptop" {
		t.Fatalf("hide: %d %+v", code, h)
	}
	if code := e.do("POST", "/v1/keys/hide", HideRequest{Key: "org_managed.pub"}, &h); code != 200 || h.Label != "org_managed.pub" {
		t.Fatalf("hide ~/.ssh key: %d %+v", code, h)
	}
	var list ListResponse
	if code := e.do("GET", "/v1/keys", nil, &list); code != 200 || len(list.Keys) != 1 || !list.Keys[0].Hidden ||
		len(list.SSHDir) != 1 || !list.SSHDir[0].Hidden {
		t.Fatalf("list after hide: %d %+v", code, list)
	}
	var shown keys.Key
	if code := e.do("GET", "/v1/keys/laptop", nil, &shown); code != 200 || !shown.Hidden {
		t.Errorf("show hidden: %d %+v", code, shown)
	}

	if code := e.do("POST", "/v1/keys/unhide", HideRequest{Key: k.Fingerprint}, &h); code != 200 || h.Fingerprint != k.Fingerprint {
		t.Errorf("unhide: %d %+v", code, h)
	}
	if code := e.do("POST", "/v1/keys/unhide", HideRequest{Key: "laptop"}, nil); code != 404 {
		t.Errorf("unhide twice: %d", code)
	}
	if code := e.do("GET", "/v1/keys", nil, &list); code != 200 || list.Keys[0].Hidden || !list.SSHDir[0].Hidden {
		t.Errorf("list after unhide: %d %+v", code, list)
	}
	for body, want := range map[string]int{
		`{"key":""}`:             400,
		`{"key":"x","more":1}`:   400,
		`{"key":"nope"}`:         404,
		`{"key":"SHA256:short"}`: 404,
	} {
		if code := e.do("POST", "/v1/keys/hide", body, nil); code != want {
			t.Errorf("hide %s: %d, want %d", body, code, want)
		}
	}
	// The dashboard hides keys: the routes are on HTTP (behind the session).
	for _, r := range e.s.Routes() {
		if strings.Contains(r.Pattern, "hide") && r.SocketOnly {
			t.Errorf("%s is socket only", r.Pattern)
		}
	}
}
