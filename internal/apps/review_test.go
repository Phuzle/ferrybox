package apps

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Tests for the early security look at this part: each case is one that got
// through before.

const reviewModel = `{"services": {"web": {"image": "registry.example.com/example/kuma:2", "volumes": [{"type":"volume","source":"data","target":"/app/data"}]}}, "volumes": {"data": {}}}`

func reviewEngine(t *testing.T) (*Engine, *memStore, *fakeHost, context.Context) {
	t.Helper()
	srv, _ := fakeRegistry(t)
	st := newMemStore()
	host := &fakeHost{model: reviewModel}
	host.state = func(int64, string) (bool, *HostState) { return true, nil }
	e := &Engine{Store: st, Runner: host, Registry: &Registry{HTTP: srv.Client(), Base: map[string]string{"registry.example.com": srv.URL}},
		Poll: time.Millisecond, Retry: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); e.Wait() })
	return e, st, host, ctx
}

// withShop makes the app shop with version 1 live on host a.
func withShop(st *memStore) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.apps["shop"] = App{ID: 1, Name: "shop", Source: SourceRef{Kind: SourceCompose, Compose: "x"},
		Environments: []Environment{{ID: 1, App: "shop", Name: DefaultEnvironment, Hosts: []HostRef{{Host: "a"}}}}}
	st.versions = append(st.versions, Version{ID: 1, App: "shop", Environment: DefaultEnvironment, Number: 1})
	st.current = 1
}

func hostState(d Deployment, s State) *HostState {
	return &HostState{Format: 1, App: "shop", Environment: DefaultEnvironment, Deployment: d.ID, Run: d.Run, State: s}
}

// capture keeps every script run.
type capture struct {
	Runner
	scripts []string
}

func (c *capture) Run(ctx context.Context, h, s string, in []byte) (string, error) {
	c.scripts = append(c.scripts, s)
	return c.Runner.Run(ctx, h, s, in)
}

// A1: an app's name never reaches a script unchecked.
func TestReviewNameInjection(t *testing.T) {
	e, _, h, ctx := reviewEngine(t)
	c := &capture{Runner: h}
	e.Runner = c
	bad := "x$(touch /tmp/pwn)"
	p, err := e.PlanNew(ctx, NewApp{Name: bad, Host: "a", Source: SourceRef{Kind: SourceCompose, Compose: "x"}}, true)
	if err != nil || p.Refused == "" || p.Confirm != "" {
		t.Fatalf("not refused: %v %+v", err, p)
	}
	for _, name := range []string{"Shop", "1shop", ReservedNames[0], "a b"} {
		if p, _ := e.PlanNew(ctx, NewApp{Name: name, Host: "a", Source: SourceRef{Kind: SourceCompose, Compose: "x"}}, true); p.Refused == "" {
			t.Errorf("the name %q was not refused", name)
		}
	}
	if len(c.scripts) > 0 {
		t.Fatalf("a script ran for a bad name: %q", c.scripts)
	}
	if _, err := ComposeConfigScript(bad, "production"); err == nil {
		t.Error("ComposeConfigScript took a bad app name")
	}
	if _, err := ComposeConfigScript("shop", "pro;duction"); err == nil {
		t.Error("ComposeConfigScript took a bad environment name")
	}
	if _, err := Read(ctx, c, "a", bad, "production", 1, "run001", 0); err == nil {
		t.Error("Read took a bad name")
	}
	if err := AskStop(ctx, c, "a", "shop", "$(x)", 1); err == nil {
		t.Error("AskStop took a bad name")
	}
	if err := (EnvOp{App: bad, Environment: "production", Owner: Owner{ID: "0123456789abcdef"}}).Stop(ctx, c, "a"); err == nil {
		t.Error("EnvOp took a bad name")
	}
	l := testLaunch()
	l.App = bad
	if _, _, err := l.Script(); err == nil {
		t.Error("a launch took a bad name")
	}
	if len(c.scripts) > 0 {
		t.Fatalf("a script ran for a bad name: %q", c.scripts)
	}
	s, err := ComposeConfigScript("shop", "production")
	if err != nil || !strings.Contains(s, "env -i ") || !strings.Contains(s, "COMPOSE_EXPERIMENTAL_OCI_REMOTE=0") {
		t.Fatalf("compose does not run clean:\n%s", s)
	}
}

