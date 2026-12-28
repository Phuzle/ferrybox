package docker

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeMac is a computer with Colima, whose parts can be broken.
type fakeMac struct {
	t       *testing.T
	sys     *system
	home    string
	now     time.Time
	running bool                   // the virtual machine's process
	comm    string                 // what ps says it is
	inside  func() ([]byte, error) // docker ps in the machine
	calls   []string
}

func newFakeMac(t *testing.T, profiles ...string) *fakeMac {
	t.Helper()
	home, err := os.MkdirTemp("", "fbh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	f := &fakeMac{t: t, home: home, now: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC), running: true, comm: "/opt/bin/limactl"}
	f.inside = func() ([]byte, error) {
		return []byte(`{"ID":"a1","Names":"web","Image":"nginx","State":"running","Status":"Up 2 hours","Labels":"com.docker.compose.project=shop,com.docker.compose.service=web"}` + "\n" +
			`{"ID":"b2","Names":"job","Image":"job","State":"exited","Status":"Exited (3) 5 minutes ago"}` + "\n"), nil
	}
	f.sys = &system{getenv: func(string) string { return "" }, home: home, socket: filepath.Join(home, "none.sock"), proc: filepath.Join(home, "proc"),
		contained: func() bool { return false }, alive: func(int) bool { return f.running }, run: f.run}
	for _, p := range profiles {
		f.addProfile(p)
	}
	return f
}

func (f *fakeMac) write(path, text string) {
	f.t.Helper()
	path = filepath.Join(f.home, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeMac) addProfile(name string) {
	lima := "colima"
	if name != "default" {
		lima += "-" + name
	}
	f.write(".colima/_lima/"+lima+"/ssh.config", "")
	f.write(".colima/_lima/"+lima+"/vz.pid", "4242\n")
	f.write(".colima/"+name+"/colima.yaml", "cpu: 2\nruntime: docker # not containerd\n")
	started := f.now.Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(f.home, ".colima/_lima", lima, "vz.pid"), started, started); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeMac) run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	switch {
	case name == "ps":
		return []byte(f.comm + "\n"), nil
	case name == "ssh" && strings.Contains(line, "docker ps"):
		return f.inside()
	}
	return nil, errors.New("not expected: " + line)
}

func (f *fakeMac) monitor() *monitor {
	return &monitor{sys: f.sys, now: func() time.Time { return f.now }, health: Checking}
}

// docker puts a Docker on the profile's socket.
func (f *fakeMac) docker(profile string, h http.Handler) *http.Server {
	f.t.Helper()
	return serveSocket(f.t, filepath.Join(f.home, ".colima", profile, "docker.sock"), h)
}

func pong() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "OK") })
}

func mustLook(t *testing.T, m *monitor, want Health) verdict {
	t.Helper()
	v, ok := m.look(short(t))
	if !ok || v.health != want {
		t.Fatalf("look = %q (%s), %v; want %q", v.health, v.why, ok, want)
	}
	if (v.client != nil) != (want == Healthy) {
		t.Errorf("%s: client = %v", want, v.client)
	}
	return v
}

func TestHealthDeadSocket(t *testing.T) {
	f := newFakeMac(t, "default")
	srv := f.docker("default", pong())
	// Its machine is new, but Docker was ready: this is no slow start.
	at := f.now.Add(-20 * time.Second)
	os.Chtimes(filepath.Join(f.home, ".colima/_lima/colima/vz.pid"), at, at)
	m := f.monitor()
	v := mustLook(t, m, Healthy)
	if v.place.provider != ProviderColima || v.place.profile != "default" || len(f.calls) != 0 {
		t.Errorf("place = %+v, ran %q: nothing is run while Docker answers", v.place, f.calls)
	}

	// The tunnel dies; the first failure is no alarm.
	srv.Close()
	if v, ok := m.look(short(t)); ok {
		t.Fatalf("one failed ping: %+v", v)
	}
	v = mustLook(t, m, Unreachable)
	if len(v.inside) != 2 || v.inside[0].Names != "web" {
		t.Errorf("inside = %+v", v.inside)
	}
	if len(v.evidence) != 3 || v.evidence[0].OK || !v.evidence[1].OK || !v.evidence[2].OK {
		t.Errorf("evidence = %+v", v.evidence)
	}
	ssh := f.calls[len(f.calls)-1]
	for _, want := range []string{"-F " + filepath.Join(f.home, ".colima/_lima/colima/ssh.config"), "ControlMaster=no", "ControlPath=none", "BatchMode=yes", "lima-colima docker ps"} {
		if !strings.Contains(ssh, want) {
			t.Errorf("ssh without %q: %s", want, ssh)
		}
	}

	// It is asked inside again only after half a minute.
	f.now = f.now.Add(pingEvery)
	if v = mustLook(t, m, Unreachable); v.inside != nil {
		t.Error("asked inside again after 5 seconds")
	}
	f.now = f.now.Add(insideEvery)
	if v = mustLook(t, m, Unreachable); v.inside == nil {
		t.Error("not asked inside again")
	}

	// One good ping goes back.
	os.Remove(filepath.Join(f.home, ".colima/default/docker.sock"))
	f.docker("default", pong())
	mustLook(t, m, Healthy)
}

