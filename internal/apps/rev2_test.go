package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// Second look at T-114. Each test FAILS while the fault it names is there.

func dep(id int64, from, to int, s State, code string) Deployment {
	return Deployment{ID: id, Run: fmt.Sprintf("run%03d", id), App: "shop", Environment: "production", Host: "a", From: from, To: to, State: s, Code: code}
}

// N1: 5 runs, 6 waits in the queue; 5 ends broken; 6 is ended as stopped by
// ferrybox. Now 5 must still be able to go back, or a new plan be allowed.
func TestRev2QueuedOneBlocksWayBack(t *testing.T) {
	for _, end := range []State{StateBroken, StateSwitching} { // broken; helper gone
		t.Run(string(end), func(t *testing.T) {
			e, st, h, ctx := reviewEngine(t)
			withShop(st)
			e.Start(ctx, nil)
			p1, _ := e.PlanUpdate(ctx, "shop", "production")
			d1, err := e.Deploy(ctx, p1.Confirm)
			if err != nil {
				t.Fatal(err)
			}
			waitFor(t, "launch", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.launches) == 1 })
			p2, _ := e.PlanUpdate(ctx, "shop", "production")
			d2, err := e.Deploy(ctx, p2.Confirm)
			if err != nil {
				t.Fatal(err)
			}
			h.mu.Lock()
			h.state = func(int64, string) (bool, *HostState) { return false, hostState(d1, end) }
			h.mu.Unlock()
			waitFor(t, "second ended", func() bool { x, _ := st.Deployment(ctx, d2.ID); return IsEnd(x.State) })
			a, _ := st.Deployment(ctx, d1.ID)
			b, _ := st.Deployment(ctx, d2.ID)
			t.Logf("first: %s %s; second: %s %q", a.State, a.Code, b.State, b.Error)
			_, serr := e.Stop(ctx, d1.ID)
			p, _ := e.PlanUpdate(ctx, "shop", "production")
			if serr != nil && p.Refused != "" {
				t.Fatalf("no way out:\n Stop: %v\n plan: %s", serr, p.Refused)
			}
		})
	}
}

// N2: the launch never arrived, ferrybox restarts meanwhile, the host comes
// back: its state.json is the deployment before.
func TestRev2LostLaunchThenRestart(t *testing.T) {
	e, st, h, ctx := reviewEngine(t)
	withShop(st)
	st.nextDep = 6
	st.deps[5] = dep(5, 0, 1, StateLive, "")
	h.down = true
	st.deps[6] = dep(6, 1, 1, StateUnknown, CodeNoAnswer) // as run() saves it after GiveUp
	h.state = func(int64, string) (bool, *HostState) {
		return false, hostState(dep(5, 0, 1, StateLive, ""), StateLive)
	}
	e.Start(ctx, []Deployment{st.deps[6]}) // the daemon started again
	time.Sleep(20 * time.Millisecond)
	h.mu.Lock()
	h.down = false
	h.mu.Unlock()
	waitFor(t, "read", func() bool { x, _ := st.Deployment(ctx, 6); return x.Code != CodeNoAnswer })
	x, _ := st.Deployment(ctx, 6)
	t.Logf("after the host is back: %s %s %q", x.State, x.Code, x.Error)
	_, serr := e.Stop(ctx, 6)
	p, _ := e.PlanUpdate(ctx, "shop", "production")
	dm := &Daemon{}
	dm.engine = e
	if serr != nil && p.Refused != "" {
		t.Fatalf("no way out (nothing ran on the host at all):\n Stop: %v\n plan: %s", serr, p.Refused)
	}
}

