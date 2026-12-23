package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	stdlog "log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/web/webtest"
)

// shortTempDir returns a temp folder whose socket path fits the 104-byte
// limit; t.TempDir adds the test name and can be too long on macOS.
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "fb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ferrybox.lock")
	l1, err := AcquireLock(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = AcquireLock(path)
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("second AcquireLock: %v, want ErrLocked", err)
	}
	if want := "pid " + strconv.Itoa(os.Getpid()); !strings.Contains(err.Error(), want) {
		t.Errorf("error %q does not name %q", err, want)
	}
	if err := l1.Release(); err != nil {
		t.Fatal(err)
	}
	l2, err := AcquireLock(path)
	if err != nil {
		t.Fatalf("AcquireLock after Release: %v", err)
	}
	l2.Release()
}

// The lock must hold against another process, and the kernel must drop it
// when the holder dies without releasing.
func TestLockAcrossProcesses(t *testing.T) {
	if os.Getenv("FERRYBOX_LOCK_HELPER") != "" {
		return // the helper runs through TestMain
	}
	path := filepath.Join(t.TempDir(), "ferrybox.lock")
	tryInChild := func() (code int, out string) {
		cmd := exec.Command(os.Args[0], "-test.run=^$")
		cmd.Env = append(os.Environ(), "FERRYBOX_LOCK_HELPER="+path)
		b, err := cmd.CombinedOutput()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), string(b)
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0, string(b)
	}

	l, err := AcquireLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if code, out := tryInChild(); code != 3 {
		t.Errorf("child got the lock while we hold it: code %d, %s", code, out)
	}
	l.Release()
	if code, out := tryInChild(); code != 0 {
		t.Errorf("child could not take a free lock: code %d, %s", code, out)
	}

	// A holder that exits without Release (as a crash would) leaves no
	// stale lock.
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "FERRYBOX_LOCK_HELPER="+path, "FERRYBOX_LOCK_HOLD=1")
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 6)
	if _, err := stdout.Read(buf); err != nil || string(buf[:4]) != "held" {
		t.Fatalf("helper did not report holding: %q %v", buf, err)
	}
	if _, err := AcquireLock(path); !errors.Is(err, ErrLocked) {
		t.Errorf("lock held by child: %v, want ErrLocked", err)
	}
	cmd.Process.Kill()
	cmd.Wait()
	l, err = AcquireLock(path)
	if err != nil {
		t.Fatalf("lock still held after the holder was killed: %v", err)
	}
	l.Release()
}

