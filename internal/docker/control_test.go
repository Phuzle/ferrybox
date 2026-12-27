package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/history/historytest"
)

func init() {
	afterForce, logFlush, logAgain = 10*time.Millisecond, 5*time.Millisecond, 10*time.Millisecond
	watchRun, watchStep = 60*time.Millisecond, 10*time.Millisecond
}

const (
	webID  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	jobID  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	madeID = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	never  = "0001-01-01T00:00:00Z"
)

// ctlFakeBox is a container of ctlFakeDocker.
type ctlFakeBox struct {
	id, name, image    string
	status             string // Docker's word
	exit, restarts     int
	started, finished  string
	tty                bool
	mem, swap          int64
	nano, period, quot int64
	used, cache        int64
	log                []byte
	labels             map[string]string
}

// ctlFakeDocker is a Docker with a memory. Handlers for a path in over go first.
type ctlFakeDocker struct {
	t    *testing.T
	mu   sync.Mutex
	box  map[string]*ctlFakeBox
	have map[string]bool // images
	over map[string]http.HandlerFunc
	asks []string // "METHOD path?query"
	body map[string][]byte
}

func newCtlFakeDocker(t *testing.T) *ctlFakeDocker {
	return &ctlFakeDocker{t: t, over: map[string]http.HandlerFunc{}, body: map[string][]byte{}, have: map[string]bool{"app:1": true}, box: map[string]*ctlFakeBox{
		webID: {id: webID, name: "web", image: "app:1", status: "running", started: "2026-12-26T10:00:00Z", finished: never, used: 300 << 20, cache: 100 << 20},
		jobID: {id: jobID, name: "job", image: "app:1", status: "exited", exit: 3, started: "2026-12-26T09:00:00Z", finished: "2026-12-26T09:30:00Z"},
	}}
}

func (f *ctlFakeDocker) find(ref string) *ctlFakeBox {
	for _, b := range f.box {
		if b.name == ref || strings.HasPrefix(b.id, ref) {
			return b
		}
	}
	return nil
}

func dockerNo(w http.ResponseWriter, code int, text string) {
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"message": text})
}

