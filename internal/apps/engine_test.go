package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// memStore is a stand-in for the store, enough for the engine.
type memStore struct {
	mu       sync.Mutex
	apps     map[string]App
	envID    int64
	current  int
	versions []Version
	deps     map[int64]Deployment
	nextDep  int64
	values   []EnvEntry
	revision int
}

func newMemStore() *memStore { return &memStore{apps: map[string]App{}, deps: map[int64]Deployment{}} }

func (m *memStore) App(_ context.Context, name string) (App, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[name]
	if !ok {
		return App{}, fmt.Errorf("not found")
	}
	return a, nil
}
func (m *memStore) CreateApp(_ context.Context, a App, host string) (App, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.envID = 1
	a.ID = 1
	a.Environments = []Environment{{ID: 1, App: a.Name, Name: DefaultEnvironment, Hosts: []HostRef{{Host: host}}}}
	m.apps[a.Name] = a
	return a, nil
}
func (m *memStore) SetServices(context.Context, string, []Service) error { return nil }
func (m *memStore) Environment(_ context.Context, app, env string) (Environment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.apps[app]
	e := a.Environments[0]
	e.Current, e.Variables = m.current, m.revision
	return e, nil
}
func (m *memStore) EnvironmentID(context.Context, string, string) (int64, error) { return 1, nil }
func (m *memStore) SetCurrent(_ context.Context, _ int64, n int) error {
	m.mu.Lock()
	m.current = n
	m.mu.Unlock()
	return nil
}
func (m *memStore) Versions(context.Context, int64) ([]Version, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Version(nil), m.versions...), nil
}
func (m *memStore) Version(_ context.Context, _ int64, n int) (Version, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, v := range m.versions {
		if v.Number == n {
			return v, nil
		}
	}
	return Version{}, fmt.Errorf("no version %d", n)
}
func (m *memStore) AddVersion(_ context.Context, _ int64, v Version) (Version, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v.Number = len(m.versions) + 1
	v.ID = int64(v.Number)
	v.Sum, v.CodeSum = VersionSums(v)
	m.versions = append(m.versions, v)
	return v, nil
}
func (m *memStore) PlaceVersion(context.Context, int64, string) error { return nil }
func (m *memStore) AddDeployment(_ context.Context, _ int64, d Deployment) (Deployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextDep++
	d.ID, d.Run, d.State, d.App, d.Environment = m.nextDep, fmt.Sprintf("run%03d", m.nextDep), StateWaiting, "shop", DefaultEnvironment
	m.deps[d.ID] = d
	return d, nil
}
func (m *memStore) SaveDeployment(_ context.Context, d Deployment) error {
	m.mu.Lock()
	m.deps[d.ID] = d
	m.mu.Unlock()
	return nil
}
func (m *memStore) Deployment(_ context.Context, id int64) (Deployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deps[id], nil
}
func (m *memStore) DeleteApp(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, d := range m.deps {
		if d.App == name {
			delete(m.deps, id)
		}
	}
	return nil
}

func (m *memStore) Deployments(_ context.Context, f DeploymentFilter) ([]Deployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Deployment
	for id := m.nextDep + 100; id > 0; id-- {
		if d, ok := m.deps[id]; ok && (f.Limit == 0 || len(out) < f.Limit) {
			out = append(out, d)
		}
	}
	return out, nil
}
func (m *memStore) Variables(context.Context, int64) ([]Variable, int, error) {
	return []Variable{{Name: "TOKEN", Secret: true}}, m.revision, nil
}
func (m *memStore) Values(context.Context, int64, int) ([]EnvEntry, error) { return m.values, nil }
func (m *memStore) SaveVariables(context.Context, int64, int, []VariableChange) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revision++
	return m.revision, nil
}
func (m *memStore) AddDomain(context.Context, int64, Domain) (int64, error) { return 1, nil }
func (m *memStore) Owner(context.Context, string) (Owner, error) {
	return Owner{ID: "0123456789abcdef", Name: "test"}, nil
}