func TestMain(m *testing.M) {
	if path := os.Getenv("FERRYBOX_LOCK_HELPER"); path != "" {
		l, err := AcquireLock(path)
		switch {
		case errors.Is(err, ErrLocked):
			os.Exit(3)
		case err != nil:
			os.Stderr.WriteString(err.Error())
			os.Exit(1)
		}
		if os.Getenv("FERRYBOX_LOCK_HOLD") != "" {
			os.Stdout.WriteString("held\n")
			time.Sleep(time.Minute) // killed by the test
		}
		l.Release()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestResolveWorkspace(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	t.Setenv(WorkspaceEnv, "")
	if ws, _ := ResolveWorkspace(""); ws.Dir != filepath.Join(home, ns.Name()) {
		t.Errorf("default = %q", ws.Dir)
	}
	t.Setenv(WorkspaceEnv, "~/fb-env")
	if ws, _ := ResolveWorkspace(""); ws.Dir != filepath.Join(home, "fb-env") {
		t.Errorf("env = %q", ws.Dir)
	}
	if ws, _ := ResolveWorkspace("/srv/fb"); ws.Dir != "/srv/fb" {
		t.Errorf("flag = %q, want flag to win over env", ws.Dir)
	}
	wd, _ := os.Getwd()
	if ws, _ := ResolveWorkspace("rel"); ws.Dir != filepath.Join(wd, "rel") {
		t.Errorf("relative = %q", ws.Dir)
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, DefaultConfig()) {
		t.Errorf("first load = %+v", cfg)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("default config not written: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("config mode = %o", fi.Mode().Perm())
	}

	for body, wantErr := range map[string]string{
		`{"log_level": "debug"}`:            "",
		`{"http_addr": "[::1]:9000"}`:       "",
		`{"http_addr": "localhost:9000"}`:   "",
		`{"http_addr": "0.0.0.0:7319"}`:     "not a loopback",
		`{"http_addr": "192.168.1.2:7319"}`: "not a loopback",
		`{"http_addr": "7319"}`:             "http_addr",
		`{"log_level": "loud"}`:             "log_level",
		`{"allowed_hosts": ["ferrybox.localhost", "FB.Localhost", "127.0.0.2", "::1"]}`: "",
		`{"allowed_hosts": ["my-mac.local"]}`:                                           "under .localhost",
		`{"allowed_hosts": ["evil.example"]}`:                                           "under .localhost",
		`{"allowed_hosts": ["192.168.1.2"]}`:                                            "not a loopback",
		`{"allowed_hosts": ["*.localhost"]}`:                                            "allowed_hosts",
		`{"allowed_hosts": ["ferrybox.localhost:443"]}`:                                 "allowed_hosts",
		`{"dashboard_url": "https://ferrybox.localhost"}`:                               "",
		`{"dashboard_url": "https://ferrybox.localhost:8443"}`:                          "",
		`{"dashboard_url": "http://ferrybox.localhost"}`:                                "dashboard_url",
		`{"dashboard_url": "https://ferrybox.localhost/"}`:                              "dashboard_url",
		`{"dashboard_url": "https://ferrybox.localhost:0"}`:                             "dashboard_url",
		`{"dashboard_url": "https://ferrybox.localhost:"}`:                              "dashboard_url",
		`{"dashboard_url": "https://me@ferrybox.localhost"}`:                            "dashboard_url",
		`{"dashboard_url": "https://localhost"}`:                                        "dashboard_url",
		`{"dashboard_url": "https://evil.example"}`:                                     "dashboard_url",
		`{"allowed_hosts": ["http://x"]}`:                                               "allowed_hosts",
		`{"push_addr": "0.0.0.0:7320"}`:                                                 "",
		`{"push_addr": "7320"}`:                                                         "push_addr",
		`{"push_addr": "127.0.0.1:"}`:                                                   "push_addr",
		`{"htp_addr": "127.0.0.1:1"}`:                                                   "unknown field",
		`{`:                                                                             "unexpected EOF",
	} {
		os.WriteFile(path, []byte(body), 0o600)
		_, err := LoadConfig(path)
		if (err == nil) != (wantErr == "") || (err != nil && !strings.Contains(err.Error(), wantErr)) {
			t.Errorf("%s: err = %v, want %q", body, err, wantErr)
		}
	}
	os.WriteFile(path, []byte(`{"log_level": "debug"}`), 0o600)
	if cfg, _ := LoadConfig(path); cfg.HTTPAddr != DefaultHTTPAddr || cfg.LogLevel != "debug" || cfg.PushAddr != DefaultPushAddr {
		t.Errorf("partial config = %+v, want defaults for missing fields", cfg)
	}
}

func startT(t *testing.T, dir string) *Daemon {
	t.Helper()
	d, err := Start(context.Background(), Options{Workspace: Workspace{Dir: dir}, HTTPAddr: "127.0.0.1:0", Version: "test", Commit: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Shutdown(context.Background()) })
	return d
}

func TestServeAndShutdown(t *testing.T) {
	dir := shortTempDir(t)
	d := startT(t, dir)
	ws := Workspace{Dir: dir}

	for path, want := range map[string]os.FileMode{ws.SocketPath(): 0o600, ws.ConfigPath(): 0o600, ws.LogPath(): 0o600, dir: 0o700} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("%s mode = %o, want %o", path, got, want)
		}
	}

	// Over the socket, as the CLI does.
	ctx := context.Background()
	st, err := api.NewSocketClient(ws.SocketPath()).Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Version != "test" || st.Commit != "abc" || st.PID != os.Getpid() || st.Workspace != dir || st.HTTPAddr != d.HTTPAddr() || st.Schema["core"] < 1 ||
		st.Terminal != "terminal" || st.HoldFor != "12h" || st.SSHDir != "~/.ssh/"+ns.Name() {
		t.Errorf("socket status = %+v", st)
	}

	// Over HTTP, as the dashboard does: only after signing in.
	resp, err := http.Get("http://" + d.HTTPAddr() + "/v1/status")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("http status without a session: %d, want 401", resp.StatusCode)
	}
	resp, err = webtest.SignIn(t, d.DB().DB, d.HTTPAddr()).Get("http://" + d.HTTPAddr() + "/v1/status")
	if err != nil {
		t.Fatal(err)
	}
	var st2 api.Status
	json.NewDecoder(resp.Body).Decode(&st2)
	resp.Body.Close()
	if resp.StatusCode != 200 || st2.PID != os.Getpid() {
		t.Errorf("http status %d, %+v", resp.StatusCode, st2)
	}

	// A foreign Host header (DNS rebinding) is refused on HTTP.
	req, _ := http.NewRequest("GET", "http://"+d.HTTPAddr()+"/v1/status", nil)
	req.Host = "evil.example"
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("foreign Host: %v %v, want 403", resp.Status, err)
	}

	// A second daemon in the same workspace is refused and touches nothing.
	if _, err := Start(ctx, Options{Workspace: ws, HTTPAddr: "127.0.0.1:0"}); !errors.Is(err, ErrLocked) {
		t.Fatalf("second Start: %v, want ErrLocked", err)
	}
	if _, err := api.NewSocketClient(ws.SocketPath()).Status(ctx); err != nil {
		t.Errorf("first daemon broken by the second Start: %v", err)
	}

	if err := d.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ws.SocketPath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("socket left behind after shutdown: %v", err)
	}
	if _, err := api.NewSocketClient(ws.SocketPath()).Status(ctx); !errors.Is(err, api.ErrNotRunning) {
		t.Errorf("status after shutdown: %v, want ErrNotRunning", err)
	}
	logData, _ := os.ReadFile(ws.LogPath())
	if !strings.Contains(string(logData), `"msg":"ferrybox serving"`) || !strings.Contains(string(logData), `"msg":"stopped"`) {
		t.Errorf("log missing start/stop lines:\n%s", logData)
	}

	// The workspace is free again, and a stale socket file is replaced.
	os.WriteFile(ws.SocketPath(), nil, 0o600)
	d2 := startT(t, dir)
	if _, err := api.NewSocketClient(d2.SocketPath()).Status(ctx); err != nil {
		t.Errorf("restart: %v", err)
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	dir := shortTempDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{Workspace: Workspace{Dir: dir}, HTTPAddr: "127.0.0.1:0"}) }()

	sock := Workspace{Dir: dir}.SocketPath()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := api.NewSocketClient(sock).Status(context.Background()); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon did not come up")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if l, err := AcquireLock(Workspace{Dir: dir}.LockPath()); err != nil {
		t.Errorf("lock not released: %v", err)
	} else {
		l.Release()
	}
}