func (f *ctlFakeDocker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	path, ok := strings.CutPrefix(r.URL.Path, apiVersion)
	if !ok && path != "/_ping" {
		f.t.Errorf("path %s", r.URL.Path)
	}
	key := r.Method + " " + path
	f.mu.Lock()
	f.asks = append(f.asks, strings.TrimSuffix(key+"?"+r.URL.RawQuery, "?"))
	if len(body) > 0 {
		f.body[key] = body
	}
	over := f.over[key]
	f.mu.Unlock()
	if over != nil {
		over(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	part := strings.Split(strings.TrimPrefix(path, "/"), "/")
	switch {
	case path == "/info":
		io.WriteString(w, `{"MemTotal": 8589934592, "NCPU": 4}`)
	case path == "/containers/json":
		io.WriteString(w, `[{"Names":["/web"],"Ports":[{"PublicPort":18080,"PrivatePort":80,"Type":"tcp"},{"PrivatePort":81,"Type":"tcp"}]}]`)
	case path == "/containers/create":
		b := &ctlFakeBox{id: madeID, name: r.URL.Query().Get("name"), status: "created", started: never, finished: never}
		if b.name == "" {
			b.name = "happy_ferry"
		}
		f.box[madeID] = b
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, `{"Id":%q,"Warnings":[]}`, madeID)
	case part[0] == "images":
		if name := strings.TrimSuffix(strings.TrimPrefix(path, "/images/"), "/json"); f.have[name] {
			io.WriteString(w, `{"Config":{"ExposedPorts":{"80/tcp":{},"53/udp":{}}}}`)
		} else {
			dockerNo(w, 404, "No such image: "+name)
		}
	case part[0] == "networks":
		switch part[1] {
		case "shop":
			io.WriteString(w, `{"Name":"shop","Driver":"bridge"}`)
		case "feedface0123":
			io.WriteString(w, `{"Name":"host","Driver":"host"}`)
		default:
			dockerNo(w, 404, "no such network")
		}
	case part[0] == "volumes":
		dockerNo(w, 404, "no such volume")
	case part[0] == "containers":
		f.container(w, r, part, body)
	default:
		f.t.Errorf("%s was not expected", key)
		dockerNo(w, 500, "what?")
	}
}

func (f *ctlFakeDocker) container(w http.ResponseWriter, r *http.Request, part []string, body []byte) {
	b := f.find(part[1])
	if b == nil {
		dockerNo(w, 404, "No such container: "+part[1])
		return
	}
	what := r.Method
	if len(part) > 2 {
		what += " " + part[2]
	}
	switch what {
	case "GET json":
		json.NewEncoder(w).Encode(map[string]any{
			"Id": b.id, "Name": "/" + b.name, "Created": "2026-12-26T08:00:00Z", "RestartCount": b.restarts,
			"State":      map[string]any{"Status": b.status, "ExitCode": b.exit, "StartedAt": b.started, "FinishedAt": b.finished},
			"Config":     map[string]any{"Image": b.image, "Tty": b.tty},
			"HostConfig": map[string]any{"Memory": b.mem, "MemorySwap": b.swap, "NanoCpus": b.nano, "CpuPeriod": b.period, "CpuQuota": b.quot, "RestartPolicy": map[string]any{"Name": "no"}},
		})
	case "POST start", "POST restart":
		if what == "POST start" && b.status == "running" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		b.status, b.started = "running", "2026-12-26T11:00:00Z"
		w.WriteHeader(http.StatusNoContent)
	case "POST stop":
		b.status, b.finished, b.exit = "exited", "2026-12-26T11:00:00Z", 0
		w.WriteHeader(http.StatusNoContent)
	case "DELETE":
		if b.status == "running" {
			dockerNo(w, 409, "it runs")
			return
		}
		delete(f.box, b.id)
		w.WriteHeader(http.StatusNoContent)
	case "GET stats":
		fmt.Fprintf(w, `{"memory_stats":{"usage":%d,"stats":{"inactive_file":%d}}}`, b.used, b.cache)
	case "GET logs":
		w.Write(b.log)
	case "POST update":
		// Docker's own rules: 0 is "leave it".
		var u limitChange
		json.Unmarshal(body, &u)
		if u.Memory != 0 {
			if u.Memory > b.swap && u.MemorySwap == 0 {
				dockerNo(w, 409, "Memory limit should be smaller than already set memoryswap limit, update the memoryswap at the same time")
				return
			}
			if u.MemorySwap == -1 && b.swap > 0 {
				dockerNo(w, 500, "memory+swap limit should be >= memory limit") // runc has the old one still
				return
			}
			b.mem = u.Memory
		}
		if u.MemorySwap != 0 {
			b.swap = u.MemorySwap
		}
		if u.NanoCpus != 0 {
			if b.period > 0 || b.quot > 0 {
				dockerNo(w, 409, "Conflicting options: Nano CPUs cannot be updated as CPU Period has already been set")
				return
			}
			b.nano = u.NanoCpus
		}
		if u.CpuPeriod != 0 {
			b.period = u.CpuPeriod
		}
		if u.CpuQuota != 0 {
			b.quot = u.CpuQuota
		}
		io.WriteString(w, `{"Warnings":null}`)
	default:
		f.t.Errorf("%s of a container was not expected", what)
	}
}

// took returns the requests since the last call that change something.
func (f *ctlFakeDocker) took() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for _, a := range f.asks {
		if !strings.HasPrefix(a, "GET ") {
			out = append(out, a)
		}
	}
	f.asks = nil
	return out
}

type ctlHost struct {
	dir     string
	closing chan struct{}
	log     io.Writer
}

func (h ctlHost) Workspace() daemon.Workspace { return daemon.Workspace{Dir: h.dir} }
func (h ctlHost) DB() *db.DB                  { return nil }
func (h ctlHost) Logger() *slog.Logger        { return slog.New(slog.NewTextHandler(h.log, nil)) }
func (h ctlHost) Closing() <-chan struct{}    { return h.closing }

type ctlBackend struct{}

func (ctlBackend) Status(context.Context) (api.Status, error) { return api.Status{}, nil }

// ctlRig is a Control on a fake Docker. page is the dashboard's side, and
// cli the socket's.
type ctlRig struct {
	*Control
	t         *testing.T
	docker    *ctlFakeDocker
	cl        *Client
	st        Status
	refreshed int
	history   *historytest.Log
	page, cli http.Handler
	unlocked  bool
	log       *bytes.Buffer
	mu        sync.Mutex
	closing   chan struct{}
	stop      func(context.Context) error
}

func (g *ctlRig) Client() (*Client, Status) { return g.cl, g.st }
func (g *ctlRig) Refresh() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refreshed++
}

func (g *ctlRig) Write(p []byte) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.log.Write(p)
}