// A2: a waiting deployment whose From is no longer live ends as stopped,
// and the live version stays. B10: the launch says what room it needs.
func TestReviewStaleFrom(t *testing.T) {
	e, st, h, ctx := reviewEngine(t)
	withShop(st)
	e.Start(ctx, nil)
	p1, err := e.PlanUpdate(ctx, "shop", "production")
	if err != nil || p1.Confirm == "" {
		t.Fatal(err, p1.Refused)
	}
	d1, err := e.Deploy(ctx, p1.Confirm)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the first launch", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.launches) == 1 })
	p2, err := e.PlanUpdate(ctx, "shop", "production")
	if err != nil || p2.Confirm == "" || p2.From != 1 {
		t.Fatal(err, p2.Refused, p2.From)
	}
	d2, err := e.Deploy(ctx, p2.Confirm)
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.state = func(id int64, run string) (bool, *HostState) {
		if id == d1.ID {
			return false, hostState(d1, StateLive)
		}
		return true, nil
	}
	h.mu.Unlock()
	waitFor(t, "the second to end", func() bool { x, _ := st.Deployment(ctx, d2.ID); return IsEnd(x.State) })
	x, _ := st.Deployment(ctx, d2.ID)
	h.mu.Lock()
	launches, in := len(h.launches), string(h.stdin[0])
	h.mu.Unlock()
	st.mu.Lock()
	cur := st.current
	st.mu.Unlock()
	if x.State != StateStopped || x.Code != CodeReplaced || !strings.Contains(x.Error, "plan again") {
		t.Fatalf("second deployment: %s %s %q", x.State, x.Code, x.Error)
	}
	if launches != 1 {
		t.Fatalf("the second deployment was launched with From=%d", d2.From)
	}
	if cur != d1.To {
		t.Fatalf("current is %d, not %d: a stopped deployment moved it back", cur, d1.To)
	}
	if strings.Contains(in, "DISK_NEEDED=0\n") || strings.Contains(in, "MEM_NEEDED=0\n") {
		t.Fatalf("the launch needs no room:\n%s", in)
	}
}

// A3: only the environment's newest deployment can go back.
func TestReviewStopOldBroken(t *testing.T) {
	e, st, h, ctx := reviewEngine(t)
	withShop(st)
	st.versions = append(st.versions, Version{ID: 2, Number: 2}, Version{ID: 3, Number: 3})
	st.current = 3
	st.deps[5] = Deployment{ID: 5, Run: "run005", App: "shop", Environment: "production", Host: "a", From: 1, To: 2, State: StateBroken, Code: CodeBackFailed}
	st.deps[6] = Deployment{ID: 6, Run: "run006", App: "shop", Environment: "production", Host: "a", From: 1, To: 3, State: StateLive}
	st.nextDep = 6
	if _, err := e.Stop(ctx, 5); err == nil {
		t.Fatal("an old broken deployment went back")
	}
	h.mu.Lock()
	n := len(h.launches)
	h.mu.Unlock()
	if n != 0 || st.current != 3 {
		t.Fatalf("launches %d, current %d", n, st.current)
	}
	// The helper refuses the same under the host's lock.
	if !strings.Contains(HelperScript, `if [ "$newest" != "$id" ]; then`) {
		t.Fatal("the helper does not check that it is the newest deployment")
	}
}

// A4: while a deployment of the environment is unknown or broken, nothing
// new is planned or started.
func TestReviewUnresolved(t *testing.T) {
	e, st, h, ctx := reviewEngine(t)
	withShop(st)
	e.Start(ctx, nil)
	p1, _ := e.PlanUpdate(ctx, "shop", "production")
	d1, err := e.Deploy(ctx, p1.Confirm)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the first launch", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.launches) == 1 })
	p2, _ := e.PlanUpdate(ctx, "shop", "production")
	d2, err := e.Deploy(ctx, p2.Confirm)
	if err != nil {
		t.Fatal(err)
	}
	// The host restarted: the first one's helper is gone in the middle.
	h.mu.Lock()
	h.state = func(id int64, run string) (bool, *HostState) {
		if id == d1.ID {
			return false, hostState(d1, StateSwitching)
		}
		return true, nil
	}
	h.mu.Unlock()
	waitFor(t, "helper_gone", func() bool { x, _ := st.Deployment(ctx, d1.ID); return x.Code == CodeHelperGone })
	waitFor(t, "the second to end", func() bool { x, _ := st.Deployment(ctx, d2.ID); return IsEnd(x.State) })
	if x, _ := st.Deployment(ctx, d2.ID); x.State != StateStopped || !strings.Contains(x.Error, fmt.Sprint(d1.ID)) {
		t.Fatalf("second: %s %q", x.State, x.Error)
	}
	h.mu.Lock()
	n := len(h.launches)
	h.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d launches", n)
	}
	if p, err := e.PlanUpdate(ctx, "shop", "production"); err != nil || p.Refused == "" || p.Confirm != "" {
		t.Fatalf("planned after helper_gone: %v %+v", err, p)
	}
	// At the switch the helper stops every other version of the environment.
	if !strings.Contains(HelperScript, `[ -z "$v" ] || [ "$v" = "$TO" ]`) {
		t.Fatal("the helper does not stop other versions at the switch")
	}
}