func TestStartRefusesNonLoopback(t *testing.T) {
	_, err := Start(context.Background(), Options{Workspace: Workspace{Dir: shortTempDir(t)}, HTTPAddr: "0.0.0.0:0"})
	if err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("err = %v", err)
	}
}

func TestStartRefusesLongSocketPath(t *testing.T) {
	dir := filepath.Join(shortTempDir(t), strings.Repeat("x", 100))
	_, err := Start(context.Background(), Options{Workspace: Workspace{Dir: dir}, HTTPAddr: "127.0.0.1:0"})
	if err == nil || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("err = %v", err)
	}
}

type fakeService struct {
	name     string
	startErr error
	log      *[]string
	stopCtx  *error // set to the stop context's Err() when stop is called
}

func (f fakeService) Name() string { return f.name }

func (f fakeService) Start(ctx context.Context, h Host) (func(context.Context) error, error) {
	if f.startErr != nil {
		return nil, f.startErr
	}
	if h.DB() == nil || h.Logger() == nil || h.Workspace().Dir == "" {
		return nil, errors.New("host is missing something")
	}
	*f.log = append(*f.log, "start "+f.name)
	return func(ctx context.Context) error {
		*f.log = append(*f.log, "stop "+f.name)
		if f.stopCtx != nil {
			*f.stopCtx = ctx.Err()
		}
		return nil
	}, nil
}

