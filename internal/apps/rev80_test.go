package apps

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"
)

type leakStore struct{ *memStore }

func (leakStore) Variables(context.Context, int64) ([]Variable, int, error) { return nil, 2, nil }
func (leakStore) Values(_ context.Context, _ int64, rev int) ([]EnvEntry, error) {
	if rev == 2 {
		return nil, nil
	}
	return []EnvEntry{{Name: "OLD_KEY", Value: "s3cret"}}, nil
}

const rmodel = `{"services": {"web": {"image": "registry.example.com/example/kuma:2", "volumes": [{"type":"volume","source":"data","target":"/app/data"}]}}, "volumes": {"data": {}}}`

func rengine(t *testing.T) (*Engine, *memStore, *fakeHost, context.Context) {
	srv, _ := fakeRegistry(t)
	st := newMemStore()
	host := &fakeHost{model: rmodel}
	host.state = func(int64, string) (bool, *HostState) { return true, nil }
	e := &Engine{Store: st, Runner: host, Registry: &Registry{HTTP: srv.Client(), Base: map[string]string{"registry.example.com": srv.URL}}, Poll: time.Millisecond, Retry: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); e.Wait() })
	return e, st, host, ctx
}

type cap struct {
	scripts []string
	Runner
}

func (c *cap) Run(ctx context.Context, h, s string, in []byte) (string, error) {
	c.scripts = append(c.scripts, s)
	return c.Runner.Run(ctx, h, s, in)
}

func TestR1NameInjection(t *testing.T) {
	e, _, h, ctx := rengine(t)
	c := &cap{Runner: h}
	e.Runner = c
	p, err := e.PlanNew(ctx, NewApp{Name: "x$(touch /tmp/pwn)", Host: "a", Source: SourceRef{Kind: SourceCompose, Compose: "x"}}, true)
	t.Log("refused:", p.Refused, err)
	for _, s := range c.scripts {
		if strings.Contains(s, "$(touch /tmp/pwn)") {
			t.Log("INJECTED:", s)
		}
	}
}

func up(e *Engine, st *memStore) {
	st.apps["shop"] = App{ID: 1, Name: "shop", Source: SourceRef{Kind: SourceCompose, Compose: "x"}, Environments: []Environment{{ID: 1, App: "shop", Name: DefaultEnvironment, Hosts: []HostRef{{Host: "a"}}}}}
	v := Version{App: "shop", Environment: "production", Number: 1}
	st.versions = append(st.versions, v)
	st.current = 1
	st.nextDep = 0
}

func hs(d Deployment, s State) *HostState {
	return &HostState{Format: 1, App: "shop", Environment: "production", Deployment: d.ID, Run: d.Run, State: s}
}

func TestR2StaleFrom(t *testing.T) {
	e, st, h, ctx := rengine(t)
	up(e, st)
	e.Start(ctx, nil)
	p1, err := e.PlanUpdate(ctx, "shop", "production")
	if err != nil || p1.Confirm == "" {
		t.Fatal(err, p1.Refused)
	}
	d1, _ := e.Deploy(ctx, p1.Confirm)
	waitFor(t, "l1", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.launches) == 1 })
	p2, _ := e.PlanUpdate(ctx, "shop", "production")
	d2, err := e.Deploy(ctx, p2.Confirm)
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.state = func(id int64, run string) (bool, *HostState) {
		if id == d1.ID {
			return false, hs(d1, StateLive)
		}
		return true, nil
	}
	h.mu.Unlock()
	waitFor(t, "2 ended", func() bool { x, _ := st.Deployment(ctx, d2.ID); return IsEnd(x.State) })
	if x, _ := st.Deployment(ctx, d2.ID); x.State != StateStopped || len(h.launches) != 1 {
		t.Fatal(x)
	}
	t.Log("second stopped, one launch")
}

func TestR3StopOldBroken(t *testing.T) {
	e, st, h, ctx := rengine(t)
	up(e, st)
	st.versions = append(st.versions, Version{Number: 2}, Version{Number: 3})
	st.current = 3
	st.deps[5] = Deployment{ID: 5, Run: "run005", App: "shop", Environment: "production", Host: "a", From: 1, To: 2, State: StateBroken}
	st.deps[6] = Deployment{ID: 6, Run: "run006", App: "shop", Environment: "production", Host: "a", From: 1, To: 3, State: StateLive}
	h.state = func(id int64, run string) (bool, *HostState) {
		return false, hs(Deployment{ID: 5, Run: "run005"}, StateWentBack)
	}
	_, err := e.Stop(ctx, 5)
	time.Sleep(50 * time.Millisecond)
	st.mu.Lock()
	defer st.mu.Unlock()
	t.Logf("err %v; launches %d back=%v; current now %d (live was 3)", err, len(h.launches), len(h.launches) > 0, st.current)
}

func TestR4Judge(t *testing.T) {
	d := Deployment{ID: 6, Run: "run006", App: "shop", Environment: "production"}
	o := Judge(d, Reading{Active: true, State: hs(Deployment{ID: 5, Run: "run005"}, StateSwitching)})
	t.Log(o.State, o.Code)
}

func TestR5Leak(t *testing.T) {
	e, st, _, ctx := rengine(t)
	up(e, st)
	st.versions[0].Variables = 1
	e.Store = leakStore{st}
	p, err := e.PlanUpdate(ctx, "shop", "production")
	t.Logf("%v %q %+v", err, p.Refused, p.Variables)
}

