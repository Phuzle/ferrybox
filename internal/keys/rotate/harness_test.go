package rotate

import (
	"bytes"
	"context"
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
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/agent"
	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/sshm"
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

// env is a small ferrybox: a home folder with an ssh configuration, a
// workspace, the agent, and the rotation service.
type env struct {
	t       *testing.T
	dir     string
	home    string
	h       host
	secrets store.Store
	m       *keys.Manager
	ask     *sshm.Askpass
	notes   *recorder
	s       *Service
	stop    func(context.Context) error
	known   strings.Builder
	skew    atomic.Int64 // how far the service's clock is ahead
	old     keys.Key
}

// recorder keeps the notifications that would go to the desktop.
type recorder struct {
	mu     sync.Mutex
	events []notify.Event
}

func (r *recorder) Post(_ context.Context, ev notify.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
	return nil
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.events)
}

func newEnv(t *testing.T) *env {
	t.Helper()
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh client")
	}
	dir, err := os.MkdirTemp("", "fb") // short: sockets live here
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	e := &env{t: t, dir: dir, home: filepath.Join(dir, "home"), secrets: store.NewMemory(), notes: &recorder{}}
	if err := os.MkdirAll(sshm.Paths{Home: e.home}.FerryboxDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	e.h = host{daemon.Workspace{Dir: dir}, d, slog.New(slog.NewTextHandler(io.Discard, nil))}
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
		OpenStore: func(string) (store.Store, error) { return e.secrets, nil },
		// Never nil: that is the desktop's real alerter.
		Notify:     e.notes,
		HoldFor:    time.Minute,
		Executable: exe,
		Settings: func(_ context.Context, host string) (map[string]string, error) {
			return map[string]string{"user": "alice", "hostname": host, "hostkeyalias": "none"}, nil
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

	e.old = e.newKey("laptop")
	e.config("")
	e.start()
	t.Cleanup(func() { e.stop(context.Background()) })
	return e
}

func (e *env) newKey(name string) keys.Key {
	e.t.Helper()
	k, err := e.m.New(context.Background(), keys.NewRequest{Name: name, Comment: name + "@test"})
	if err != nil {
		e.t.Fatal(err)
	}
	return k
}

// start is a daemon start: a new service on the same database.
func (e *env) start() {
	e.t.Helper()
	e.s = &Service{
		OpenStore:    func(string) (store.Store, error) { return e.secrets, nil },
		Askpass:      e.ask,
		Remote:       keys.Remote{Args: []string{"-F", e.path("config")}},
		Paths:        sshm.Paths{Home: e.home},
		guardSeconds: 20,
		Now:          func() time.Time { return time.Now().Add(time.Duration(e.skew.Load())) },
	}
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

// server starts an sshd that has the old key and one more line, and trusts
// its host keys.
func (e *env) server(o sshdtest.Options) *sshdtest.SSHD {
	e.t.Helper()
	if o.AuthorizedKeys == "" {
		o.AuthorizedKeys = "# by hand\n" + otherLine + "\n" + e.old.PublicKey
	}
	o.NoPenalties = true // the tests try keys that must be refused
	srv := sshdtest.StartWith(e.t, o)
	e.trust(srv)
	return srv
}

const otherLine = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA someone@else"

func (e *env) trust(srv *sshdtest.SSHD) {
	name := srv.Name
	if srv.Port != "" {
		name = "[127.0.0.1]:" + srv.Port
	}
	e.known.WriteString(srv.HostKeyLines(e.t, name))
	e.write("known_hosts", e.known.String())
}

// alias adds a ferrybox host for srv that uses the old key; more are options
// that replace the defaults.
func (e *env) alias(name string, srv *sshdtest.SSHD, more ...string) {
	e.t.Helper()
	file, err := keys.IdentityFile(e.home, e.old)
	if err != nil {
		e.t.Fatal(err)
	}
	set, err := sshm.IdentityOptions(file, e.h.ws.AgentSocketPath())
	if err != nil {
		e.t.Fatal(err)
	}
	lines := []string{"User root"}
	if srv.Port != "" {
		lines = append(lines, "HostName 127.0.0.1", "Port "+srv.Port)
	} else {
		lines = append(lines, "HostName "+srv.Name)
	}
	for _, l := range lines {
		word, _, _ := strings.Cut(l, " ")
		if !slices.ContainsFunc(more, func(m string) bool { return strings.HasPrefix(m, word+" ") }) {
			more = append(more, l)
		}
	}
	for _, l := range more {
		o, err := sshm.ParseOption(l)
		if err != nil {
			e.t.Fatal(err)
		}
		set = append(set, o)
	}
	c, err := sshm.Load(e.s.Paths)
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

// ssh logs in as the user would.
func (e *env) ssh(dest string) error {
	return sshRun("-F", e.path("config"), "-o", "BatchMode=yes", "-o", "ControlPath=none", dest, "true")
}

func sshRun(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "ssh", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// keyWorks logs in to srv with the private key in a file and nothing of
// ferrybox: neither its agent nor its configuration.
func (e *env) keyWorks(k keys.Key, srv *sshdtest.SSHD) bool {
	e.t.Helper()
	pem, _, err := e.m.PrivatePEM(k)
	if err != nil {
		e.t.Fatal(err)
	}
	f := filepath.Join(e.t.TempDir(), "key")
	if err := os.WriteFile(f, pem, 0o600); err != nil {
		e.t.Fatal(err)
	}
	return sshRun("-F", "/dev/null", "-i", f, "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "BatchMode=yes",
		"-o", "UserKnownHostsFile="+e.path("known_hosts"), "-o", "GlobalKnownHostsFile=/dev/null", "-p", srv.Port, "root@127.0.0.1", "true") == nil
}

func (e *env) preview(req Request) Preview {
	e.t.Helper()
	p, err := e.s.StartPreview(e.old.Name, req)
	if err != nil {
		e.t.Fatal(err)
	}
	for end := time.Now().Add(90 * time.Second); p.State == "running"; {
		if time.Now().After(end) {
			e.t.Fatal("the preview does not end")
		}
		time.Sleep(20 * time.Millisecond)
		if p, err = e.s.GetPreview(p.ID); err != nil {
			e.t.Fatal(err)
		}
	}
	if p.State != "done" {
		e.t.Fatalf("preview: %+v", p)
	}
	return p
}

// begin previews, starts and waits until ferrybox stops working on it.
func (e *env) begin(req Request) Rotation {
	e.t.Helper()
	p := e.preview(req)
	rot, err := e.s.Begin(context.Background(), e.old.Name, p.ID, p.Confirm)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.wait(rot.ID)
}

func (e *env) wait(id string) Rotation {
	e.t.Helper()
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		rot, err := e.s.Get(id)
		if err != nil {
			e.t.Fatal(err)
		}
		if !rot.Running {
			return rot
		}
	}
	e.t.Fatal("the rotation does not end")
	return Rotation{}
}

func (e *env) resume(id string) Rotation {
	e.t.Helper()
	if _, err := e.s.Resume(id); err != nil {
		e.t.Fatal(err)
	}
	return e.wait(id)
}

func (e *env) key(id string) keys.Key {
	e.t.Helper()
	k, err := e.m.Resolve(id)
	if err != nil {
		e.t.Fatal(err)
	}
	return k
}

// has reports whether k's line is in root's authorized_keys.
func (e *env) has(srv *sshdtest.SSHD, k keys.Key) bool {
	return strings.Contains(srv.AuthorizedKeys(e.t), strings.Fields(k.PublicKey)[1])
}

func (e *env) states(rot Rotation) string {
	var out []string
	for _, s := range rot.Servers {
		out = append(out, s.Dest+"="+s.State)
	}
	return strings.Join(out, " ")
}

func (e *env) want(rot Rotation, state, servers string) {
	e.t.Helper()
	if rot.State != state || e.states(rot) != servers {
		b, _ := json.MarshalIndent(rot, "", " ")
		e.t.Fatalf("rotation %s, %s; want %s, %s\n%s", rot.State, e.states(rot), state, servers, b)
	}
}

// httpAPI serves the routes as the dashboard gets them.
func (e *env) httpAPI() func(method, path string, body, out any) int {
	srv := httptest.NewServer(api.NewHTTPHandler(backend{}, e.s.Routes()...))
	e.t.Cleanup(srv.Close)
	return func(method, path string, body, out any) int {
		e.t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewReader(b))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			e.t.Fatal(err)
		}
		defer resp.Body.Close()
		if out != nil {
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
				e.t.Fatal(err)
			}
		}
		return resp.StatusCode
	}
}
