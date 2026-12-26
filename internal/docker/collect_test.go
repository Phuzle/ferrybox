package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
)

func testStore(tb testing.TB, now func() time.Time) *store {
	tb.Helper()
	r := db.NewRegistry()
	RegisterMigrations(r)
	d, err := db.OpenFile(context.Background(), filepath.Join(tb.TempDir(), "t.db"), r)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { d.Close() })
	return newStore(d.DB, now)
}

// fakeBox is a container of the fake Docker.
type fakeBox struct {
	ID, Name, State, Status string
	Labels                  map[string]string
	Inspect                 map[string]any // over the usual
	CPU, In, Out, R, W      uint64
	Usage, Cache            int64
	HostNet                 bool
}

// fakeEngine is a Docker with containers whose counters the test turns.
type fakeEngine struct {
	mu      sync.Mutex
	boxes   []*fakeBox
	now     time.Time // the counters' clock
	asked   map[string]int
	writes  []string
	events  chan string
	past    []string
	perStat int // the most stats at once
	inStat  int
}

func newFakeEngine() *fakeEngine {
	return &fakeEngine{now: time.Date(2026, 6, 1, 12, 0, 5, 0, time.UTC), asked: map[string]int{}, events: make(chan string, 10)}
}

func id64(n int) string { return fmt.Sprintf("%064x", n) }