func TestServices(t *testing.T) {
	var log []string
	dir := shortTempDir(t)
	d, err := Start(context.Background(), Options{Workspace: Workspace{Dir: dir}, HTTPAddr: "127.0.0.1:0",
		Services: []Service{fakeService{name: "a", log: &log}, fakeService{name: "b", log: &log}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(log, ","); got != "start a,start b,stop b,stop a" {
		t.Errorf("order = %s", got)
	}
	logData, _ := os.ReadFile(Workspace{Dir: dir}.LogPath())
	if !strings.Contains(string(logData), `"msg":"stopped"`) || !strings.Contains(string(logData), `"msg":"service stopped","service":"a"`) {
		t.Errorf("log:\n%s", logData)
	}

	// A failing service fails Start, stops the ones before it, and frees
	// the workspace.
	log = nil
	_, err = Start(context.Background(), Options{Workspace: Workspace{Dir: dir}, HTTPAddr: "127.0.0.1:0",
		Services: []Service{fakeService{name: "a", log: &log}, fakeService{name: "agent", startErr: errors.New("boom"), log: &log}}})
	if err == nil || err.Error() != "service agent: boom" {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(log, ","); got != "start a,stop a" {
		t.Errorf("order after failure = %s", got)
	}
	if _, err := os.Stat(Workspace{Dir: dir}.SocketPath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("socket left after failed start")
	}
	startT(t, dir) // lock was released
}

func TestWorkspaceTightenedAndSymlinkRefused(t *testing.T) {
	dir := shortTempDir(t)
	os.Chmod(dir, 0o755)
	d := startT(t, dir)
	fi, _ := os.Stat(dir)
	if fi.Mode().Perm() != 0o700 {
		t.Errorf("workspace mode = %o, want 700", fi.Mode().Perm())
	}
	d.Shutdown(context.Background())
	logData, _ := os.ReadFile(Workspace{Dir: dir}.LogPath())
	if !strings.Contains(string(logData), "workspace was open to other users") {
		t.Errorf("no warning in log:\n%s", logData)
	}

	link := filepath.Join(shortTempDir(t), "ws")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	_, err := Start(context.Background(), Options{Workspace: Workspace{Dir: link}, HTTPAddr: "127.0.0.1:0"})
	if err == nil || !strings.Contains(err.Error(), "is a symlink to") || !strings.Contains(err.Error(), "-workspace or FERRYBOX_WORKSPACE") {
		t.Fatalf("symlinked workspace: %v", err)
	}
}

func TestEditConfig(t *testing.T) {
	ws := Workspace{Dir: filepath.Join(shortTempDir(t), "new")}
	set := func(u string) error { return ws.EditConfig(func(c *Config) { c.DashboardURL = u }) }
	if err := set("https://ferrybox.localhost"); err != nil {
		t.Fatal(err)
	}
	cfg, err := ReadConfig(ws.ConfigPath())
	if err != nil || cfg.DashboardURL != "https://ferrybox.localhost" || cfg.HTTPAddr != DefaultHTTPAddr {
		t.Errorf("config %+v %v", cfg, err)
	}
	// A bad value leaves the file as it was, and nothing else behind.
	before, _ := os.ReadFile(ws.ConfigPath())
	if err := set("https://evil.example"); err == nil {
		t.Error("wrote a config that does not load")
	}
	after, _ := os.ReadFile(ws.ConfigPath())
	if string(before) != string(after) {
		t.Errorf("config changed:\n%s", after)
	}
	// Through a symlink, the target changes and the link stays.
	real := filepath.Join(shortTempDir(t), "mine.json")
	os.Rename(ws.ConfigPath(), real)
	os.Symlink(real, ws.ConfigPath())
	if err := set(""); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(ws.ConfigPath()); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the symlink was replaced")
	}
	if b, _ := os.ReadFile(real); strings.Contains(string(b), "dashboard_url") {
		t.Errorf("target:\n%s", b)
	}
	if left, _ := filepath.Glob(filepath.Join(ws.Dir, ".config.json.*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestAllowedHostsFromConfig(t *testing.T) {
	dir := shortTempDir(t)
	os.WriteFile(Workspace{Dir: dir}.ConfigPath(), []byte(`{"allowed_hosts": ["ferrybox.localhost"]}`), 0o600)
	d := startT(t, dir)
	// A private client whose idle connections are closed before Shutdown,
	// which otherwise waits up to 5 s on a connection it has not read from.
	client := &http.Client{Transport: &http.Transport{}}
	defer client.CloseIdleConnections()
	// No session: an allowed Host gets as far as the password (401).
	for host, want := range map[string]int{"ferrybox.localhost": 401, "other.localhost": 403} {
		req, _ := http.NewRequest("GET", "http://"+d.HTTPAddr()+"/v1/status", nil)
		req.Host = host
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("Host %s: %d, want %d", host, resp.StatusCode, want)
		}
	}
}

func TestStdlogGoesToSlog(t *testing.T) {
	dir := shortTempDir(t)
	before := stdlog.Writer()
	d := startT(t, dir)
	stdlog.Printf("agent %d: some x/crypto complaint", 7)
	d.Shutdown(context.Background())
	if stdlog.Writer() != before {
		t.Error("log output not restored after shutdown")
	}
	logData, _ := os.ReadFile(Workspace{Dir: dir}.LogPath())
	if !strings.Contains(string(logData), `"level":"WARN","msg":"agent 7: some x/crypto complaint","from":"log"`) {
		t.Errorf("stdlib log line not in the daemon log:\n%s", logData)
	}
}

// Shutdown's ctx may be spent by the HTTP servers; services still get time.
func TestServicesStopWithTheirOwnTime(t *testing.T) {
	var log []string
	var stopErr error = errors.New("not called")
	d, err := Start(context.Background(), Options{Workspace: Workspace{Dir: shortTempDir(t)}, HTTPAddr: "127.0.0.1:0",
		Services: []Service{fakeService{name: "a", log: &log, stopCtx: &stopErr}}})
	if err != nil {
		t.Fatal(err)
	}
	spent, cancel := context.WithCancel(context.Background())
	cancel()
	d.Shutdown(spent)
	if stopErr != nil {
		t.Errorf("service stop got a done context: %v", stopErr)
	}
}

type routedService struct{}

func (routedService) Name() string { return "routed" }
func (routedService) Start(context.Context, Host) (func(context.Context) error, error) {
	return nil, nil
}
func (routedService) Routes() []api.Route {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.WriteJSON(w, 200, map[string]string{"ok": r.PathValue("x")})
	})
	return []api.Route{
		{Pattern: "GET /v1/thing/{x}", Handler: ok},
		{Pattern: "POST /v1/thing/{x}", Handler: ok, SocketOnly: true},
	}
}

// A service's routes are on the socket; SocketOnly ones stay off HTTP.
func TestServiceRoutes(t *testing.T) {
	dir := shortTempDir(t)
	d, err := Start(context.Background(), Options{Workspace: Workspace{Dir: dir}, HTTPAddr: "127.0.0.1:0", Services: []Service{routedService{}}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	var out map[string]string
	c := api.NewSocketClient(d.SocketPath())
	if err := c.Get(context.Background(), "/v1/thing/a", &out); err != nil || out["ok"] != "a" {
		t.Errorf("socket GET: %v %v", out, err)
	}
	if err := c.Post(context.Background(), "/v1/thing/b", &out); err != nil || out["ok"] != "b" {
		t.Errorf("socket POST: %v %v", out, err)
	}
	hc := webtest.SignIn(t, d.DB().DB, d.HTTPAddr())
	resp, err := hc.Get("http://" + d.HTTPAddr() + "/v1/thing/c")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("HTTP GET: %d", resp.StatusCode)
	}
	resp, err = hc.Post("http://"+d.HTTPAddr()+"/v1/thing/d", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == 200 {
		t.Error("a SocketOnly route answered on HTTP")
	}
}

// The HTTP address serves the dashboard app at / without a session.
func TestDashboardServed(t *testing.T) {
	d := startT(t, shortTempDir(t))
	c := &http.Client{Transport: &http.Transport{}}
	defer c.CloseIdleConnections()
	resp, err := c.Get("http://" + d.HTTPAddr() + "/ssh/hosts")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "built without its dashboard") {
		t.Errorf("GET /ssh/hosts: %d %s", resp.StatusCode, body)
	}
	// Not on the socket.
	var out map[string]any
	if err := api.NewSocketClient(d.SocketPath()).Get(context.Background(), "/", &out); err == nil {
		t.Error("the socket serves /")
	}
}

// streamService serves a response that lasts until the daemon's Closing.
type streamService struct{ closing <-chan struct{} }

func (s *streamService) Name() string { return "stream" }
func (s *streamService) Start(_ context.Context, h Host) (func(context.Context) error, error) {
	s.closing = h.(interface{ Closing() <-chan struct{} }).Closing()
	return nil, nil
}
func (s *streamService) Routes() []api.Route {
	return []api.Route{{Pattern: "GET /v1/stream", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		http.NewResponseController(w).Flush()
		select {
		case <-s.closing:
		case <-r.Context().Done():
		}
	})}}
}

// Closing lets long-lived responses end, so Shutdown does not wait them out.
func TestClosingEndsStreams(t *testing.T) {
	d, err := Start(context.Background(), Options{Workspace: Workspace{Dir: shortTempDir(t)}, HTTPAddr: "127.0.0.1:0", Services: []Service{&streamService{}}})
	if err != nil {
		t.Fatal(err)
	}
	hc := webtest.SignIn(t, d.DB().DB, d.HTTPAddr())
	resp, err := hc.Get("http://" + d.HTTPAddr() + "/v1/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	select {
	case <-d.Closing():
		t.Fatal("Closing closed before Shutdown")
	default:
	}
	start := time.Now()
	if err := d.Shutdown(context.Background()); err != nil {
		t.Errorf("Shutdown: %v", err)
	}
	if took := time.Since(start); took > ShutdownTimeout/2 {
		t.Errorf("Shutdown took %v with a stream open", took)
	}
}