// N2b: for an unknown deployment delete is refused too, on the real store
// and routes.
func TestRev2UnknownCantBeDeleted(t *testing.T) {
	st := testStoreRev2(t)
	ctx := context.Background()
	if _, err := st.CreateApp(ctx, App{Name: "shop", Title: "shop", Source: SourceRef{Kind: SourceCompose, Compose: "x"}}, "gone-host"); err != nil {
		t.Fatal(err)
	}
	id, _ := st.EnvironmentID(ctx, "shop", "production")
	v, err := st.AddVersion(ctx, id, Version{Compose: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := st.AddDeployment(ctx, id, Deployment{Host: "gone-host", To: v.Number})
	if err != nil {
		t.Fatal(err)
	}
	d.State, d.Code = StateUnknown, CodeNoAnswer
	_ = st.SaveDeployment(ctx, d)
	dm := &Daemon{}
	dm.SetStore(st)
	dm.engine = &Engine{Store: st, Runner: &fakeHost{down: true}, OwnerName: "t"}
	mux := http.NewServeMux()
	for _, rt := range dm.Routes() {
		mux.Handle(rt.Pattern, rt.Handler)
	}
	for _, c := range [][2]string{{"DELETE", "/v1/apps/shop"}, {"POST", "/v1/apps/shop/environments/production/stop"}, {"POST", fmt.Sprintf("/v1/apps/deployments/%d/stop", d.ID)}} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(c[0], c[1], nil))
		t.Logf("unknown: %s %s: %d %s", c[0], c[1], w.Code, strings.TrimSpace(w.Body.String()))
	}
	// Ended, but the host is gone for good: confirmed delete.
	d.State, d.Code = StateStopped, CodeNoHost
	_ = st.SaveDeployment(ctx, d)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("DELETE", "/v1/apps/shop", nil))
	var ref ErrorAnswer
	_ = json.Unmarshal(w.Body.Bytes(), &ref)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("DELETE", "/v1/apps/shop?confirm="+ref.Confirm, nil))
	if w.Code >= 300 {
		t.Fatalf("an app on a host that is gone can't be removed: %d %s", w.Code, w.Body)
	}
}

// N3: Stop on a broken deployment: until the back helper has the lock,
// state.json still says broken. The active unit must win.
func TestRev2BackReadsOldEnd(t *testing.T) {
	e, st, h, ctx := reviewEngine(t)
	withShop(st)
	st.nextDep = 5
	st.versions = append(st.versions, Version{ID: 2, Number: 2})
	st.deps[5] = dep(5, 1, 2, StateBroken, CodeBackFailed)
	h.state = func(int64, string) (bool, *HostState) { return true, hostState(dep(5, 1, 2, "", ""), StateBroken) }
	e.Start(ctx, nil)
	if _, err := e.Stop(ctx, 5); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	h.mu.Lock()
	h.state = func(int64, string) (bool, *HostState) { return false, hostState(dep(5, 1, 2, "", ""), StateWentBack) }
	h.mu.Unlock()
	time.Sleep(100 * time.Millisecond)
	if x, _ := st.Deployment(ctx, 5); x.State != StateWentBack {
		t.Fatalf("the host went back; ferrybox says %s %s and stopped reading", x.State, x.Code)
	}
}

// ctxStore fails as database/sql and the secret store do once ctx ended.
type ctxStore struct {
	*memStore
	in   chan struct{}
	once *sync.Once
}

func (s ctxStore) Values(ctx context.Context, id int64, rev int) ([]EnvEntry, error) {
	s.once.Do(func() { close(s.in) })
	<-ctx.Done()
	return nil, ctx.Err()
}

// N4: ferrybox is stopped while a waiting deployment is being prepared.
func TestRev2DaemonStopEndsWaiting(t *testing.T) {
	e, st, _, _ := reviewEngine(t)
	withShop(st)
	st.versions = append(st.versions, Version{ID: 2, Number: 2})
	st.nextDep = 5
	st.deps[5] = dep(5, 1, 2, StateWaiting, "")
	in := make(chan struct{})
	e.Store = ctxStore{st, in, &sync.Once{}}
	ctx, cancel := context.WithCancel(context.Background())
	e.Start(ctx, []Deployment{st.deps[5]})
	<-in
	cancel()
	e.Wait()
	if x, _ := st.Deployment(context.Background(), 5); x.State != StateWaiting {
		t.Fatalf("stopping ferrybox ended the deployment: %s %q", x.State, x.Error)
	}
}

// hang is a host whose login never answers (a laptop that slept).
type hang struct{ *fakeHost }

func (h hang) Run(ctx context.Context, host, s string, in []byte) (string, error) {
	if strings.Contains(s, "systemd-run") {
		<-ctx.Done()
		return "", fmt.Errorf("%w: %w", ErrLost, ctx.Err())
	}
	return h.fakeHost.Run(ctx, host, s, in)
}