func (f *fakeEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/v1.44")
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method != http.MethodGet {
		f.writes = append(f.writes, r.Method+" "+path)
	}
	find := func() *fakeBox {
		for _, b := range f.boxes {
			if strings.HasPrefix(path, "/containers/"+b.ID+"/") {
				return b
			}
		}
		return nil
	}
	switch {
	case path == "/_ping":
		io.WriteString(w, "OK")
	case path == "/version":
		io.WriteString(w, `{"Version":"29.0.0","Arch":"arm64"}`)
	case path == "/info":
		io.WriteString(w, `{"NCPU":4,"MemTotal":8000000000,"DockerRootDir":"/var/lib/docker"}`)
	case path == "/events":
		if r.URL.Query().Get("until") != "" { // what it remembers
			f.asked["past"]++
			for _, e := range f.past {
				io.WriteString(w, e+"\n")
			}
			return
		}
		f.asked["events"]++
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		f.mu.Unlock()
		defer f.mu.Lock()
		for {
			select {
			case e := <-f.events:
				io.WriteString(w, e+"\n")
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
				return
			}
		}
	case path == "/containers/json":
		kind := "list"
		if r.URL.Query().Get("size") != "" {
			kind = "size"
		}
		var filter struct{ ID []string }
		if v := r.URL.Query().Get("filters"); v != "" {
			kind = "some"
			json.Unmarshal([]byte(v), &filter)
		}
		f.asked[kind]++
		out := []map[string]any{}
		for _, b := range f.boxes {
			if kind == "some" && !slices.Contains(filter.ID, b.ID) {
				continue
			}
			l := map[string]any{"Id": b.ID, "Names": []string{"/other/alias", "/" + b.Name}, "Image": "img:" + b.Name, "State": b.State, "Status": b.Status, "Labels": b.Labels,
				"Ports": []map[string]any{{"IP": "0.0.0.0", "PrivatePort": 80, "PublicPort": 8080, "Type": "tcp"}, {"IP": "::", "PrivatePort": 80, "PublicPort": 8080, "Type": "tcp"},
					{"IP": "127.0.0.1", "PrivatePort": 5432, "PublicPort": 5432, "Type": "tcp"}, {"PrivatePort": 9000, "Type": "tcp"}}}
			if kind == "size" {
				l["SizeRw"] = 4096
			}
			out = append(out, l)
		}
		json.NewEncoder(w).Encode(out)
	case strings.HasSuffix(path, "/json"):
		b := find()
		if b == nil {
			http.Error(w, `{"message":"no such container"}`, http.StatusNotFound)
			return
		}
		f.asked["inspect"]++
		in := map[string]any{"Id": b.ID, "Created": "2026-06-01T00:00:00Z", "Path": "/entry", "Args": []string{"--password=hunter2", "serve"}, "RestartCount": 2,
			"State":           map[string]any{"StartedAt": "2026-06-01T10:00:00Z", "FinishedAt": "2026-06-01T11:00:00Z", "ExitCode": 137},
			"Config":          map[string]any{"Image": "img", "Env": []string{"PATH=/usr/local/sbin:/usr/bin", "DB_PASSWORD=hunter2"}},
			"HostConfig":      map[string]any{"RestartPolicy": map[string]any{"Name": "always"}, "Memory": 1 << 30, "CpuQuota": 150000, "CpuPeriod": 100000, "LogConfig": map[string]any{"Type": "json-file", "Config": map[string]string{"max-size": "10m", "max-file": "3"}}, "PortBindings": map[string]any{"80/tcp": []map[string]string{{"HostIp": "", "HostPort": "8080"}}}},
			"Mounts":          []map[string]any{{"Type": "volume", "Name": "data", "Source": "/var/lib/docker/volumes/data/_data", "Destination": "/data", "RW": true}},
			"NetworkSettings": map[string]any{"Networks": map[string]any{"bridge": map[string]any{"IPAddress": "172.17.0.2"}}}}
		for k, v := range b.Inspect {
			in[k] = v
		}
		json.NewEncoder(w).Encode(in)
	case strings.HasSuffix(path, "/stats"):
		b := find()
		if q := r.URL.Query(); q.Get("stream") != "false" || q.Get("one-shot") != "true" {
			http.Error(w, `{"message":"that would take a second"}`, http.StatusBadRequest)
			return
		}
		f.asked["stats"]++
		f.inStat++
		f.perStat = max(f.perStat, f.inStat)
		f.mu.Unlock()
		time.Sleep(time.Millisecond)
		f.mu.Lock()
		f.inStat--
		if b == nil {
			http.NotFound(w, r)
			return
		}
		st := map[string]any{"read": f.now, "cpu_stats": map[string]any{"cpu_usage": map[string]any{"total_usage": b.CPU}},
			"memory_stats": map[string]any{"usage": b.Usage, "stats": map[string]any{"inactive_file": b.Cache, "anon": 1, "file": 2}},
			"blkio_stats":  map[string]any{"io_service_bytes_recursive": []map[string]any{{"op": "read", "value": b.R}, {"op": "Write", "value": b.W}}}}
		if !b.HostNet {
			st["networks"] = map[string]any{"eth0": map[string]any{"rx_bytes": b.In, "tx_bytes": b.Out}, "eth1": map[string]any{"rx_bytes": 0, "tx_bytes": 0}}
		}
		json.NewEncoder(w).Encode(st)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeEngine) count(what string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked[what]
}

// testService is a service on f, without its loops.
func testService(tb testing.TB, f *fakeEngine) (*Service, *Client) {
	tb.Helper()
	dir, err := os.MkdirTemp("", "fbd")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "d.sock")
	serveSocket(tb, path, f)
	c := NewClient(path)
	tb.Cleanup(c.Close)
	s := &Service{Now: func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now }}
	s.sys = &system{getenv: func(string) string { return "" }, socket: path, proc: filepath.Join(dir, "proc"), contained: func() bool { return false },
		alive: func(int) bool { return false }, run: func(context.Context, string, ...string) ([]byte, error) {
			return nil, fmt.Errorf("nothing is run here")
		}}
	s.init(testStore(tb, s.now), slog.New(slog.DiscardHandler))
	s.apply(verdict{health: Healthy, place: place{socket: path, provider: ProviderOther}, client: c})
	return s, c
}

func (f *fakeEngine) turn(d time.Duration, do func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	if do != nil {
		do()
	}
}