func TestHealthStates(t *testing.T) {
	ssh := func(code int, said string) func() ([]byte, error) {
		return func() ([]byte, error) { return nil, &runError{code: code, said: said, err: errors.New("exit")} }
	}
	for name, c := range map[string]struct {
		set  func(*fakeMac)
		want Health
		why  string
	}{
		"docker inside is down":       {func(f *fakeMac) { f.inside = ssh(1, "Cannot connect to the Docker daemon") }, Fault, "Docker inside it does not answer"},
		"ssh is down":                 {func(f *fakeMac) { f.inside = ssh(255, "Connection refused") }, Fault, "cannot be reached"},
		"stopped":                     {func(f *fakeMac) { f.running = false }, Stopped, "is not running"},
		"no pid file":                 {func(f *fakeMac) { os.Remove(filepath.Join(f.home, ".colima/_lima/colima/vz.pid")) }, Stopped, "is not running"},
		"another program has the pid": {func(f *fakeMac) { f.comm = "/usr/sbin/cupsd" }, Stopped, "is not running"},
		"just started": {func(f *fakeMac) {
			at := f.now.Add(-20 * time.Second)
			os.Chtimes(filepath.Join(f.home, ".colima/_lima/colima/vz.pid"), at, at)
		}, Stopped, "just started"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeMac(t, "default")
			c.set(f)
			m := f.monitor()
			if _, ok := m.look(short(t)); ok {
				t.Error("said something after one failure")
			}
			if v := mustLook(t, m, c.want); !strings.Contains(v.why, c.why) || v.place.profile != "default" {
				t.Errorf("why = %q of %+v", v.why, v.place)
			}
		})
	}
}

func TestHealthSilentSocketIsBounded(t *testing.T) {
	f := newFakeMac(t, "default")
	f.docker("default", http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	m := f.monitor()
	start := time.Now()
	if _, ok := m.look(context.Background()); ok || time.Since(start) > pingLimit+2*time.Second {
		t.Errorf("ok = %v after %s", ok, time.Since(start))
	}
}

func TestHealthPlaces(t *testing.T) {
	f := newFakeMac(t)
	m := f.monitor()
	if v := mustLook(t, m, Absent); v.why == "" {
		t.Error("absent, and does not say why")
	}

	// A Docker that is just there, and none any more.
	other := filepath.Join(f.home, "d.sock")
	f.sys.socket = other
	srv := serveSocket(t, other, pong())
	if v := mustLook(t, m, Healthy); v.place.provider != ProviderOther || v.place.socket != other {
		t.Errorf("place = %+v", v.place)
	}
	srv.Close()
	m.look(short(t))
	if v := mustLook(t, m, Stopped); len(v.evidence) != 1 {
		t.Errorf("evidence = %+v", v.evidence)
	}

	// $DOCKER_HOST is meant instead of it, Colima comes first, the default
	// profile before others; a profile with containerd is none.
	f.sys.getenv = func(k string) string {
		return map[string]string{"DOCKER_HOST": "unix://" + filepath.Join(f.home, "x.sock")}[k]
	}
	f.addProfile("work")
	f.addProfile("default")
	f.addProfile("k8s")
	f.write(".colima/k8s/colima.yaml", "runtime: containerd\n")
	var got []string
	for _, p := range f.sys.places() {
		got = append(got, p.profile+":"+filepath.Base(p.socket))
	}
	if want := []string{"default:docker.sock", "work:docker.sock", ":x.sock"}; !slices.Equal(got, want) {
		t.Errorf("places = %v, want %v", got, want)
	}

	// A second profile answers while the default one does not.
	f.docker("work", pong())
	if v := mustLook(t, m, Healthy); v.place.profile != "work" {
		t.Errorf("place = %+v", v.place)
	}

	// Another home, and none of it from inside a container.
	f.sys.getenv = func(k string) string { return map[string]string{"COLIMA_HOME": filepath.Join(f.home, "elsewhere")}[k] }
	if got := f.sys.places(); len(got) != 1 || got[0].provider != ProviderOther {
		t.Errorf("places = %+v", got)
	}
	f.sys.contained = func() bool { return true }
	if v := mustLook(t, f.monitor(), Absent); !strings.Contains(v.why, "container") {
		t.Errorf("why = %q", v.why)
	}
}

func TestAdvice(t *testing.T) {
	was := onMac
	defer func() { onMac = was }()
	for _, onMac = range []bool{true, false} {
		testAdvice(t)
		if a := Advise(Status{Health: Stopped, Provider: ProviderColima}); strings.Contains(a.Next, "`ferrybox docker colima start`") != onMac {
			t.Errorf("on a Mac %v: %q", onMac, a.Next)
		}
	}
}

func testAdvice(t *testing.T) {
	for _, h := range []Health{Healthy, Unreachable, Fault, Stopped, Absent, Checking} {
		for _, provider := range []string{ProviderColima, ProviderOther} {
			if h == Unreachable && provider == ProviderOther {
				continue // needs a virtual machine
			}
			a := Advise(Status{Health: h, Provider: provider, Profile: "work"})
			if a.Affected == "" || a.Next == "" || strings.HasSuffix(a.Next, ".") {
				t.Errorf("%s, %s: %+v", h, provider, a)
			}
			if strings.Contains(a.Next, "colima ") && (provider == ProviderOther || !strings.Contains(a.Next, "-profile work")) {
				t.Errorf("%s, %s: %q", h, provider, a.Next)
			}
		}
	}
}

func TestRunProgram(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no sh")
	}
	out, err := runProgram(short(t), "/bin/sh", "-c", "echo hi")
	if err != nil || string(out) != "hi\n" {
		t.Errorf("%q, %v", out, err)
	}
	_, err = runProgram(short(t), "/bin/sh", "-c", "echo note >&2; echo reason >&2; exit 255")
	if err == nil || err.Error() != "reason" || !sshFailed(err) {
		t.Errorf("err = %v", err)
	}
	if !alive(os.Getpid()) {
		t.Error("this process is not alive")
	}
	if _, ok := cpuTime(); !ok {
		t.Error("no CPU time")
	}
	if ownMemory() <= 0 {
		t.Error("no memory")
	}
}