func TestR6Copy(t *testing.T) {
	for n, x := range map[string]string{
		"hook string true": `"post_start":[{"command":["x"],"privileged":"true"}]`,
		"hook var":         `"post_start":[{"command":["x"],"privileged":"${P}"}]`,
		"cdi devices":      `"deploy":{"resources":{"reservations":{"devices":[{"driver":"cdi","device_ids":["vendor.com/x=all"],"capabilities":["gpu"]}]}}}`,
		"config content":   `"configs":[{"source":"c","target":"/c"}]`,
		"replicas var":     `"deploy":{"replicas":"${N}"}`,
		"vol var":          `"volumes":[{"type":"volume","source":"${S}","target":"/x"}]`,
		"priv var":         `"privileged":"${P}"`,
		"pid var":          `"pid":"${P}"`,
		"cap var":          `"cap_add":["${P}"]`,
		"net container":    `"network_mode":"container:x"`,
		"net service":      `"network_mode":"service:x"`,
		"userns":           `"userns_mode":"host"`,
		"cgroup":           `"cgroup":"host"`,
		"volumes_from":     `"volumes_from":["container:x"]`,
		"develop":          `"develop":{"watch":[]}, "x-a":"b"`,
		"label_file":       `"label_file":["/etc/x"]`,
		"image mount":      `"volumes":[{"type":"image","source":"x","target":"/x"}]`,
		"raw vol":          `"volumes":["/etc:/x"]`,
		"oom":              `"oom_score_adj":-1000`,
		"logging":          `"logging":{"driver":"syslog","options":{"syslog-address":"unix:///run/docker.sock"}}`,
		"cap def":          `"cap_add":["ALL"]`,
	} {
		m := `{"services":{"web":{"image":"nginx:1",` + x + `}},"configs":{"c":{"content":"hi"}}}`
		c, err := Copy(ComposeInput{App: "a", Environment: "production", Version: 1, Model: []byte(m), Images: map[string]ImagePin{"web": {Ref: "nginx:1", Digest: digestA}}})
		t.Logf("%-18s refused=%v err=%v topconfigs=%v", n, len(c.Refused) > 0, err, strings.Contains(c.Version, `"hi"`))
	}
	m := `{"services":{"web":{"image":"nginx:1","volumes":[{"type":"volume","source":"d","target":"/x"}]}},"volumes":{"d":{"driver_opts":{"type":"none","o":"bind","device":"/etc"}}}}`
	c, _ := Copy(ComposeInput{App: "a", Environment: "production", Version: 1, Model: []byte(m), Images: map[string]ImagePin{"web": {Ref: "nginx:1", Digest: digestA}}})
	t.Log("driver_opts bind", c.Refused)
}

func TestR7LostLaunch(t *testing.T) {
	e, st, h, ctx := rengine(t)
	up(e, st)
	e.GiveUp = 20 * time.Millisecond
	h.state = func(id int64, run string) (bool, *HostState) {
		return false, hs(Deployment{ID: id, Run: run}, StateLive)
	}
	e.Runner = lost{h}
	e.Start(ctx, nil)
	p, _ := e.PlanUpdate(ctx, "shop", "production")
	d, err := e.Deploy(ctx, p.Confirm)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "unknown", func() bool { x, _ := st.Deployment(ctx, d.ID); return x.State == StateUnknown })
	x, _ := st.Deployment(ctx, d.ID)
	h.mu.Lock()
	n := len(h.launches)
	h.mu.Unlock()
	st.mu.Lock()
	cur := st.current
	st.mu.Unlock()
	t.Logf("launched on host %d times, answer lost; host's state.json says live; ferrybox: %s %s, current %d", n, x.State, x.Code, cur)
}

type lost struct{ *fakeHost }

func (l lost) Run(ctx context.Context, h, s string, in []byte) (string, error) {
	out, err := l.fakeHost.Run(ctx, h, s, in)
	if strings.Contains(s, "systemd-run") {
		return "", fmt.Errorf("%w: cut", ErrLost)
	}
	return out, err
}

func TestR8UpperTag(t *testing.T) {
	l := testLaunch()
	l.Images = []string{"minio/minio:RELEASE.2025-01-01T00-00-00Z@" + digestA}
	_, _, err := l.Script()
	t.Log(err)
}

func TestR9StopDuringSwitch(t *testing.T) {
	i := strings.Index(HelperScript, "wait_healthy() {")
	fn := HelperScript[i:]
	fn = fn[:strings.Index(fn, "\n}\n")+3]
	for _, stop := range []string{"0", "1"} {
		sc := `asked_to_stop() { [ ` + stop + ` = 1 ]; }
sleep() { :; }
docker() { case $1 in ps) echo c1;; inspect) echo "running healthy 0 ${RC:-0} web";; esac; }
` + fn + `
wait_healthy old 120; echo "healthy old version, stop=` + stop + `: rc=$? why=$why"
RC=2; wait_healthy old 120; echo "restarted twice long ago, stop=` + stop + `: rc=$? why=$why"`
		out, err := exec.Command("/bin/dash", "-c", sc).CombinedOutput()
		t.Log(string(out), err)
	}
}