// fakeHost answers the engine's scripts the way a host would, with the
// helper's state.json set by the test.
type fakeHost struct {
	taken    int // the version Take finds on the host
	mu       sync.Mutex
	model    string
	launches []string
	stdin    [][]byte
	state    func(id int64, run string) (active bool, hs *HostState)
	down     bool
	stops    int
}

func (f *fakeHost) Run(_ context.Context, host, script string, stdin []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return "", fmt.Errorf("%w: no route", ErrLost)
	}
	switch {
	case strings.Contains(script, "MemAvailable"):
		return "disk 10485760\nmem 2097152\narch aarch64\n", nil
	case strings.Contains(script, "config --no-interpolate"):
		return f.model, nil
	case strings.Contains(script, "systemd-run"):
		f.launches = append(f.launches, script)
		f.stdin = append(f.stdin, stdin)
		return "ferrybox:started\n", nil
	case strings.Contains(script, "ferrybox:units"):
		var id int64
		var run string
		fmt.Sscanf(script[strings.Index(script, "deployments/")+len("deployments/"):], "%d", &id)
		i := strings.Index(script, "ferrybox-app-")
		fmt.Sscanf(script[i:], "ferrybox-app-%d-%s", &id, &run)
		run = strings.Fields(run)[0]
		active, hs := f.state(id, run)
		out := "ferrybox:units inactive inactive\n"
		if active {
			out = "ferrybox:units active inactive\n"
		}
		if hs != nil {
			b, _ := json.Marshal(hs)
			out += "ferrybox:state " + string(b) + "\n"
		} else {
			out += "ferrybox:state\n"
		}
		return out + "ferrybox:log 0\n", nil
	case strings.Contains(script, "ans differs"): // take it as it is
		return "ferrybox:ok\n", nil
	case strings.Contains(script, LabelVersion) && strings.Contains(script, `ans ok "$v"`): // what runs
		n := f.taken
		if n == 0 && f.state != nil {
			// Else what the host's helper last said is current there.
			if _, hs := f.state(0, ""); hs != nil {
				n = hs.Current
			}
		}
		if n == 0 {
			return "ferrybox:ok\n", nil
		}
		return fmt.Sprintf("ferrybox:ok %d\n", n), nil
	case strings.Contains(script, "flock -w 30 9 || ans busy"):
		return "ferrybox:ok\n", nil
	case strings.Contains(script, `: > "$d/stop"`):
		f.stops++
		return "ferrybox:ok\n", nil
	}
	return "", fmt.Errorf("no answer for %q", script)
}

type events struct {
	mu    sync.Mutex
	ended []Deployment
}

