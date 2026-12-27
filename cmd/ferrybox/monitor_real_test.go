package main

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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/alerts"
	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/docker"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/monitor"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/probe/dist"
	"github.com/Phuzle/ferrybox/internal/probe/unit"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// This test monitors a container that has systemd and sshd as a server has
// them (plugins/testdata/Dockerfile), with the real probe over the real ssh.
// It is skipped without Docker, and never starts it.

func vpsDocker(stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func serverImage(t *testing.T, system string) string {
	t.Helper()
	if testing.Short() || os.Getenv("FERRYBOX_NO_DOCKER") == "1" {
		t.Skip("a container as a server: not in -short, nor with FERRYBOX_NO_DOCKER=1")
	}
	if _, _, ok := dist.Binary("arm64"); !ok {
		t.Skip("no probe is built: run scripts/build-probe.sh")
	}
	if out, err := vpsDocker("", "info", "--format", "{{.OSType}}"); err != nil || !strings.Contains(out, "linux") {
		t.Skipf("Docker does not answer, or runs no Linux: %v %s", err, out)
	}
	recipe, err := os.ReadFile(filepath.Join("..", "..", "plugins", "testdata", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	// The same name as in the tests of plugins and server setup.
	sum := sha256.Sum256(recipe)
	name := "ferrybox-setup-test-" + strings.ReplaceAll(system, ":", "-") + ":" + hex.EncodeToString(sum[:6])
	if _, err := vpsDocker("", "image", "inspect", name); err == nil {
		return name
	}
	var last string
	for _, base := range []string{system, "public.ecr.aws/docker/library/" + system} {
		if last, err = vpsDocker(string(recipe), "build", "-q", "-t", name, "--build-arg", "BASE="+base, "-"); err == nil {
			return name
		}
	}
	t.Fatalf("can't make the image for %s: %v\n%s", system, err, last)
	return ""
}

type vps struct {
	t          *testing.T
	name, port string
	hook       string // a port that is the same in there and here
	config     string // for ssh -F
}

func newVPS(t *testing.T, system string) *vps {
	t.Helper()
	image := serverImage(t, system)
	dir := t.TempDir()
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(dir, "key")).CombinedOutput(); err != nil {
		t.Skipf("no ssh-keygen: %v %s", err, out)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	l2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, hook, _ := net.SplitHostPort(l2.Addr().String())
	l.Close()
	l2.Close()
	tag := make([]byte, 4)
	rand.Read(tag)
	v := &vps{t: t, name: "ferrybox-monitor-test-" + hex.EncodeToString(tag), port: port, hook: hook, config: filepath.Join(dir, "config")}
	t.Cleanup(func() { vpsDocker("", "rm", "-f", "-v", v.name) })
	if out, err := vpsDocker("", "run", "-d", "--pull", "never", "--name", v.name, "--cgroupns=private", "--tmpfs", "/run", "--tmpfs", "/run/lock", "--tmpfs", "/tmp",
		"-p", "127.0.0.1:"+port+":22", "-p", "127.0.0.1:"+hook+":"+hook, "--security-opt", "seccomp=unconfined", "--security-opt", "apparmor=unconfined", "--security-opt", "writable-cgroups=true",
		"--cap-add", "SYS_ADMIN", "--cap-add", "NET_ADMIN", image); err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	for end := time.Now().Add(2 * time.Minute); ; time.Sleep(300 * time.Millisecond) {
		out, err := vpsDocker("", "exec", v.name, "systemctl", "is-system-running")
		if err != nil {
			// It ends at once when other tests' servers have all of the
			// kernel's inotify instances.
			if state, _ := vpsDocker("", "inspect", "-f", "{{.State.Status}}", v.name); state == "exited" {
				time.Sleep(3 * time.Second)
				vpsDocker("", "start", v.name)
			}
		}
		if (strings.HasPrefix(out, "running") || strings.HasPrefix(out, "degraded")) && v.answers() {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the container does not start: %s", out)
		}
	}
	pub, _ := os.ReadFile(filepath.Join(dir, "key.pub"))
	v.sh(`useradd -m -s /bin/bash -G sudo ana && echo ana:sesame | chpasswd
for h in /root /home/ana; do mkdir -p $h/.ssh; echo '` + strings.TrimSpace(string(pub)) + `' > $h/.ssh/authorized_keys; chmod 700 $h/.ssh; chmod 600 $h/.ssh/authorized_keys; done
chown -R ana:ana /home/ana/.ssh; command -v sudo >/dev/null`)
	known := ""
	for line := range strings.Lines(v.sh("cat /etc/ssh/ssh_host_*_key.pub")) {
		known += "[127.0.0.1]:" + port + " " + line
	}
	text := ""
	for _, user := range []string{"root", "ana"} {
		text += fmt.Sprintf("Host vps-%s\n  User %s\n", user, user)
	}
	text += fmt.Sprintf("Host *\n  HostName 127.0.0.1\n  Port %s\n  IdentityFile %s\n  IdentitiesOnly yes\n  IdentityAgent none\n  UserKnownHostsFile %s\n  GlobalKnownHostsFile /dev/null\n  StrictHostKeyChecking yes\n",
		port, filepath.Join(dir, "key"), filepath.Join(dir, "known"))
	os.WriteFile(v.config, []byte(text), 0o600)
	os.WriteFile(filepath.Join(dir, "known"), []byte(known+"\n"), 0o600)
	return v
}

// answers says whether sshd can be reached from here: Docker's virtual machine
// forwards the port a moment after the container starts.
func (v *vps) answers() bool {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+v.port, time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	word := make([]byte, 4)
	_, err = io.ReadFull(c, word)
	return err == nil && string(word) == "SSH-"
}

func (v *vps) sh(script string) string {
	v.t.Helper()
	out, err := vpsDocker("", "exec", v.name, "sh", "-c", script)
	if err != nil {
		v.t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return out
}

type realAsker struct {
	mu    sync.Mutex
	asked int
}

func (a *realAsker) Hold(_ context.Context, _, _, text string, _ time.Duration, shown func(sshm.PromptView)) ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked++
	shown(sshm.PromptView{ID: "p", Text: text})
	return []byte("sesame"), nil
}

type realHost struct {
	dir string
	d   *db.DB
	log io.Writer
}

func (h realHost) Workspace() daemon.Workspace { return daemon.Workspace{Dir: h.dir} }
func (h realHost) DB() *db.DB                  { return h.d }
func (h realHost) Logger() *slog.Logger        { return slog.New(slog.NewTextHandler(h.log, nil)) }

// One system and a user with sudo; all systems, root too, and a probe that
// stops with FERRYBOX_TEST_SYSTEMS="ubuntu:22.04 debian:13".
func TestMonitoringOnServer(t *testing.T) {
	systems, users := []string{"ubuntu:24.04"}, []string{"ana"}
	all := os.Getenv("FERRYBOX_TEST_SYSTEMS")
	if all != "" {
		systems, users = strings.Fields(all), []string{"root", "ana"}
	}
	room := make(chan struct{}, 3)
	t.Parallel()
	for _, system := range systems {
		for _, user := range users {
			t.Run(system+"/"+user, func(t *testing.T) {
				t.Parallel()
				room <- struct{}{}
				defer func() { <-room }()
				realServer(t, system, "vps-"+user, all != "")
			})
		}
	}
}

// noScreen takes the notifications of this computer: no test shows one.
type noScreen struct {
	mu    sync.Mutex
	shown []string
}

func (n *noScreen) Alert(_ context.Context, title, body string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.shown = append(n.shown, title+" "+body)
	return nil
}

// running is the part of the daemon that monitors and tells.
type running struct {
	t    *testing.T
	h    http.Handler
	stop func()
	m    *monitor.Service
}

// startMonitoring starts the services as runServe does, with the same files
// each time.
func startMonitoring(t *testing.T, dir string, v *vps, asker monitor.Asker, secrets store.Store, screen *noScreen) *running {
	t.Helper()
	ctx := context.Background()
	reg := db.NewRegistry()
	notify.RegisterMigrations(reg)
	docker.RegisterAlertMigrations(reg)
	alerts.RegisterMigrations(reg)
	monitor.RegisterMigrations(reg)
	d, err := db.OpenFile(ctx, filepath.Join(dir, "main.db"), reg)
	if err != nil {
		t.Fatal(err)
	}
	host := realHost{dir, d, t.Output()}
	n := &notify.Service{Alerter: screen}
	m := &monitor.Service{Askpass: asker, SSHArgs: []string{"-F", v.config}, Changes: n}
	addProbe(m)
	a := &alerts.Service{Notify: n, OpenSecrets: func(string) (store.Store, error) { return secrets, nil }, Relay: "http://127.0.0.1:1"}
	n.Hook = a.Hook
	joinMonitoring(m, a)
	var ends []func(context.Context) error
	for _, s := range []daemon.Service{n, a, m} {
		end, err := s.Start(ctx, host)
		if err != nil {
			t.Fatal(err)
		}
		ends = append(ends, end)
	}
	return &running{t: t, m: m, h: api.NewHandler(nil, append(a.Routes(), m.Routes()...)...), stop: sync.OnceFunc(func() {
		for i := len(ends) - 1; i >= 0; i-- {
			if err := ends[i](ctx); err != nil {
				t.Error(err)
			}
		}
		d.Close()
	})}
}

func (r *running) ask(method, path, body string, out any) int {
	r.t.Helper()
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, httptest.NewRequest(method, "/v1/"+path, strings.NewReader(body)))
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			r.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
	} else if w.Code > 299 {
		r.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	return w.Code
}

func (r *running) job(host, method, path, body string) monitor.Job {
	r.t.Helper()
	var j monitor.Job
	if code := r.ask(method, "monitor/"+host+path, body, &j); code != http.StatusAccepted {
		r.t.Fatalf("not begun: %d", code)
	}
	for end := time.Now().Add(4 * time.Minute); j.State == monitor.StepRunning; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			r.t.Fatalf("it does not end: %+v", j)
		}
		r.ask("GET", "monitor/"+host+"/job", "", &j)
	}
	if j.State != monitor.StepDone {
		r.t.Fatalf("%+v", j)
	}
	r.t.Logf("%s took %v", j.Kind, j.Ended.Sub(j.Began).Round(100*time.Millisecond))
	return j
}