// N5: a launch has no time limit.
func TestRev2LaunchHangs(t *testing.T) {
	e, st, h, ctx := reviewEngine(t)
	withShop(st)
	st.versions = append(st.versions, Version{ID: 2, Number: 2, Sum: digestA}) // a sum, or the launch is refused before ssh
	e.GiveUp = 10 * time.Millisecond
	e.Runner = hang{h}
	var limited bool
	e.Runner = runnerFunc(func(c context.Context, host, s string, in []byte) (string, error) {
		if strings.Contains(s, "systemd-run") {
			_, limited = c.Deadline()
		}
		return "ferrybox:started\n", errors.New("x")
	})
	st.deps[5] = dep(5, 1, 2, StateWaiting, "")
	st.nextDep = 5
	e.Start(ctx, []Deployment{st.deps[5]})
	waitFor(t, "end", func() bool { x, _ := st.Deployment(ctx, 5); return IsEnd(x.State) })
	if !limited {
		t.Fatal("the launch's ssh has no deadline (and the ssh options have no ServerAliveInterval)")
	}
}

type runnerFunc func(context.Context, string, string, []byte) (string, error)

func (f runnerFunc) Run(c context.Context, h, s string, in []byte) (string, error) {
	return f(c, h, s, in)
}

// launchOnMac runs a launch script against a temp root with stubs.
func runLaunch(t *testing.T, root string, l Launch, dockerStub string) string {
	t.Helper()
	bin := filepath.Join(root, "stub")
	_ = os.MkdirAll(bin, 0o755)
	_ = os.MkdirAll(filepath.Join(root, "ferry"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "ferry", "owner"), []byte(`{"id":"owner-0123456789","name":"x"}`), 0o644)
	for n, b := range map[string]string{"id": "echo 0", "systemctl": "echo inactive", "systemd-run": "exit 0", "flock": "exit 0", "docker": dockerStub, "sync": "exit 0"} {
		_ = os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"+b+"\n"), 0o755)
	}
	s, in, err := l.Script()
	if err != nil {
		t.Fatal(err)
	}
	s = strings.ReplaceAll(s, ServerRoot, filepath.Join(root, "ferry"))
	s = strings.ReplaceAll(s, "/run/systemd/system", bin)
	c := exec.Command("/bin/dash", "-c", s)
	c.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	c.Stdin = strings.NewReader(string(in))
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	return string(out)
}

// N6: Docker does not answer for a moment: the data service's files are
// overwritten, and the next "up -d" makes the database new from another image.
func TestRev2DataRewrittenWhenDockerDown(t *testing.T) {
	root := t.TempDir()
	l := testLaunch()
	l.Data = &DataFiles{Compose: "postgres:16\n", Env: "PW='old'\n"}
	t.Log(runLaunch(t, root, l, "exit 0"))
	f := filepath.Join(root, "ferry/apps/shop/production/data/compose.yaml")
	l2 := l
	l2.Deployment, l2.Run, l2.To = 43, "abcdef", 8
	l2.Data = &DataFiles{Compose: "postgres:17\n", Env: "PW='new'\n"}
	runLaunch(t, root, l2, "echo c1") // a data container exists
	if b, _ := os.ReadFile(f); string(b) != "postgres:16\n" {
		t.Fatalf("control: %q", b)
	}
	l2.Deployment = 44
	t.Log(runLaunch(t, root, l2, "echo 'Cannot connect to the Docker daemon' >&2; exit 1"))
	if b, _ := os.ReadFile(f); string(b) != "postgres:16\n" {
		t.Fatalf("docker ps failed and data/compose.yaml became %q", b)
	}
}

// N7: the first deployment's database starts and stops at once (no
// POSTGRES_PASSWORD): its container exists, so the corrected variables never
// reach data/.env.
func TestRev2FirstDataCantBeCorrected(t *testing.T) {
	root := t.TempDir()
	l := testLaunch()
	l.From, l.To = 0, 1
	l.Data = &DataFiles{Compose: "{}\n", Env: "PW=''\n"}
	runLaunch(t, root, l, "exit 0")
	l.Deployment, l.Run, l.To = 43, "abcdef", 2
	l.Data = &DataFiles{Compose: "{}\n", Env: "PW='set now'\n"}
	runLaunch(t, root, l, "echo c1") // the crashed database's container
	if b, _ := os.ReadFile(filepath.Join(root, "ferry/apps/shop/production/data/.env")); !strings.Contains(string(b), "set now") {
		t.Fatalf("nothing was ever live, and data/.env is still %q", b)
	}
}

const macStubs = `sed() { if [ "$1" = -i ]; then shift; /usr/bin/sed -i '' "$@"; else /usr/bin/sed "$@"; fi; }
flock() { :; }
sync() { :; }
tidy() { :; }
`