func newCtlRig(t *testing.T) *ctlRig {
	t.Helper()
	// Real, as macOS's temporary folder is behind a symlink.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	g := &ctlRig{t: t, docker: newCtlFakeDocker(t), history: &historytest.Log{}, closing: make(chan struct{}), log: &bytes.Buffer{}}
	g.cl = fakeDocker(t, g.docker)
	g.Control = &Control{Engine: g, History: g.history, Home: home,
		Unlocked: func(*http.Request) bool { return g.unlocked },
		Hide:     func(s string) string { return strings.ReplaceAll(s, "hunter2", "[hidden]") }}
	ws := filepath.Join(home, "box")
	for _, d := range []string{ws, filepath.Join(home, "project", "site"), filepath.Join(home, ".ssh", "keys"), filepath.Join(home, "Library", "Mail")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if g.stop, err = g.Control.Start(context.Background(), ctlHost{ws, g.closing, g}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := g.stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	g.page, g.cli = api.NewHTTPHandler(ctlBackend{}, g.Routes()...), api.NewHandler(ctlBackend{}, g.Routes()...)
	return g
}

// ask sends a request, wants its status and reads the answer into out.
func (g *ctlRig) ask(h http.Handler, method, path, body string, want int, out any) string {
	g.t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	if w.Code != want {
		g.t.Fatalf("%s %s: %d %s, want %d", method, path, w.Code, w.Body, want)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			g.t.Fatalf("%s %s: %v in %s", method, path, err, w.Body)
		}
	}
	return w.Body.String()
}

// refused is ask for an error: its code.
func (g *ctlRig) refused(h http.Handler, method, path, body string, want int, code string) Refusal {
	g.t.Helper()
	var no Refusal
	g.ask(h, method, path, body, want, &no)
	if no.Code != code || no.Error == "" {
		g.t.Errorf("%s %s %s: %+v, want code %s", method, path, body, no, code)
	}
	return no
}

func same(t *testing.T, what string, got, want any) {
	t.Helper()
	if g, w := fmt.Sprintf("%q", got), fmt.Sprintf("%q", want); g != w {
		t.Errorf("%s:\n got %s\nwant %s", what, g, w)
	}
}

const boxes = "/v1/docker/containers/"

func TestStartStopRestart(t *testing.T) {
	g := newCtlRig(t)
	var a Acted
	g.ask(g.page, "POST", boxes+"web/stop", "", 200, &a)
	if a.State != StateStopped || a.Exit == nil || *a.Exit != 0 || a.Name != "web" || a.ID != webID || a.Since.Hour() != 11 {
		t.Errorf("after stop: %+v", a)
	}
	// Docker's own time to wait: none is sent.
	same(t, "asked", g.docker.took(), []string{"POST /containers/" + webID + "/stop"})
	g.ask(g.cli, "POST", boxes+webID[:12]+"/start", "", 200, &a)
	if a.State != StateRunning || a.Exit != nil {
		t.Errorf("after start: %+v", a)
	}
	g.ask(g.page, "POST", boxes+"web/start", "", 200, nil) // it runs: nothing to tell
	g.ask(g.page, "POST", boxes+"web/restart", "", 200, nil)
	same(t, "timeline", g.history.Take(), []string{"docker ok web: Stopped from the dashboard", "docker ok web: Started from the command line", "docker ok web: Restarted from the dashboard"})
	if g.refreshed != 4 {
		t.Errorf("refreshed %d times", g.refreshed)
	}
}

func TestStateIsRead(t *testing.T) {
	g := newCtlRig(t)
	// It starts, and is gone again at once.
	g.docker.over["POST /containers/"+jobID+"/start"] = func(w http.ResponseWriter, _ *http.Request) {
		g.docker.box[jobID].exit = 9
		w.WriteHeader(204)
	}
	var a Acted
	g.ask(g.page, "POST", boxes+"job/start", "", 200, &a)
	if a.State != StateStopped || *a.Exit != 9 {
		t.Errorf("%+v", a)
	}
}

func TestNames(t *testing.T) {
	g := newCtlRig(t)
	for _, name := range []string{"..", "a%2Fb", "a%3Fforce=1", "%20", "-x", "a%0Ab"} {
		g.refused(g.cli, "POST", boxes+strings.Replace(name, "..", "%2E%2E", 1)+"/stop", "", 400, "bad_request")
	}
	// Docker takes the start of an ID as a name, however short.
	g.refused(g.cli, "POST", boxes+"a/stop", "", 404, "not_found")
	g.refused(g.cli, "POST", boxes+"nope/stop", "", 404, "not_found")
	same(t, "asked", g.docker.took(), []string{})
}

func TestActionFails(t *testing.T) {
	g := newCtlRig(t)
	g.docker.over["POST /containers/"+jobID+"/start"] = func(w http.ResponseWriter, _ *http.Request) {
		dockerNo(w, 500, "exec: \"run --password=hunter2\"\x1b[31m not found")
	}
	no := g.refused(g.page, "POST", boxes+"job/start", "", 502, "docker")
	same(t, "words", no.Error, `Docker says: exec: "run --password=[hidden]" not found`)
	same(t, "timeline", g.history.Take(), []string{"docker failed job: Could not start from the dashboard"})
	if strings.Contains(g.log.String(), "hunter2") {
		t.Error("a password is in the log")
	}
}

func TestNoDocker(t *testing.T) {
	g := newCtlRig(t)
	g.cl, g.st = nil, Status{Health: Stopped, Why: "Docker is turned off."}
	for _, r := range [][3]string{{"POST", boxes + "web/start"}, {"DELETE", boxes + "web"}, {"PATCH", boxes + "web/limits", `{"cpus":1}`},
		{"GET", boxes + "web/logs"}, {"GET", boxes + "web/logs/stream"}, {"GET", "/v1/docker/images"}, {"POST", "/v1/docker/run", `{"image":"app:1"}`}} {
		no := g.refused(g.page, r[0], r[1], r[2], 503, "unavailable")
		if no.Health != Stopped || no.Error != "Docker is turned off." {
			t.Errorf("%v: %+v", r, no)
		}
	}
	// The socket is there, and nobody behind it.
	g.cl = NewClient(filepath.Join(t.TempDir(), "none.sock"))
	g.refused(g.page, "POST", boxes+"web/start", "", 503, "unavailable")
}

func TestRemove(t *testing.T) {
	g := newCtlRig(t)
	g.refused(g.page, "DELETE", boxes+"web", "", 409, "not_stopped")
	g.refused(g.cli, "DELETE", boxes+"web", "", 409, "not_stopped")

	var c ConfirmRemove
	g.ask(g.page, "DELETE", boxes+"job", "", 409, &c)
	if c.Code != "confirm_needed" || c.Confirm == "" || c.Container.Name != "job" {
		t.Fatalf("%+v", c)
	}
	same(t, "asked", g.docker.took(), []string{})
	g.refused(g.page, "DELETE", boxes+"job?confirm=made-up", "", 409, "confirm_stale")
	// Bound to the container as it was shown.
	g.docker.box[jobID].finished = "2026-12-26T09:45:00Z"
	g.refused(g.page, "DELETE", boxes+"job?confirm="+c.Confirm, "", 409, "confirm_stale")
	g.ask(g.page, "DELETE", boxes+"job", "", 409, &c)
	g.ask(g.page, "DELETE", boxes+"job?confirm="+c.Confirm, "", 204, nil)
	same(t, "asked", g.docker.took(), []string{"DELETE /containers/" + jobID + "?force=0&v=0"})
	g.refused(g.page, "DELETE", boxes+"job?confirm="+c.Confirm, "", 404, "not_found")
	same(t, "timeline", g.history.Take(), []string{"docker ok job: Removed from the dashboard"})

	g.docker.box[jobID] = &ctlFakeBox{id: jobID, name: "job", status: "created", started: never, finished: never}
	g.ask(g.cli, "DELETE", boxes+"job", "", 204, nil)
}

func TestLimits(t *testing.T) {
	const mb, all = int64(1 << 20), int64(8 << 30)
	for _, tt := range []struct {
		name       string
		box        ctlFakeBox
		body       string
		mem, swap  int64
		nano, quot int64
	}{
		{"none before", ctlFakeBox{}, `{"memory":536870912,"cpus":1.5}`, 512 * mb, 1024 * mb, 1.5e9, 0},
		{"twice stays twice", ctlFakeBox{mem: 1024 * mb, swap: 2048 * mb}, `{"memory":536870912}`, 512 * mb, 1024 * mb, 0, 0},
		{"above the old swap", ctlFakeBox{mem: 256 * mb, swap: 512 * mb}, `{"memory":1073741824}`, 1024 * mb, 2048 * mb, 0, 0},
		{"no swap stays none", ctlFakeBox{mem: 256 * mb, swap: 256 * mb}, `{"memory":536870912}`, 512 * mb, 512 * mb, 0, 0},
		{"any swap stays any", ctlFakeBox{mem: 256 * mb, swap: -1}, `{"memory":536870912}`, 512 * mb, -1, 0, 0},
		{"its own swap stays", ctlFakeBox{mem: 256 * mb, swap: 356 * mb}, `{"memory":536870912}`, 512 * mb, 612 * mb, 0, 0},
		{"no limit is all", ctlFakeBox{mem: 256 * mb, swap: 512 * mb, nano: 1e9}, `{"memory":0,"cpus":0}`, all, 2 * all, 4e9, 0},
		{"no limit with any swap", ctlFakeBox{mem: 256 * mb, swap: -1}, `{"memory":0}`, all, -1, 0, 0},
		{"and back", ctlFakeBox{mem: all, swap: 2 * all}, `{"memory":536870912}`, 512 * mb, 1024 * mb, 0, 0},
		{"no limit without swap", ctlFakeBox{mem: 256 * mb, swap: 256 * mb}, `{"memory":0}`, all, all, 0, 0},
		{"a quota", ctlFakeBox{period: 50_000, quot: 50_000}, `{"cpus":2}`, 0, 0, 0, 100_000},
		{"no quota", ctlFakeBox{quot: 50_000}, `{"cpus":0}`, 0, 0, 0, -1},
		{"nothing to do", ctlFakeBox{}, `{"memory":0,"cpus":0}`, 0, 0, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := newCtlRig(t)
			b := tt.box
			b.id, b.name, b.status, b.started, b.finished = webID, "web", "running", never, never
			g.docker.box[webID] = &b
			var l Limited
			g.ask(g.page, "PATCH", boxes+"web/limits", tt.body, 200, &l)
			if b.mem != tt.mem || b.swap != tt.swap || b.nano != tt.nano || b.quot != tt.quot {
				t.Errorf("memory %d, swap %d, cpus %d, quota %d", b.mem, b.swap, b.nano, b.quot)
			}
			if tt.mem == all && (l.MemLimit != 0 || len(l.Notes) != 1) {
				t.Errorf("no limit: %+v", l)
			}
			if tt.mem != all && l.MemLimit != tt.mem {
				t.Errorf("limit: %+v", l)
			}
		})
	}
}