func shown(t *testing.T, s *Service, name string) Container {
	t.Helper()
	for _, c := range s.Containers().Containers {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no container %s", name)
	return Container{}
}

func TestCollect(t *testing.T) {
	f := newFakeEngine()
	compose := func(service, needs string) map[string]string {
		return map[string]string{labelProject: "shop", labelService: service, labelNeeds: needs}
	}
	web := &fakeBox{ID: id64(1), Name: "shop-web-1", State: "running", Status: "Up 2 hours", Labels: compose("web", "db:service_healthy:false"), CPU: 5e9, Usage: 300 << 20, Cache: 100 << 20, In: 1000}
	pg := &fakeBox{ID: id64(2), Name: "shop-db-1", State: "running", Status: "Up 2 hours (unhealthy)", Labels: compose("db", ""), HostNet: true}
	old := &fakeBox{ID: id64(3), Name: "old", State: "exited", Status: "Exited (137) 1 hour ago", Labels: map[string]string{"org.testcontainers": "true"}}
	f.boxes = []*fakeBox{web, pg, old}
	s, c := testService(t, f)
	ctx := short(t)
	if err := s.readList(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	got := shown(t, s, "shop-web-1")
	if got.State != StateRunning || got.Usage != nil || got.Restarts != 2 || got.Restart != "always" || got.MemLimit != 1<<30 || got.CPULimit != 1.5 || got.LogCap != 30<<20 ||
		len(got.DependsOn) != 1 || got.DependsOn[0] != "shop-db-1" || got.Since.Hour() != 10 || got.Exit != nil || got.Temporary {
		t.Errorf("web = %+v", got)
	}
	if p := got.Ports; len(p) != 3 || p[0] != (Port{8080, 80, "tcp", true}) || p[1] != (Port{5432, 5432, "tcp", false}) || p[2] != (Port{0, 9000, "tcp", false}) {
		t.Errorf("ports = %+v", got.Ports)
	}
	if got := shown(t, s, "shop-db-1"); got.State != StateUnhealthy {
		t.Errorf("db = %+v", got)
	}
	if got := shown(t, s, "old"); got.State != StateStopped || got.Exit == nil || *got.Exit != 137 || got.Since.Hour() != 11 || !got.Temporary || len(got.Ports) != 1 || !got.Ports[0].Open {
		t.Errorf("old = %+v", got)
	}

	// The first reading only gives something to compare with.
	s.readStats(ctx, c, true)
	if shown(t, s, "shop-web-1").Usage != nil {
		t.Error("a usage from one reading")
	}
	f.turn(10*time.Second, func() { web.CPU += 5e9; web.In += 20000; web.R += 1000; web.W += 5000 })
	s.readStats(ctx, c, true) // none is new: nothing is asked
	if n := f.count("stats"); n != 2 {
		t.Errorf("%d stats were read", n)
	}
	s.readStats(ctx, c, false)
	u := shown(t, s, "shop-web-1").Usage
	if u == nil || u.CPU != 50 || u.Memory != 200<<20 || u.NetIn != 2000 || u.NetOut != 0 || u.DiskRead != 100 || u.DiskWrite != 500 {
		t.Errorf("usage = %+v", u)
	}
	if got := shown(t, s, "shop-web-1"); got.MemPeak != 200<<20 {
		t.Errorf("peak = %d", got.MemPeak)
	}
	if u := shown(t, s, "shop-db-1").Usage; u == nil || u.NetIn != 0 {
		t.Errorf("host network: %+v", u)
	}
	// Nothing changed, so nothing is inspected again.
	before := f.count("inspect")
	if err := s.readList(ctx, c, nil); err != nil || f.count("inspect") != before {
		t.Errorf("inspected %d more, %v", f.count("inspect")-before, err)
	}

	// It started again between two rounds: no negative rate, and a new look.
	f.turn(10*time.Second, func() { web.CPU = 1e9; web.In = 0 })
	s.readStats(ctx, c, false)
	if u := shown(t, s, "shop-web-1").Usage; u != nil {
		t.Errorf("usage over a restart: %+v", u)
	}
	if err := s.readList(ctx, c, nil); err != nil || f.count("inspect") != before+1 {
		t.Errorf("inspected %d more after a restart, %v", f.count("inspect")-before, err)
	}
	// One counter alone goes back: a network was taken away.
	f.turn(10*time.Second, func() { web.CPU += 1e9 })
	s.readStats(ctx, c, false)
	f.turn(10*time.Second, func() { web.CPU += 1e9; web.In = 0 })
	s.readStats(ctx, c, false)
	if u := shown(t, s, "shop-web-1").Usage; u == nil || u.CPU != 10 || u.NetIn != 0 {
		t.Errorf("usage = %+v", u)
	}

	// Stopped, and gone.
	f.turn(0, func() { web.State, web.Status = "exited", "Exited (137) 1 second ago"; f.boxes = f.boxes[:2] })
	if err := s.readList(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	if got := shown(t, s, "shop-web-1"); got.State != StateStopped || got.Usage != nil || got.Exit == nil {
		t.Errorf("stopped: %+v", got)
	}
	if n := len(s.Containers().Containers); n != 2 {
		t.Errorf("%d containers", n)
	}
	if len(f.writes) > 0 {
		t.Errorf("Docker was changed: %v", f.writes)
	}

	// Once in a while, the sizes.
	s.readSizes(ctx, c)
	if got := shown(t, s, "shop-web-1"); got.Written != 4096 || f.count("size") != 1 {
		t.Errorf("written = %d", got.Written)
	}
}

func TestCollectAtOnce(t *testing.T) {
	f := manyBoxes(20)
	s, c := testService(t, f)
	if err := s.readList(short(t), c, nil); err != nil {
		t.Fatal(err)
	}
	s.readStats(short(t), c, false)
	if f.perStat > atOnce || f.count("stats") != 20 {
		t.Errorf("%d stats, %d at once", f.count("stats"), f.perStat)
	}
}

func TestTakeTooSoon(t *testing.T) {
	at := time.Unix(1000, 0)
	b := &box{}
	b.take(reading{at: at, cpu: 100}, at)
	if b.take(reading{at: at.Add(100 * time.Millisecond), cpu: 1e9}, at) || b.usage != nil {
		t.Errorf("a rate of 100 ms: %+v", b.usage)
	}
	if !b.take(reading{at: at.Add(2 * time.Second), cpu: 1e9 + 100}, at) || b.usage.CPU != 50 {
		t.Errorf("usage = %+v", b.usage)
	}
	// cgroup v1 names it otherwise.
	var st stats
	json.Unmarshal([]byte(`{"memory_stats":{"usage":100,"stats":{"total_inactive_file":30}}}`), &st)
	if m := st.reading().memory; m != 70 {
		t.Errorf("memory = %d", m)
	}
}

// With its loops: the list comes at once, and an event brings a new one long
// before the next round.
func TestServiceFollows(t *testing.T) {
	f := newFakeEngine()
	web := &fakeBox{ID: id64(1), Name: "web", State: "running", Status: "Up 1 second"}
	f.boxes = []*fakeBox{web}
	s0, _ := testService(t, f)
	s := &Service{sys: s0.sys}
	changes := make(chan Health, 10)
	s.Changed = func(_, is Status) { changes <- is.Health }
	s.init(testStore(t, time.Now), slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { s.watch(ctx) })
	wg.Go(func() { s.collect(ctx) })
	defer wg.Wait()
	defer cancel()
	until(t, "the first list", func() bool { return len(s.Containers().Containers) == 1 && f.count("events") == 1 })
	if h := <-changes; h != Healthy {
		t.Errorf("changed to %s", h)
	}
	if c, st := s.Client(); c == nil || st.Health != Healthy || st.Version != "29.0.0" {
		t.Errorf("client %v, %+v", c, st)
	}
	f.turn(0, func() {
		web.State, web.Status = "exited", "Exited (0)"
		f.boxes = append(f.boxes, &fakeBox{ID: id64(2), Name: "new", State: "created"}, &fakeBox{ID: id64(3), Name: "unsaid", State: "created"})
	})
	event := func(action, id string) {
		f.events <- `{"Type":"container","Action":"` + action + `","Actor":{"ID":"` + id + `"},"timeNano":1780000000000000001}`
	}
	event("die", web.ID)
	event("create", id64(2))
	until(t, "the events' containers", func() bool { l := s.Containers().Containers; return len(l) == 2 && l[1].State == StateStopped })
	if f.count("list") != 1 {
		t.Errorf("the whole list was read %d times", f.count("list"))
	}

	before := f.count("inspect")
	s.Refresh()
	until(t, "the refresh", func() bool { return f.count("inspect") == before+3 && len(s.Containers().Containers) == 3 })
	f.turn(0, func() { f.boxes = f.boxes[1:] })
	event("destroy", web.ID)
	until(t, "the end of web", func() bool { return len(s.Containers().Containers) == 2 })
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(9 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waited too long for %s", what)
		}
	}
}

// What is known goes on being shown while Docker does not answer, with the
// states as read through the virtual machine.
func TestUnreachableList(t *testing.T) {
	f := newFakeEngine()
	f.boxes = []*fakeBox{{ID: id64(1), Name: "web", State: "running"}, {ID: id64(2), Name: "job", State: "running"}, {ID: id64(3), Name: "gone", State: "running"}}
	s, c := testService(t, f)
	if err := s.readList(short(t), c, nil); err != nil {
		t.Fatal(err)
	}
	p := s.place
	f.turn(time.Minute, nil)
	s.apply(verdict{health: Unreachable, why: "x", place: p, inside: []vmRow{{ID: id64(1), Names: "web", State: "running", Status: "Up"},
		{ID: id64(2), Names: "job", State: "exited", Status: "Exited (3) now"}, {ID: id64(4), Names: "late", Image: "i", State: "running", Labels: labelProject + "=shop"}}})
	if c, st := s.Client(); c != nil || st.Health != Unreachable {
		t.Error("there is a client while Docker is unreachable")
	}
	l := s.Containers()
	if l.Health != Unreachable || len(l.Containers) != 3 || !l.At.Equal(f.now) {
		t.Fatalf("list = %+v", l)
	}
	if got := shown(t, s, "web"); got.State != StateRunning || got.Restart != "always" || got.Since.Hour() != 10 {
		t.Errorf("web = %+v", got)
	}
	if got := shown(t, s, "job"); got.State != StateStopped || got.Exit == nil || *got.Exit != 3 || !got.Since.Equal(f.now) {
		t.Errorf("job = %+v", got)
	}
	if got := shown(t, s, "late"); got.Project != "shop" || got.Ports == nil || got.DependsOn == nil {
		t.Errorf("late = %+v", got)
	}
	if d, err := s.find("late"); err != nil || d.Setup != nil {
		t.Errorf("late = %+v, %v", d, err)
	}
	// Without its machine nothing runs.
	s.apply(verdict{health: Stopped, place: p})
	if got := shown(t, s, "web"); got.State != StateStopped {
		t.Errorf("web = %+v", got)
	}
}

func TestMachine(t *testing.T) {
	mac := newFakeMac(t, "default")
	var scripts []string
	out := "cpu  100 0 100 800 0 0 0 0 0 0\ncpu  150 0 150 900 0 0 0 0 0 0\nMemTotal: 1000 kB\nMemFree: 1 kB\nMemAvailable: 600 kB\n/dev/vdb1 5000 2000 3000 40% /var/lib/docker\n"
	mac.sys.run = func(_ context.Context, name string, args ...string) ([]byte, error) {
		scripts = append(scripts, args[len(args)-1])
		return []byte(out), nil
	}
	p := mac.sys.places()[0]
	s := &Service{sys: mac.sys, Now: func() time.Time { return mac.now }}
	s.init(testStore(t, s.now), slog.New(slog.DiscardHandler))
	s.place, s.root, s.about = p, "/var/lib/docker", Machine{CPUs: 4, Memory: 999, Arch: "arm64"}
	s.readMachine(short(t), mac.now)
	m := s.statusLocked().Machine
	if m == nil || *m != (Machine{CPUs: 4, CPU: 50, Memory: 999, MemoryUsed: 400 << 10, Disk: 5000, DiskUsed: 2000, Arch: "arm64"}) {
		t.Fatalf("machine = %+v", m)
	}
	out = "cpu  150 0 150 1200 0 0 0 0 0 0\nMemTotal: 1000 kB\nMemAvailable: 600 kB\n"
	s.readMachine(short(t), mac.now)
	if m := s.statusLocked().Machine; m.CPU != 0 || strings.Contains(scripts[1], "sleep") || !strings.Contains(scripts[0], "sleep 1") {
		t.Errorf("machine = %+v from %q", m, scripts)
	}
	// It started again: its counters are lower.
	out = "cpu  1 0 1 10 0 0 0 0 0 0\nMemTotal: 1000 kB\nMemAvailable: 600 kB\n"
	s.readMachine(short(t), mac.now)
	if s.counts != (cpuCount{}) {
		t.Error("counts of another start are kept")
	}
	// Not a path to put into a shell.
	mac.sys.readLoad(short(t), p, "/x; rm -rf /", false)
	if last := scripts[len(scripts)-1]; strings.Contains(last, "rm") {
		t.Errorf("script = %q", last)
	}

	// Linux, without a machine in between.
	mac.write("proc/stat", "cpu  1 1 1 1\ncpu0 1 1 1 1\n")
	mac.write("proc/meminfo", "MemTotal: 10 kB\nMemFree: 3 kB\nMemAvailable: 4 kB\n")
	l, err := mac.sys.readLoad(short(t), place{socket: "/x"}, mac.home, false)
	if err != nil || l.total != 10<<10 || l.free != 4<<10 || len(l.counts) != 1 || l.counts[0] != (cpuCount{3, 4}) {
		t.Errorf("load = %+v, %v", l, err)
	}
}

func TestLogSizes(t *testing.T) {
	mac := newFakeMac(t, "default")
	mac.sys.run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		return []byte("100 abc/abc-json.log\n50 abc/abc-json.log.1\n7 def/local-logs/container.log\nnonsense\n"), nil
	}
	got := mac.sys.logSizes(short(t), mac.sys.places()[0], "/var/lib/docker")
	if len(got) != 2 || got["abc"] != 150 || got["def"] != 7 {
		t.Errorf("sizes = %v", got)
	}
	mac.write("root/containers/abc/abc-json.log", "12345")
	if got := mac.sys.logSizes(short(t), place{}, filepath.Join(mac.home, "root")); got["abc"] != 5 {
		t.Errorf("sizes = %v", got)
	}
	for in, want := range map[string]int64{"10m": 10 << 20, "1g": 1 << 30, "500": 500, "20MB": 20 << 20, "": 0, "x": 0} {
		if got := parseSize(in); got != want {
			t.Errorf("parseSize(%q) = %d", in, got)
		}
	}
}

func TestRoutes(t *testing.T) {
	f := newFakeEngine()
	f.boxes = []*fakeBox{{ID: id64(1), Name: "web", State: "running", CPU: 1}, {ID: id64(2), Name: "never", State: "created"}}
	s, c := testService(t, f)
	mux := http.NewServeMux()
	for _, r := range s.Routes() {
		mux.Handle(r.Pattern, r.Handler)
	}
	get := func(path string, want int, out any) string {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != want {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		body := w.Body.String()
		if out != nil {
			if err := json.Unmarshal([]byte(body), out); err != nil {
				t.Fatal(err)
			}
		}
		return body
	}
	if err := s.readList(short(t), c, nil); err != nil {
		t.Fatal(err)
	}
	s.readStats(short(t), c, false)
	f.turn(10*time.Second, nil)
	s.readStats(short(t), c, false)

	var st Status
	if body := get("/v1/docker", 200, &st); st.Health != Healthy || strings.Contains(body, `"evidence": null`) {
		t.Errorf("status: %s", body)
	}
	var l Containers
	if body := get("/v1/docker/containers", 200, &l); len(l.Containers) != 2 || strings.Contains(body, `"ports": null`) || strings.Contains(body, `"depends_on": null`) {
		t.Errorf("containers: %s", body)
	}
	for _, name := range []string{"web", id64(1)} {
		var d Detail
		body := get("/v1/docker/containers/"+name, 200, &d)
		if strings.Contains(body, "hunter2") || d.Name != "web" || d.Setup == nil || len(d.Setup.Env) != 2 || !d.Setup.Env[1].Hidden || d.Setup.Env[0].Hidden ||
			d.Setup.Command[1] != "--password="+Hidden || d.Setup.Mounts[0].Source != "data" || d.Setup.Networks[0].Name != "bridge" {
			t.Errorf("%s: %s", name, body)
		}
	}
	get("/v1/docker/containers/nope", 404, nil)
	var h Series
	get("/v1/docker/containers/web/history?range=1h", 200, &h)
	if n := len(h.CPU); n != 360 || h.Step != 10 || h.CPU[n-1] == nil && h.CPU[n-2] == nil || h.CPU[0] != nil || len(h.NetIn) != n {
		t.Errorf("history: %+v", h)
	}
	get("/v1/docker/containers/never/history", 200, &h)
	get("/v1/docker/containers/nope/history", 404, nil)
	get("/v1/docker/history?range=2h", 400, nil)
	h = Series{}
	get("/v1/docker/history?range=1h", 200, &h)
	if len(h.CPU) != 60 || h.Step != 60 || h.NetIn != nil {
		t.Errorf("machine: %d points of %d", len(h.CPU), h.Step)
	}
	var u OwnUsage
	if get("/v1/docker/usage", 200, &u); u.Memory <= 0 || u.History <= 0 {
		t.Errorf("usage = %+v", u)
	}
	// Before it starts.
	w := httptest.NewRecorder()
	(&Service{}).Routes()[0].Handler.ServeHTTP(w, httptest.NewRequest("GET", "/v1/docker", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("not started: %d", w.Code)
	}
}

func manyBoxes(n int) *fakeEngine {
	f := newFakeEngine()
	for i := range n {
		f.boxes = append(f.boxes, &fakeBox{ID: id64(i + 1), Name: fmt.Sprintf("app-%d", i), State: "running", Status: "Up 2 hours", CPU: uint64(i) * 1e6, Usage: int64(i) << 20,
			Labels: map[string]string{labelProject: "p", labelService: fmt.Sprint(i), "org.opencontainers.image.description": strings.Repeat("x", 200)}})
	}
	return f
}

// BenchmarkRound is one round with 40 containers, the fake Docker's work
// included.
func BenchmarkRound(b *testing.B) {
	f := manyBoxes(40)
	s, c := testService(b, f)
	ctx := context.Background()
	if err := s.readList(ctx, c, nil); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	before, _ := cpuTime()
	for b.Loop() {
		f.turn(10*time.Second, func() {
			for _, x := range f.boxes {
				x.CPU += 1e8
			}
		})
		s.readStats(ctx, c, false)
	}
	after, _ := cpuTime()
	b.ReportMetric(float64(after-before)/float64(b.N)/1e6, "cpu-ms/op")
}