// N8: a first deployment whose site Caddy refuses leaves the bad site file.
func TestRev2BadSiteLeft(t *testing.T) {
	top := t.TempDir()
	e := filepath.Join(top, "apps/shop/production")
	d := filepath.Join(e, "deployments/1")
	_ = os.MkdirAll(d, 0o755)
	_ = os.MkdirAll(filepath.Join(top, "caddy/sites"), 0o755)
	_ = os.WriteFile(filepath.Join(d, "site.caddy"), []byte("bad site\n"), 0o600)
	fns := helperFuncs(t, "say", "js", "step", "end_step", "write_state", "finish", "caddy_reload", "caddy_uncut", "caddy_site", "caddy_new", "caddy_old", "set_current", "bring_back")
	out := runSh(t, "top="+top+" e="+e+" d="+d+` app=shop env=production id=1 run=run001 FROM=0 TO=1 STOP_SECONDS=1 state=x current=0 code= error= started=2026-01-02T03:04:05Z ended= unit=u helper=h step_now=
`+macStubs+`docker() { return 1; }
`+fns+`step switching
caddy_new || bring_back health "Caddy did not take the new site"
`)
	t.Log(out)
	if b, err := os.ReadFile(filepath.Join(top, "caddy/sites/shop.production.caddy")); err == nil {
		t.Fatalf("the site Caddy refused stays and breaks every later reload: %q", b)
	}
}

// N9: a tab in docker compose's words makes state.json no JSON.
func TestRev2TabInNote(t *testing.T) {
	e := t.TempDir()
	runSh(t, "e="+e+" d="+e+` app=shop env=production id=1 run=run001 FROM=0 TO=1 state=x current=0 code= error= started=2026-01-02T03:04:05Z ended= unit=u helper=h step_now=
`+macStubs+helperFuncs(t, "say", "js", "step", "end_step", "write_state", "finish")+`step checking
finish stopped "" "docker compose does not take version 1: a	b"
`)
	b, _ := os.ReadFile(filepath.Join(e, "state.json"))
	if _, err := parseReading("ferrybox:units inactive inactive\nferrybox:state " + strings.TrimSpace(string(b)) + "\nferrybox:log 0\n"); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
}

// N10: include written with an escape.
func TestRev2IncludeEscaped(t *testing.T) {
	if CheckComposeText("\"incl\\x75de\":\n  - /etc/x.yaml\nservices: {}\n") == nil {
		t.Fatal("an escaped include passes")
	}
}

func testStoreRev2(t *testing.T) *Store {
	t.Helper()
	r := db.NewRegistry()
	r.Register(MigrationDomain, Migrations()...)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), db.FileName), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return &Store{DB: d.DB, Secrets: store.NewMemory()}
}

// localHost is an SSHHost whose ssh only runs the script here, in a temp dir.
func localHost(t *testing.T, wrap string) SSHHost {
	t.Helper()
	f := filepath.Join(t.TempDir(), "ssh")
	if err := os.WriteFile(f, []byte("#!/bin/sh\ncase \" $* \" in *' -G '*) exit 0 ;; esac\nfor a; do :; done\n"+wrap+" sh -c \"$a\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return SSHHost{Name: "a", Remote: keys.Remote{SSH: f}}
}

type lockedBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// N11: a followed log shows a line only when 4 KB more have come.
func TestRev2StreamHoldsLines(t *testing.T) {
	h := localHost(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var w lockedBuf
	go h.Stream(ctx, []string{"sh", "-c", "echo first line; sleep 20"}, &w)
	time.Sleep(1500 * time.Millisecond)
	if !strings.Contains(w.String(), "first line") {
		t.Fatalf("1.5 s later the line has not come: %q", w.String())
	}
}

// N12: WriteFile over a login that is cut in the middle, and a full disk.
func TestRev2WriteFileCut(t *testing.T) {
	f := filepath.Join(t.TempDir(), "f")
	h := localHost(t, "")
	if err := h.WriteFile(context.Background(), f, []byte("good\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h = localHost(t, "head -c 100 |") // the connection ends after 100 bytes
	err := h.WriteFile(context.Background(), f, []byte(strings.Repeat("new\n", 1000)), 0o600)
	b, _ := os.ReadFile(f)
	if string(b) != "good\n" && len(b) != 4000 {
		t.Fatalf("err=%v; the file is now %d of 4000 bytes", err, len(b))
	}
}