func TestLimitBelowUse(t *testing.T) {
	g := newCtlRig(t)
	no := g.refused(g.page, "PATCH", boxes+"web/limits", `{"memory":104857600}`, 409, "below_use")
	if no.MemoryUsed != 200<<20 || !strings.Contains(no.Error, "uses 200 MB now, more than 100 MB") {
		t.Errorf("%+v", no)
	}
	same(t, "asked", g.docker.took(), []string{})
	var l Limited
	g.ask(g.page, "PATCH", boxes+"web/limits", `{"memory":104857600,"force":true}`, 200, &l)
	if l.MemLimit != 100<<20 || len(l.Notes) != 1 {
		t.Errorf("%+v", l)
	}
	same(t, "timeline", g.history.Take(), []string{"docker ok web: Changed the limits from the dashboard (memory 100 MB)"})

	for body, code := range map[string]int{`{}`: 400, `{"memory":1000}`: 400, `{"memory":99999999999}`: 400, `{"cpus":5}`: 400, `{"cpus":-1}`: 400,
		`{"memory":"1g"}`: 400, `{"memory":0,"swap":1}`: 400, `[]`: 400, `{"cpus":1}{}`: 400} {
		g.refused(g.page, "PATCH", boxes+"web/limits", body, code, "bad_request")
	}
}