func (e *events) Changed(string, int64) {}
func (e *events) Ended(d Deployment) {
	e.mu.Lock()
	e.ended = append(e.ended, d)
	e.mu.Unlock()
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for !f() {
		if time.Now().After(end) {
			t.Fatalf("waited in vain for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestEngine(t *testing.T) {
	srv, index := fakeRegistry(t)
	st := newMemStore()
	st.values = []EnvEntry{{Name: "TOKEN", Value: "it's $x"}}
	host := &fakeHost{model: `{"services": {"web": {"image": "registry.example.com/example/kuma:2", "environment": {"TOKEN": "${TOKEN:?}"},
		"volumes": [{"type": "volume", "source": "data", "target": "/app/data"}]}}, "volumes": {"data": {}}}`}
	var hostMu sync.Mutex
	hostState := map[int64]*HostState{}
	active := map[int64]bool{}
	host.state = func(id int64, run string) (bool, *HostState) {
		hostMu.Lock()
		defer hostMu.Unlock()
		a, set := active[id]
		return a || !set, hostState[id] // launched: active until said otherwise
	}
	ev := &events{}
	e := &Engine{Store: st, Runner: host, Registry: &Registry{HTTP: srv.Client(), Base: map[string]string{"registry.example.com": srv.URL}},
		Events: ev, Poll: time.Millisecond, Retry: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); e.Wait() }()
	e.Start(ctx, nil)

	p, err := e.PlanNew(ctx, NewApp{Name: "shop", Host: "app-1", Source: SourceRef{Kind: SourceCompose, Compose: "services: {web: {image: x}}"},
		Variables: []VariableChange{{Name: "TOKEN", Value: "it's $x", Secret: true}}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if p.Refused != "" || p.Confirm == "" || p.To.Number != 1 || len(p.Services) != 1 || p.Services[0].Change != "new" || p.Gap {
		t.Fatalf("plan: %+v", p)
	}
	if p.To.Images[0].Digest != index || p.To.Images[0].Platform != ARM64 {
		t.Fatalf("pins: %+v", p.To.Images)
	}
	if _, err := e.Deploy(ctx, "nope"); err == nil {
		t.Fatal("a bad token deployed")
	}
	d, err := e.Deploy(ctx, p.Confirm)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Deploy(ctx, p.Confirm); err == nil {
		t.Fatal("a token used twice")
	}
	waitFor(t, "the launch", func() bool { host.mu.Lock(); defer host.mu.Unlock(); return len(host.launches) == 1 })
	// The secret goes on stdin, never in the script.
	if strings.Contains(host.launches[0], "it's") || !strings.Contains(string(host.stdin[0]), `TOKEN='it\'s $x'`) {
		t.Fatal("the variable is not where it belongs")
	}
	hostMu.Lock()
	active[d.ID] = true
	hostState[d.ID] = &HostState{Format: 1, App: "shop", Environment: "production", Deployment: d.ID, Run: d.Run, State: StateSwitching}
	hostMu.Unlock()
	waitFor(t, "switching", func() bool { x, _ := st.Deployment(ctx, d.ID); return x.State == StateSwitching })
	hostMu.Lock()
	hostState[d.ID] = &HostState{Format: 1, App: "shop", Environment: "production", Deployment: d.ID, Run: d.Run, State: StateLive, Current: 1}
	active[d.ID] = false
	hostMu.Unlock()
	waitFor(t, "live", func() bool { x, _ := st.Deployment(ctx, d.ID); return x.State == StateLive })
	if st.current != 1 {
		t.Fatalf("current %d", st.current)
	}

	// An update: the host goes away in the middle and comes back ended.
	st.revision = 2
	if p.Variables[0].New != "" {
		t.Fatal("a secret value is in the plan")
	}
	p2, err := e.PlanUpdate(ctx, "shop", "production")
	if err != nil || p2.Refused != "" {
		t.Fatalf("%v %+v", err, p2)
	}
	if !p2.Gap || p2.To.Number != 2 || p2.Services[0].Change != "config" && p2.Services[0].Change != "same" {
		t.Fatalf("update plan: %+v", p2.Services)
	}
	d2, err := e.Deploy(ctx, p2.Confirm)
	if err != nil {
		t.Fatal(err)
	}
	hostMu.Lock()
	active[d2.ID] = true
	hostState[d2.ID] = &HostState{Format: 1, App: "shop", Environment: "production", Deployment: d2.ID, Run: d2.Run, State: StateFetching}
	hostMu.Unlock()
	waitFor(t, "fetching", func() bool { x, _ := st.Deployment(ctx, d2.ID); return x.State == StateFetching })
	host.mu.Lock()
	host.down = true
	host.mu.Unlock()
	waitFor(t, "unknown", func() bool {
		x, _ := st.Deployment(ctx, d2.ID)
		return x.State == StateUnknown && x.Code == CodeNoAnswer && x.Known == StateFetching
	})
	hostMu.Lock()
	hostState[d2.ID] = &HostState{Format: 1, App: "shop", Environment: "production", Deployment: d2.ID, Run: d2.Run, State: StateWentBack, Code: CodeHealth, Current: 1}
	active[d2.ID] = false
	hostMu.Unlock()
	host.mu.Lock()
	host.down = false
	host.mu.Unlock()
	waitFor(t, "went back", func() bool {
		x, _ := st.Deployment(ctx, d2.ID)
		return x.State == StateWentBack && x.Code == CodeHealth
	})
	if st.current != 1 {
		t.Fatalf("current %d after going back", st.current)
	}

	// The host restarted in the middle: helper_gone, and Stop brings 1 back.
	p3, _ := e.PlanUpdate(ctx, "shop", "production")
	d3, err := e.Deploy(ctx, p3.Confirm)
	if err != nil {
		t.Fatal(err)
	}
	hostMu.Lock()
	hostState[d3.ID] = &HostState{Format: 1, App: "shop", Environment: "production", Deployment: d3.ID, Run: d3.Run, State: StateSwitching}
	active[d3.ID] = false
	hostMu.Unlock()
	waitFor(t, "helper gone", func() bool {
		x, _ := st.Deployment(ctx, d3.ID)
		return x.State == StateUnknown && x.Code == CodeHelperGone
	})
	if _, err := e.Stop(ctx, d3.ID); err != nil {
		t.Fatal(err)
	}
	host.mu.Lock()
	last := host.launches[len(host.launches)-1]
	host.mu.Unlock()
	if !strings.Contains(last, " back shop production ") {
		t.Fatalf("Stop did not start the helper that goes back:\n%s", last)
	}
	hostMu.Lock()
	hostState[d3.ID] = &HostState{Format: 1, App: "shop", Environment: "production", Deployment: d3.ID, Run: d3.Run, State: StateWentBack, Code: CodeByUser, Current: 1}
	hostMu.Unlock()
	waitFor(t, "back", func() bool { x, _ := st.Deployment(ctx, d3.ID); return x.State == StateWentBack })
}

func TestEngineRefuses(t *testing.T) {
	srv, _ := fakeRegistry(t)
	st := newMemStore()
	host := &fakeHost{model: `{"services": {"web": {"image": "registry.example.com/example/kuma:2", "network_mode": "host"}}}`}
	e := &Engine{Store: st, Runner: host, Registry: &Registry{HTTP: srv.Client(), Base: map[string]string{"registry.example.com": srv.URL}}}
	p, err := e.PlanNew(context.Background(), NewApp{Name: "shop", Host: "app-1", Source: SourceRef{Kind: SourceCompose, Compose: "x"}}, true)
	if err != nil || p.Refused == "" || p.Confirm != "" {
		t.Fatalf("%v %+v", err, p)
	}
	host.model = `{"services": {"web": {"image": "registry.example.com/example/private:1"}}}`
	p, err = e.PlanNew(context.Background(), NewApp{Name: "shop", Host: "app-1", Source: SourceRef{Kind: SourceCompose, Compose: "x"}}, true)
	if !errors.Is(err, ErrNeedsLogin) {
		t.Fatalf("private image: %v %q", err, p.Refused)
	}
	host.model = `{"services": {"web": {"image": "registry.example.com/example/kuma:2", "environment": {"A": "${NEED:?}"}}}}`
	p, _ = e.PlanNew(context.Background(), NewApp{Name: "shop", Host: "app-1", Source: SourceRef{Kind: SourceCompose, Compose: "x"}}, true)
	if !strings.Contains(p.Refused, "NEED") {
		t.Fatalf("missing variable: %q", p.Refused)
	}
	// New app asks for it (T-116 should 13): what it reads and misses, with
	// the services it would have; given, the plan is not refused.
	if !slices.Equal(p.Missing, []string{"NEED"}) || !slices.Contains(p.Reads, "NEED") || p.To == nil || len(p.To.Services) != 1 || p.Confirm != "" {
		t.Fatalf("missing: %+v", p)
	}
	p, _ = e.PlanNew(context.Background(), NewApp{Name: "shop", Host: "app-1", Source: SourceRef{Kind: SourceCompose, Compose: "x"}, Variables: []VariableChange{{Name: "NEED", Value: "x"}}}, true)
	if p.Refused != "" || len(p.Missing) != 0 {
		t.Fatalf("given: %q %v", p.Refused, p.Missing)
	}
}