// lostLaunch loses the answer to every launch while lose is set.
type lostLaunchRunner struct {
	*fakeHost
	lose *atomic.Bool
}

func (l lostLaunchRunner) Run(ctx context.Context, h, s string, in []byte) (string, error) {
	out, err := l.fakeHost.Run(ctx, h, s, in)
	if strings.Contains(s, "systemd-run") && l.lose.Load() {
		return "", fmt.Errorf("%w: cut", ErrLost)
	}
	return out, err
}

// A5: a launch whose answer is lost is unknown, never an end, and is asked
// again until the host answers; then how it went is read.
func TestReviewLostLaunch(t *testing.T) {
	e, st, h, ctx := reviewEngine(t)
	withShop(st)
	ev := &events{}
	e.Events = ev
	e.GiveUp = 20 * time.Millisecond
	h.state = func(id int64, run string) (bool, *HostState) {
		return false, hostState(Deployment{ID: id, Run: run}, StateLive)
	}
	lose := &atomic.Bool{}
	lose.Store(true)
	e.Runner = lostLaunchRunner{h, lose}
	e.Start(ctx, nil)
	p, _ := e.PlanUpdate(ctx, "shop", "production")
	d, err := e.Deploy(ctx, p.Confirm)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "unknown", func() bool {
		x, _ := st.Deployment(ctx, d.ID)
		return x.State == StateUnknown && x.Code == CodeNoAnswer
	})
	time.Sleep(20 * time.Millisecond)
	if x, _ := st.Deployment(ctx, d.ID); IsEnd(x.State) {
		t.Fatalf("a lost launch ended as %s %s", x.State, x.Code)
	}
	lose.Store(false)
	waitFor(t, "live", func() bool { x, _ := st.Deployment(ctx, d.ID); return x.State == StateLive })
	st.mu.Lock()
	cur := st.current
	st.mu.Unlock()
	if cur != d.To {
		t.Fatalf("current %d", cur)
	}
}

// A5: an active unit with an earlier deployment's state.json waits for the
// host's lock.
func TestReviewJudgeWaiting(t *testing.T) {
	d := Deployment{ID: 6, Run: "run006", App: "shop", Environment: "production"}
	if o := Judge(d, Reading{Active: true, State: hostState(Deployment{ID: 5, Run: "run005"}, StateSwitching)}); o.State != StateWaiting {
		t.Fatalf("%s %s", o.State, o.Code)
	}
	// A later one, or one not running, is another writer.
	if o := Judge(d, Reading{Active: true, State: hostState(Deployment{ID: 7, Run: "run007"}, StateSwitching)}); o.Code != CodeOtherWriter {
		t.Fatalf("later: %s %s", o.State, o.Code)
	}
	if o := Judge(d, Reading{Steps: true, State: hostState(Deployment{ID: 5, Run: "run005"}, StateSwitching)}); o.Code != CodeOtherWriter {
		t.Fatalf("not active, began: %s %s", o.State, o.Code)
	}
	// Not active and never began: it never ran (second look, 2).
	if o := Judge(d, Reading{State: hostState(Deployment{ID: 5, Run: "run005"}, StateSwitching)}); o.State != StateStopped {
		t.Fatalf("not active, never began: %s %s", o.State, o.Code)
	}
}

// varStore answers variables as a test says.
type varStore struct {
	*memStore
	vars   []Variable
	values map[int][]EnvEntry
}

func (s varStore) Variables(context.Context, int64) ([]Variable, int, error) { return s.vars, 2, nil }
func (s varStore) Values(_ context.Context, _ int64, rev int) ([]EnvEntry, error) {
	return s.values[rev], nil
}