func TestImages(t *testing.T) {
	g := newCtlRig(t)
	g.docker.have["sha256:1"] = true
	g.docker.over["GET /images/json"] = func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `[{"Id":"sha256:1","RepoTags":["web:2","app:1"],"Size":7,"Created":1767225600},{"Id":"sha256:2","RepoTags":[]},{"Id":"sha256:3","RepoTags":["<none>:<none>"]}]`)
	}
	for range 2 {
		var got Images
		g.ask(g.page, "GET", "/v1/docker/images", "", 200, &got)
		same(t, "images", jsonOf(got), `{"images":[{"name":"app:1","id":"sha256:1","size":7,"created":"2026-01-01T00:00:00Z","ports":[{"container":53,"protocol":"udp"},{"container":80,"protocol":"tcp"}]},`+
			`{"name":"web:2","id":"sha256:1","size":7,"created":"2026-01-01T00:00:00Z","ports":[{"container":53,"protocol":"udp"},{"container":80,"protocol":"tcp"}]}]}`)
	}
	n := 0
	for _, a := range g.docker.asks {
		if a == "GET /images/sha256:1/json" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("asked about an image %d times", n)
	}
}

// logFrame is a piece of a log as Docker sends it without a terminal.
func logFrame(stream byte, text string) []byte {
	b := make([]byte, 8, 8+len(text))
	b[0] = stream
	binary.BigEndian.PutUint32(b[4:], uint32(len(text)))
	return append(b, text...)
}