// calls are what the webhook heard.
func (v *vps) calls() []string {
	v.t.Helper()
	return strings.FieldsFunc(v.sh("cat /var/log/hook"), func(r rune) bool { return r == '\n' })
}

func (v *vps) until(what string, most time.Duration, ok func() bool) {
	v.t.Helper()
	start := time.Now()
	for !ok() {
		if time.Since(start) > most {
			v.t.Fatalf("not after %v: %s; the webhook heard\n%s", most, what, strings.Join(v.calls(), "\n"))
		}
		time.Sleep(2 * time.Second)
	}
	v.t.Logf("%s: after %v", what, time.Since(start).Round(time.Second))
}

func realServer(t *testing.T, system, host string, long bool) {
	v := newVPS(t, system)
	helper := filepath.Join(t.TempDir(), "hook")
	arch, _ := vpsDocker("", "version", "--format", "{{.Server.Arch}}")
	build := exec.Command("go", "build", "-o", helper, "main.go")
	build.Dir = filepath.Join("..", "..", "internal", "probe", "unit", "testdata", "hook")
	build.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := vpsDocker("", "cp", "-q", helper, v.name+":/root/hook"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	v.sh("systemd-run -q --unit=webhook sh -c 'exec /root/hook webhook :" + v.hook + " > /var/log/hook'")

	dir, asker, secrets, screen := t.TempDir(), &realAsker{}, store.NewMemory(), &noScreen{}
	r := startMonitoring(t, dir, v, asker, secrets, screen)
	defer func() { r.stop() }()

	var c monitor.Check
	if code := r.ask("GET", "monitor/"+host+"/check", "", &c); code != 200 || !c.Can {
		t.Fatalf("%d %+v", code, c)
	}
	r.job(host, "POST", "", `{}`)
	var x monitor.Host
	r.ask("GET", "monitor/"+host, "", &x)
	if x.State != monitor.StateOK || x.Now == nil || x.Now.MemoryTotal == 0 || len(x.Now.Disks) == 0 || x.Outdated || x.Version != dist.Version() {
		t.Fatalf("%+v", x)
	}
	if left := v.sh("ls -d /tmp/ferrybox-probe* 2>/dev/null || true"); left != "" {
		t.Errorf("left in /tmp: %s", left)
	}
	if want := map[bool]int{true: 0, false: 1}[host == "vps-root"]; asker.asked != want {
		t.Errorf("asked %d times for a password", asker.asked)
	}

	// A channel, tried from here and from the server.
	var ch alerts.Channel
	const secret = "the-webhook-secret-0123456789"
	r.ask("POST", "alerts/channels", `{"kind":"webhook","name":"Hook","url":"http://127.0.0.1:`+v.hook+`/","secret":"`+secret+`"}`, &ch)
	if ch.ID == "" {
		t.Fatalf("%+v", ch)
	}
	var tried struct {
		Mac   struct{ OK bool }
		Hosts []struct {
			Host, Error string
			OK          bool
		}
	}
	r.ask("POST", "alerts/channels/"+ch.ID+"/test", "", &tried)
	if !tried.Mac.OK || len(tried.Hosts) != 1 || !tried.Hosts[0].OK || len(v.calls()) != 2 {
		t.Fatalf("%+v\n%s", tried, strings.Join(v.calls(), "\n"))
	}

	// The disk is fuller than a rule allows, and ferrybox is off: the server
	// tells it by itself.
	var rules struct{ Rules []alerts.Rule }
	r.ask("GET", "alerts/rules", "", &rules)
	set := false
	for _, one := range rules.Rules {
		if one.Kind == "disk" {
			one.Value, one.Minutes, set = 1, 1, true
			body, _ := json.Marshal(one)
			r.ask("PUT", "alerts/rules/"+one.ID, string(body), nil)
			break
		}
	}
	if !set {
		t.Fatalf("no rule for disks: %+v", rules)
	}
	v.until("the server has the rule", 2*time.Minute, func() bool {
		var s alerts.Settings
		r.ask("GET", "alerts/settings", "", &s)
		return s.Sending[host] == "ok"
	})
	r.stop()
	before := v.calls()[2:]
	about := func(list []string) (n int) {
		for _, l := range list {
			if strings.Contains(l, "% full") {
				n++
			}
		}
		return n
	}
	if about(before) == 0 {
		v.until("the server tells of its disk", 3*time.Minute, func() bool { return about(v.calls()) > 0 })
	} else {
		t.Logf("it told before ferrybox was off")
	}

	// ferrybox is back: it has the alert, and does not tell it again.
	r = startMonitoring(t, dir, v, asker, secrets, screen)
	var list alerts.List
	v.until("ferrybox knows of the alert", time.Minute, func() bool {
		r.ask("GET", "alerts", "", &list)
		return len(list.Open) > 0
	})
	a := list.Open[0]
	told := slices.ContainsFunc(a.Told, func(x alerts.Told) bool { return x.Channel == ch.ID && x.At != nil && x.Error == "" })
	if a.Host != host || a.Kind != "disk" || a.By != "server" || !told {
		t.Errorf("%+v", a)
	}
	time.Sleep(20 * time.Second)
	if n := about(v.calls()); n != 1 {
		t.Errorf("told %d times\n%s", n, strings.Join(v.calls(), "\n"))
	}

	// It is stopped by hand, and started again by ferrybox. An update keeps
	// the key and the settings.
	v.sh("systemctl stop ferrybox-probe.service")
	if long { // it is not taken for stopped before 2.5 minutes
		v.until("it is known to be stopped", 4*time.Minute, func() bool {
			r.ask("POST", "monitor/"+host+"/collect", "", &x)
			return x.State == monitor.StateStopped
		})
	}
	r.job(host, "POST", "", `{}`)
	var s alerts.Settings
	if r.ask("GET", "alerts/settings", "", &s); s.Sending[host] != "ok" {
		t.Errorf("after an update: %+v", s.Sending)
	}
	r.ask("GET", "monitor/"+host, "", &x)
	t.Logf("the probe uses %+v", *x.Own)
	var past monitor.History
	r.ask("GET", "monitor/"+host+"/history?range=1h", "", &past)
	n := 0
	for _, p := range past.CPU {
		if p != nil {
			n++
		}
	}
	if n == 0 {
		t.Error("no history")
	}

	// A second ferrybox, of somebody who logs in as another user.
	theirs := map[string]string{"vps-ana": "vps-root", "vps-root": "vps-ana"}[host]
	r2 := startMonitoring(t, t.TempDir(), v, asker, store.NewMemory(), &noScreen{})
	defer func() { r2.stop() }()
	c = monitor.Check{}
	if r2.ask("GET", "monitor/"+theirs+"/check", "", &c); !c.Can || !c.Joins || len(c.Others) != 1 || c.Others[0].User != strings.TrimPrefix(host, "vps-") {
		t.Errorf("the second one sees: %+v", c)
	}
	pid := v.sh("systemctl show -p MainPID ferrybox-probe")
	r2.job(theirs, "POST", "", `{}`)
	if v.sh("systemctl show -p MainPID ferrybox-probe") != pid {
		t.Error("the program was started anew for the second one")
	}
	both := func() (a, b string) {
		var s1, s2 alerts.Settings
		r.ask("POST", "monitor/"+host+"/collect", "", nil)
		r2.ask("POST", "monitor/"+theirs+"/collect", "", nil)
		r.ask("GET", "alerts/settings", "", &s1)
		r2.ask("GET", "alerts/settings", "", &s2)
		return s1.Sending[host], s2.Sending[theirs]
	}
	v.until("each has its rules there", 2*time.Minute, func() bool { a, b := both(); return a == "ok" && b == "ok" })
	for range 3 { // they used to take turns in overwriting each other's
		time.Sleep(6 * time.Second)
		if a, b := both(); a != "ok" || b != "ok" {
			t.Errorf("one overwrites the other: %q, %q", a, b)
		}
	}
	r.ask("GET", "monitor/"+host, "", &x)
	if x.State != monitor.StateOK || len(x.Others) != 1 || x.Others[0].Seen == nil {
		t.Errorf("%+v", x)
	}
	if n := about(v.calls()); n != 1 {
		t.Errorf("told %d times\n%s", n, strings.Join(v.calls(), "\n"))
	}
	r2.job(theirs, "DELETE", "?history=keep", "")
	x = monitor.Host{} // no others are left out of the answer
	r.ask("POST", "monitor/"+host+"/collect", "", &x)
	if x.State != monitor.StateOK || len(x.Others) != 0 {
		t.Errorf("after the second one left: %+v", x)
	}

	// Everything goes again, but for what people were told stays.
	r.job(host, "DELETE", "?history=keep", "")
	for _, p := range append(unit.Files(true), unit.File{Path: "/run/ferrybox-probe"}) {
		if strings.HasPrefix(p.Path, "/") && !strings.Contains(p.What, "It stays") {
			if out := v.sh("ls -d " + p.Path + " 2>/dev/null || true"); out != "" {
				t.Errorf("%s is still there", p.Path)
			}
		}
	}
	if out := v.sh("getent passwd ferrybox-probe || true"); out != "" {
		t.Errorf("its user is still there: %s", out)
	}
	if r.ask("GET", "monitor/"+host, "", &x); x.State != monitor.StateOff || x.Now == nil {
		t.Errorf("%+v", x)
	}
	r.stop()
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, f := range files {
		if b, _ := os.ReadFile(f); bytes.Contains(b, []byte("sesame")) || bytes.Contains(b, []byte(secret)) {
			t.Errorf("a secret is in %s", filepath.Base(f))
		}
	}
}
