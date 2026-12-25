package serversetup

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/agent"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/sshm"
	"github.com/Phuzle/ferrybox/internal/web"
)

func TestMain(m *testing.M) {
	if os.Getenv(sshm.AskpassEnv) == "1" { // run by ssh as SSH_ASKPASS
		os.Exit(sshm.RunAskpassHelper(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
	}
	os.Unsetenv("SSH_AUTH_SOCK") // never the developer's own agent
	os.Exit(m.Run())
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

// recorder keeps what would go to the desktop and the timeline.
type recorder struct {
	mu    sync.Mutex
	notes []notify.Event
	lines []history.Event
	kinds []string // of changes
}

func (r *recorder) Changed(c notify.Change) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.kinds = append(r.kinds, c.Kind)
}

func (r *recorder) Post(_ context.Context, ev notify.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notes = append(r.notes, ev)
	return nil
}

func (r *recorder) Record(ev history.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, ev)
}

// env is a small ferrybox: a home folder with an ssh configuration, a
// workspace, the agent and the setup service.
type env struct {
	t       *testing.T
	dir     string
	home    string
	h       host
	secrets store.Store
	m       *keys.Manager
	ask     *sshm.Askpass
	rec     *recorder
	s       *Service
	stop    func(context.Context) error
	set     func(*Service) // before each start
	known   strings.Builder
	key     keys.Key // the setup's
	auth    *web.Auth
	cookie  *http.Cookie // of the signed-in browser that call is
	log     *safeBuffer  // all that the daemon would log
}

// dashboardPassword is made up for each test run.
var dashboardPassword = "pw-" + rand.Text()

type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func newEnv(t *testing.T, set func(*Service)) *env {
	t.Helper()
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh client")
	}
	dir, err := os.MkdirTemp("", "fb") // short: sockets live here
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	e := &env{t: t, dir: dir, home: filepath.Join(dir, "home"), secrets: store.NewMemory(), rec: &recorder{}, set: set, log: &safeBuffer{}}
	if err := os.MkdirAll(sshm.Paths{Home: e.home}.FerryboxDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	e.h = host{daemon.Workspace{Dir: dir}, d, nil}
	var out io.Writer = e.log
	if testing.Verbose() {
		out = io.MultiWriter(e.log, t.Output())
	}
	e.h.log = slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.auth = web.NewAuth(d.DB)
	e.auth.Log = e.h.log
	if e.m, err = keys.OpenManager(e.secrets, d.DB); err != nil {
		t.Fatal(err)
	}
	srv, err := agent.Start(e.h.ws.AgentSocketPath(), agent.New(e.m, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	e.ask = &sshm.Askpass{
		OpenStore:  func(string) (store.Store, error) { return e.secrets, nil },
		Notify:     &recorder{}, // never nil: that is the desktop's real alerter
		HoldFor:    time.Minute,
		Executable: exe,
		Settings: func(_ context.Context, _ string) (map[string]string, error) {
			return map[string]string{"user": "root", "hostname": "127.0.0.1", "hostkeyalias": "none"}, nil
		},
	}
	stopAsk, err := e.ask.Start(context.Background(), e.h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopAsk(context.Background()) })
	l, err := net.Listen("unix", e.h.ws.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	sock := &http.Server{Handler: api.NewHandler(backend{}, e.ask.Routes()...), ConnContext: api.ConnContext}
	go sock.Serve(l)
	t.Cleanup(func() { sock.Close() })

	if e.key, err = e.m.New(context.Background(), keys.NewRequest{Name: "deploy-key", Comment: "someone@laptop"}); err != nil {
		t.Fatal(err)
	}
	e.config("")
	e.start()
	t.Cleanup(func() { e.stop(context.Background()) })
	return e
}

// start is a daemon start: a new service on the same database.
func (e *env) start() {
	e.t.Helper()
	e.s = &Service{
		OpenStore: func(string) (store.Store, error) { return e.secrets, nil },
		Askpass:   e.ask,
		Remote:    keys.Remote{Args: []string{"-F", e.path("config")}},
		Paths:     sshm.Paths{Home: e.home},
		History:   e.rec,
		Notify:    e.rec,
		Changes:   e.rec,
	}
	e.set(e.s)
	stop, err := e.s.Start(context.Background(), e.h)
	if err != nil {
		e.t.Fatal(err)
	}
	e.stop = stop
}

func (e *env) restart() {
	e.t.Helper()
	if err := e.stop(context.Background()); err != nil {
		e.t.Fatal(err)
	}
	e.start()
}

func (e *env) path(name string) string { return filepath.Join(e.home, ".ssh", name) }

func (e *env) write(name, text string) {
	e.t.Helper()
	if err := os.WriteFile(e.path(name), []byte(text), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// config writes the user's own ssh config. Its last lines keep ssh away from
// the developer's keys and known hosts.
func (e *env) config(hosts string) {
	e.write("config", fmt.Sprintf(`Include %s
%s
Host *
  UserKnownHostsFile %s
  GlobalKnownHostsFile /dev/null
  StrictHostKeyChecking yes
  IdentitiesOnly yes
  IdentityAgent none
  IdentityFile %s
  PreferredAuthentications publickey,password
`, sshm.Paths{Home: e.home}.FerryboxConfig(), hosts, e.path("known_hosts"), e.path("nothing")))
}

// alias adds a ferrybox host with these lines.
func (e *env) alias(name string, lines ...string) {
	e.t.Helper()
	var set []sshm.Option
	for _, l := range lines {
		o, err := sshm.ParseOption(l)
		if err != nil {
			e.t.Fatal(err)
		}
		set = append(set, o)
	}
	c, err := sshm.Load(sshm.Paths{Home: e.home})
	if err != nil {
		e.t.Fatal(err)
	}
	f, err := c.Ferrybox.SetHost(name, set, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := c.SaveFerrybox(f); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) options(name string) string {
	e.t.Helper()
	c, err := sshm.Load(sshm.Paths{Home: e.home})
	if err != nil {
		e.t.Fatal(err)
	}
	opts, err := c.Ferrybox.HostOptions(name)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, o := range opts {
		out = append(out, o.String())
	}
	return strings.Join(out, "\n")
}

func req(steps ...string) PlanRequest {
	r := PlanRequest{Key: "deploy-key"}
	for _, id := range steps {
		st := StepRequest{ID: id, Inputs: map[string]string{}}
		if id == pluginUser {
			st.Inputs[inputName] = "deploy"
		}
		r.Steps = append(r.Steps, st)
	}
	return r
}

// begin confirms the plan of r and starts it.
func (e *env) begin(host string, r PlanRequest) Run {
	e.t.Helper()
	_, ask, err := e.s.Begin(context.Background(), host, r, "")
	if err != nil {
		e.t.Fatal(err)
	}
	if ask == nil || ask.Confirm == "" {
		e.t.Fatalf("no token: %+v", ask)
	}
	run, again, err := e.s.Begin(context.Background(), host, r, ask.Confirm)
	if err != nil || again != nil {
		e.t.Fatalf("not started: %v %+v", err, again)
	}
	return run
}

// wait waits for a run to end and for its work to be gone.
func (e *env) wait(id string, most time.Duration) Run {
	e.t.Helper()
	for end := time.Now().Add(most); ; time.Sleep(5 * time.Millisecond) {
		e.s.mu.Lock()
		w := e.s.works[id]
		e.s.mu.Unlock()
		run, err := e.s.Get(context.Background(), id) // after that: it is the end then
		if err != nil {
			e.t.Fatal(err)
		}
		if w == nil {
			return run
		}
		if time.Now().After(end) {
			b, _ := json.MarshalIndent(run, "", " ")
			e.t.Fatalf("the setup does not end: %s", b)
		}
	}
}

func (e *env) logText(id, step string) string {
	e.t.Helper()
	var all strings.Builder
	for after := int64(0); ; {
		text, next, _, err := e.s.Log(context.Background(), id, step, after)
		if err != nil {
			e.t.Fatal(err)
		}
		all.WriteString(text)
		if next == after || next == 0 {
			return all.String()
		}
		after = next
	}
}

// signIn sets the dashboard password and signs a browser in.
func (e *env) signIn() {
	e.t.Helper()
	if err := e.auth.SetPassword(context.Background(), dashboardPassword); err != nil {
		e.t.Fatal(err)
	}
	token, err := e.auth.Login(context.Background(), dashboardPassword)
	if err != nil {
		e.t.Fatal(err)
	}
	e.cookie = &http.Cookie{Name: web.CookieName, Value: token}
}

// confirmed is r with the dashboard password, as a confirmed start sends it.
func confirmed(r PlanRequest, password string) any {
	return struct {
		PlanRequest
		Password string `json:"password"`
	}{r, password}
}

// call uses the HTTP API as the dashboard does, signed in.
func (e *env) call(method, path string, body, out any) int {
	e.t.Helper()
	var b []byte
	switch v := body.(type) {
	case nil:
	case string:
		b = []byte(v)
	default:
		b, _ = json.Marshal(v)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	if e.cookie == nil {
		e.signIn()
	}
	r.AddCookie(e.cookie)
	web.Handler(api.NewHTTPHandler(backend{}, e.s.Routes()...), e.auth, nil).ServeHTTP(w, r)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%s %s: %d %s: %v", method, path, w.Code, w.Body, err)
		}
	}
	return w.Code
}

func states(r Run) string {
	var out []string
	for _, s := range r.Steps {
		out = append(out, s.ID+"="+s.State)
	}
	return r.State + ": " + strings.Join(out, " ")
}

// fakePlugin is a plugin with scripts that nothing runs.
func fakePlugin(id string, guarded bool, needs ...string) Plugin {
	p := Plugin{ID: id, Name: strings.ToUpper(id[:1]) + id[1:], Version: "1", Summary: "Does " + id + ".", OS: []string{"ubuntu", "debian"},
		Needs: append([]string{}, needs...), Conflicts: []string{}, Ports: []Port{}, Inputs: []Input{}, Notes: []string{}, Base: true, Guarded: guarded,
		Files: []File{{"check.sh", "exit 1\n"}, {"install.sh", "exit 0\n"}, {"plugin.json", "{}"}}}
	return rehash(p)
}

func rehash(p Plugin) Plugin {
	h := sha256.New()
	for _, f := range p.Files {
		fmt.Fprintf(h, "%q %q\n", f.Name, f.Text)
	}
	p.Hash = hex.EncodeToString(h.Sum(nil))
	return p
}

func fakeCatalog() catalog {
	user := fakePlugin(pluginUser, false)
	user.Inputs = []Input{{ID: inputName, Label: "Name", Kind: "text", Required: true, Default: "deploy", Options: []string{}},
		{ID: inputPublicKey, Label: "Public key", Kind: "text", Required: true, Options: []string{}}}
	swap := fakePlugin("swap", false)
	swap.Inputs = []Input{{ID: "size", Label: "Size", Kind: "select", Default: "2G", Options: []string{"1G", "2G"}}}
	caddy := fakePlugin("caddy", false)
	caddy.Base, caddy.Conflicts = false, []string{"nginx"}
	caddy.Inputs = []Input{{ID: "domain", Label: "Domain", Kind: "host", Required: true, Options: []string{}},
		{ID: "email", Label: "Email", Kind: "email", Options: []string{}}, {ID: "www", Label: "With www", Kind: "bool", Default: "false", Options: []string{}}}
	nginx := fakePlugin("nginx", false, "updates")
	nginx.Base, nginx.OS = false, []string{"debian"}
	tail := fakePlugin("tailscale", false)
	tail.Base = false
	return catalog{fakePlugin("updates", false), user, fakePlugin(pluginFirewall, true), fakePlugin(pluginSSHD, true), swap, caddy, nginx, tail}
}