// A6: a removed secret, and one that became plain, show no value.
func TestReviewSecretDiff(t *testing.T) {
	for name, vs := range map[string]varStore{
		"removed": {values: map[int][]EnvEntry{1: {{Name: "OLD_KEY", Value: "s3cret"}}}},
		"became plain": {vars: []Variable{{Name: "OLD_KEY", Revision: 2}},
			values: map[int][]EnvEntry{1: {{Name: "OLD_KEY", Value: "s3cret"}}, 2: {{Name: "OLD_KEY", Value: "plain now"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			e, st, _, ctx := reviewEngine(t)
			withShop(st)
			st.versions[0].Variables = 1
			vs.memStore = st
			e.Store = vs
			p, err := e.PlanUpdate(ctx, "shop", "production")
			if err != nil || p.Refused != "" {
				t.Fatal(err, p.Refused)
			}
			b, _ := json.Marshal(p)
			if strings.Contains(string(b), "s3cret") || len(p.Variables) != 1 || !p.Variables[0].Secret {
				t.Fatalf("%s", b)
			}
		})
	}
	// Plain then and now: both values show.
	d := DiffVariables([]EnvEntry{{Name: "A", Value: "1"}}, []EnvEntry{{Name: "A", Value: "2"}}, map[string]bool{"A": true}, map[string]bool{"A": true})
	if len(d) != 1 || d[0].Old != "1" || d[0].New != "2" || d[0].Secret {
		t.Fatalf("%+v", d)
	}
}

// A7, B14, B15 and C: what reaches the host is refused, whatever its form.
func TestReviewCopy(t *testing.T) {
	refused := map[string]string{
		"hook string true":  `"post_start":[{"command":["x"],"privileged":"true"}]`,
		"hook var":          `"pre_stop":[{"command":["x"],"privileged":"${P}"}]`,
		"hook true":         `"post_start":[{"command":["x"],"privileged":true}]`,
		"priv string":       `"privileged":"true"`,
		"priv var":          `"privileged":"${P}"`,
		"api socket string": `"use_api_socket":"true"`,
		"cdi devices":       `"deploy":{"resources":{"reservations":{"devices":[{"driver":"cdi","device_ids":["vendor.com/x=all"],"capabilities":["gpu"]}]}}}`,
		"configs":           `"configs":[{"source":"c","target":"/c"}]`,
		"secrets":           `"secrets":[{"source":"s","target":"s"}]`,
		"replicas var":      `"deploy":{"replicas":"${N}"}`,
		"scale var":         `"scale":"${N}"`,
		"vol var":           `"volumes":[{"type":"volume","source":"${S}","target":"/x"}]`,
		"pid var":           `"pid":"${P}"`,
		"cap var":           `"cap_add":["${P}"]`,
		"cap all":           `"cap_add":["ALL"]`,
		"net container":     `"network_mode":"container:x"`,
		"net service":       `"network_mode":"service:x"`,
		"net host":          `"network_mode":"host"`,
		"userns":            `"userns_mode":"host"`,
		"cgroup":            `"cgroup":"host"`,
		"volumes_from":      `"volumes_from":["container:x"]`,
		"label_file":        `"label_file":["/etc/x"]`,
		"image mount":       `"volumes":[{"type":"image","source":"x","target":"/x"}]`,
		"bind":              `"volumes":[{"type":"bind","source":"/etc","target":"/x"}]`,
		"socket":            `"volumes":[{"type":"bind","source":"/var/run/docker.sock","target":"/var/run/docker.sock"}]`,
		"oom":               `"oom_score_adj":-1000`,
		"oom var":           `"oom_score_adj":"${O}"`,
		"logging syslog":    `"logging":{"driver":"syslog","options":{"syslog-address":"unix:///run/docker.sock"}}`,
		"logging var":       `"logging":{"driver":"${D}"}`,
	}
	in := func(svc string, top string) ComposeInput {
		m := `{"services":{"web":{"image":"nginx:1",` + svc + `}}` + top + `}`
		return ComposeInput{App: "a", Environment: "production", Version: 1, Model: []byte(m), Images: map[string]ImagePin{"web": {Ref: "nginx:1", Digest: digestA}}}
	}
	for name, x := range refused {
		c, err := Copy(in(x, ""))
		if err != nil || len(c.Refused) == 0 {
			t.Errorf("%s: not refused (%v); copy: %s", name, err, c.Version)
		} else if !strings.Contains(c.Refused[0], "web") && !strings.Contains(c.Refused[0], "file has") {
			t.Errorf("%s: the refusal does not name the service: %q", name, c.Refused[0])
		}
	}
	for name, top := range map[string]string{
		"top configs":      `,"configs":{"c":{"content":"hi"}}`,
		"top secrets":      `,"secrets":{"s":{"environment":"S"}}`,
		"driver_opts bind": `,"volumes":{"d":{"driver_opts":{"type":"none","o":"bind","device":"/etc"}}}`,
		"external var":     `,"volumes":{"d":{"external":"${E}"}}`,
	} {
		c, _ := Copy(in(`"volumes":[{"type":"volume","source":"d","target":"/x"}]`, top))
		if len(c.Refused) == 0 {
			t.Errorf("%s: not refused", name)
		}
	}
	// Left out, not refused: x- keys and develop. Plain false and the two
	// log drivers on the host pass.
	c, err := Copy(in(`"develop":{"watch":[]},"x-a":"b","privileged":false,"use_api_socket":false,"logging":{"driver":"local"},"oom_score_adj":100,
		"post_start":[{"command":["x"],"privileged":false}],"deploy":{"replicas":1}`, `,"x-top":{"a":1}`))
	if err != nil || len(c.Refused) > 0 {
		t.Fatalf("%v %v", err, c.Refused)
	}
	if strings.Contains(c.Version, "x-a") || strings.Contains(c.Version, "develop") || strings.Contains(c.Version, "x-top") {
		t.Fatalf("x- or develop kept:\n%s", c.Version)
	}
}

// B16: include and extends are refused before compose reads the file.
func TestReviewComposeText(t *testing.T) {
	for _, s := range []string{"include:\n  - oci://example.com/x:1\nservices: {}", "services:\n  web:\n    extends:\n      file: /etc/x\n",
		`{"include": ["git@example.com:x/y.git"]}`, "services: {web: {extends: {service: x}}}"} {
		if CheckComposeText(s) == nil {
			t.Errorf("not refused: %q", s)
		}
	}
	if err := CheckComposeText("services:\n  web:\n    image: nginx\n    command: [\"included\"]\n"); err != nil {
		t.Error(err)
	}
}

// B17: names that steer compose or the host's programs are no variables.
func TestReviewVariableNames(t *testing.T) {
	for _, n := range []string{"PATH", "LC_ALL", "COMPOSE_FILE", "COMPOSE_PROJECT_NAME", "DOCKER_HOST", "docker_host", "LD_PRELOAD", "BUILDKIT_HOST"} {
		if CheckVariableName(n) == nil {
			t.Errorf("%s was taken", n)
		}
		if _, err := WriteEnv([]EnvEntry{{Name: n, Value: "x"}}); err == nil {
			t.Errorf("WriteEnv wrote %s", n)
		}
	}
	for _, n := range []string{"TOKEN", "DATABASE_URL", "TZ", "LANG"} {
		if err := CheckVariableName(n); err != nil {
			t.Error(err)
		}
	}
}

// B18: a registry's redirect never goes from https to http.
func TestReviewRedirects(t *testing.T) {
	req := func(u string) *http.Request { p, _ := url.Parse(u); return &http.Request{URL: p} }
	if noDowngrade(req("http://cdn.example.com/x"), []*http.Request{req("https://registry.example.com/v2/")}) == nil {
		t.Error("https to http was followed")
	}
	if err := noDowngrade(req("https://cdn.example.com/x"), []*http.Request{req("https://registry.example.com/v2/")}); err != nil {
		t.Error(err)
	}
	if err := noDowngrade(req("http://registry.home.example/x"), []*http.Request{req("http://registry.home.example/v2/")}); err != nil {
		t.Error(err)
	}
	if (&Registry{}).client().CheckRedirect == nil {
		t.Error("the client follows any redirect")
	}
}

// C: capitals in a tag go through.
func TestReviewUpperTag(t *testing.T) {
	l := testLaunch()
	l.Images = []string{"minio/minio:RELEASE.2025-01-01T00-00-00Z@" + digestA}
	if _, _, err := l.Script(); err != nil {
		t.Fatal(err)
	}
}

// helperFuncs is the helper's shell functions named, to run apart.
func helperFuncs(t *testing.T, names ...string) string {
	t.Helper()
	var b strings.Builder
	for _, n := range names {
		i := strings.Index(HelperScript, "\n"+n+"() {")
		if i < 0 {
			t.Fatalf("no function %s in the helper", n)
		}
		fn := HelperScript[i+1:]
		if first := fn[:strings.Index(fn, "\n")]; strings.HasSuffix(first, "}") {
			fn = first + "\n"
		} else {
			fn = fn[:strings.Index(fn, "\n}\n")+3]
		}
		b.WriteString(fn)
	}
	return b.String()
}

func runSh(t *testing.T, script string) string {
	t.Helper()
	sh := "sh"
	if p, err := exec.LookPath("dash"); err == nil {
		sh = p
	}
	out, err := exec.Command(sh, "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return string(out)
}

// A8 and B11: going back, a stop asked for is not seen; restarts count from
// the start of the wait.
func TestReviewWaitHealthy(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "stop"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fns := helperFuncs(t, "asked_to_stop", "wait_healthy")
	// RC is the restart count docker answers; STEP adds to it at each look.
	stub := `sleep() { :; }
echo 0 > "$T/n"
docker() { case $1 in ps) echo c1 ;; inspect) n=$(($(cat "$T/n") + 1)); echo $n > "$T/n"; echo "running healthy 0 $((RC + STEP * n)) web" ;; esac; }
`
	for _, c := range []struct {
		name, vars, want string
	}{
		{"going back, stop asked", `d=` + d + ` going_back=1 RC=0 STEP=0`, "rc=0"},
		{"not going back, stop asked", `d=` + d + ` going_back= RC=0 STEP=0`, "rc=2"},
		{"restarted twice long ago", `d=/nonexistent going_back= RC=2 STEP=0`, "rc=0"},
		{"restarts while waiting", `d=/nonexistent going_back= RC=2 STEP=1`, "rc=1"},
	} {
		out := runSh(t, c.vars+" T="+t.TempDir()+"\n"+stub+fns+"wait_healthy p 120; echo \"rc=$? why=$why\"\n")
		if !strings.Contains(out, c.want) {
			t.Errorf("%s: %s", c.name, out)
		}
	}
}

// B9: a command that hangs ends at its time limit, or when stop is asked.
func TestReviewWatch(t *testing.T) {
	d := t.TempDir()
	fns := helperFuncs(t, "asked_to_stop", "watch", "end_cmd")
	start := time.Now()
	out := runSh(t, "d="+d+" going_back=\n"+fns+`watch 1 sleep 30; echo "time: $? $why"
watch 5 true; echo "good: $?"
watch 5 false; echo "bad: $?"
: > "$d/stop"; watch 30 sleep 30; echo "stop: $? $why"
`)
	for _, want := range []string{"time: 1 it took more than 1 s", "good: 0", "bad: 1", "stop: 2 stopped by the user"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if time.Since(start) > 15*time.Second {
		t.Errorf("took %v", time.Since(start))
	}
}

// B10: a state.json that can't be written whole never takes the place of
// the last one.
func TestReviewWriteState(t *testing.T) {
	e := t.TempDir()
	s := filepath.Join(e, "state.json")
	if err := os.WriteFile(s, []byte(`{"old":1}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The temporary file can't be made: as on a full disk, nothing moves.
	if err := os.Mkdir(s+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	fns := helperFuncs(t, "say", "js", "write_state")
	runSh(t, "e="+e+" d="+e+" app=shop env=production id=1 run=run001 FROM=0 TO=1 state=checking current=0 code= error= started=2026-01-02T03:04:05Z ended= unit=u helper=h\n"+fns+"write_state\n")
	if b, _ := os.ReadFile(s); string(b) != `{"old":1}`+"\n" {
		t.Fatalf("state.json is now %q", b)
	}
	// Written whole, it is valid JSON.
	_ = os.Remove(s + ".tmp")
	runSh(t, "e="+e+" d="+e+" app=shop env=production id=1 run=run001 FROM=0 TO=1 state=checking current=0 code= error='a \"b\"' started=2026-01-02T03:04:05Z ended= unit=u helper=h\n"+fns+"write_state\n")
	b, _ := os.ReadFile(s)
	var hs HostState
	if err := json.Unmarshal(b, &hs); err != nil || hs.State != StateChecking || hs.Error != `a "b"` {
		t.Fatalf("%v %s", err, b)
	}
}
