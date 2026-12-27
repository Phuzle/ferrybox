package monitor

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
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

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/history/historytest"
	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/remotesh"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// The test program is also ssh and the probe, by these.
const (
	fakeSSHDir   = "FERRYBOX_TEST_FAKE_SSH"
	fakeProbeDir = "FERRYBOX_TEST_FAKE_PROBE"

	// A program with the race detector waits a second at its end.
	noWait = "atexit_sleep_ms=0"
)

func TestMain(m *testing.M) {
	if dir := os.Getenv(fakeProbeDir); dir != "" {
		os.Exit(fakeProbe(dir, os.Args[1:]))
	}
	if dir := os.Getenv(fakeSSHDir); dir != "" && slices.Contains(os.Args, "-T") {
		os.Exit(fakeSSH(dir, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeSSH is an ssh whose servers are folders in dir. It runs the scripts with
// this computer's sh, with the server's paths led into the folder. "says" is
// what ssh ends with (it gets in when there is none), "hangs" has it wait,
// and "cut" is how many bytes of the answer arrive.
func fakeSSH(dir string, args []string) int {
	at := slices.Index(args, "--")
	host := filepath.Join(dir, args[at+1])
	there := func(name string) bool { _, err := os.Stat(filepath.Join(host, name)); return err == nil }
	read := func(name string) string { b, _ := os.ReadFile(filepath.Join(host, name)); return string(b) }
	line := args[at+2]
	script, err := remotesh.Decode(line[strings.LastIndexByte(line, ' ')+1:])
	if err != nil {
		return 2
	}
	if f, err := os.OpenFile(filepath.Join(host, "ran"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintf(f, "%s\x00", script)
		f.Close()
	}
	for there("hangs") {
		time.Sleep(10 * time.Millisecond)
	}
	if says := read("says"); says != "" {
		fmt.Fprintln(os.Stderr, says)
		return 255
	}
	script = strings.NewReplacer("/run/systemd/system", host+"/systemd", probe.Program, host+"/probe", "/var/run/docker.sock", host+"/docker.sock", probe.SeatsDir, host+"/seats").Replace(script)
	var out bytes.Buffer
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Dir = host
	cmd.Env = []string{"PATH=" + host + "/bin:/usr/bin:/bin", "TMPDIR=" + host + "/tmp", "FAKE=" + host, "GORACE=" + noWait}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, &out, os.Stderr
	err = cmd.Run()
	b := out.Bytes()
	if n := read("cut"); n != "" && bytes.Contains(b, readMark) {
		var k int
		fmt.Sscan(n, &k)
		os.Stdout.Write(b[:min(k, len(b))])
		fmt.Fprintln(os.Stderr, "Connection to server closed by remote host.")
		return 255
	}
	fmt.Println("Welcome to the server")
	os.Stdout.Write(b)
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return 0
}

// probeState is what the fake probe of a server has.
type probeState struct {
	Head    probe.Head
	Samples []probe.Sample
	Events  []probe.Event
	Alerts  []probe.Alert
	Most    int    // samples in an answer
	Raw     string // instead of all that
	Old     bool   // it does not know read
}

func fakeProbe(dir string, args []string) int {
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return 1
	}
	var st probeState
	if err := json.Unmarshal(b, &st); err != nil {
		return 1
	}
	if st.Old {
		fmt.Fprintln(os.Stderr, "unknown command: "+args[0])
		return 2
	}
	set := flag.NewFlagSet("read", flag.ContinueOnError)
	since, fine, zip := set.Int64("since", 0, ""), set.Int64("fine", 0, ""), set.Bool("gzip", false, "")
	if args[0] != "read" || set.Parse(args[1:]) != nil {
		return 2
	}
	var w io.Writer = os.Stdout
	if *zip {
		z := gzip.NewWriter(w)
		defer z.Close()
		w = z
	}
	if st.Raw != "" {
		io.WriteString(w, st.Raw)
		return 0
	}
	if st.Head.Seats {
		fakeSeats(dir, os.Getenv(probe.SeatEnv), &st.Head)
	}
	e := json.NewEncoder(w)
	e.Encode(probe.Line{Head: &st.Head})
	end, n := probe.End{Next: *since}, 0
	for i := range st.Samples {
		x := &st.Samples[i]
		if x.Step == 60 && x.At <= *since || x.Step == 15 && (x.At <= *fine || x.At <= st.Head.Now.Unix()-86400) {
			continue
		}
		if st.Most > 0 && n >= st.Most {
			end.More = true
			break
		}
		n++
		e.Encode(probe.Line{Sample: x})
		end.Next = max(end.Next, x.At)
	}
	if !end.More {
		end.Next = max(end.Next, st.Head.Now.Unix())
	}
	for i := range st.Events {
		if at := st.Events[i].At.Unix(); at > *since && at <= end.Next {
			e.Encode(probe.Line{Event: &st.Events[i]})
		}
	}
	for i := range st.Alerts {
		if at := st.Alerts[i].Changed.Unix(); at > *since && at <= end.Next {
			e.Encode(probe.Line{Alert: &st.Alerts[i]})
		}
	}
	e.Encode(probe.Line{End: &end})
	return 0
}

// fakeSeats fills in what a probe with seats says to the one that asks. It
// takes a Config at once.
func fakeSeats(dir, seat string, h *probe.Head) {
	taken := func(folder string) string {
		b, _ := os.ReadFile(filepath.Join(dir, folder, "config"))
		var c probe.Config
		_, text, _ := strings.Cut(string(b), "\n")
		json.Unmarshal([]byte(text), &c)
		return c.ID
	}
	h.Config = taken("inbox")
	list, _ := os.ReadDir(filepath.Join(dir, "seats"))
	for _, f := range list {
		if f.Name() == seat {
			old := h.Config
			if h.Seat, h.Config = true, taken("seats/"+seat); old != "" {
				h.Others = append(h.Others, probe.Other{Old: true})
			}
		} else {
			h.Others = append(h.Others, probe.Other{User: "ops", Seen: &h.Now})
		}
	}
}

// clock is a clock that goes when it is told.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

var noon = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

// fakeScripts put the fake probe in the server's folder.
type fakeScripts struct{}

func (fakeScripts) Install(in Install) string {
	retire := ""
	if in.Shared || !in.Keep {
		retire = "rm -f inbox/config"
	}
	if in.Keep {
		return fmt.Sprintf(`set -e
echo 'step user'; mkdir -p "$FAKE/seats/%s"; %s
echo 'step start'
`, in.Seat, retire)
	}
	return fmt.Sprintf(`set -e
echo 'step copy'; [ "$(shasum -a 256 < '%s/%s' | cut -d' ' -f1)" = %s ] || { echo 'the program arrived damaged' >&2; exit 1; }
echo 'step user'; echo '%s %t' > "$FAKE/installed"; mkdir -p "$FAKE/seats/%s"; %s
echo 'step start'; [ ! -e "$FAKE/nostart" ] || { echo 'it does not start' >&2; exit 1; }
cp "$FAKE/program" probe
`, in.Dir, Upload, in.SHA256, in.User, in.Health, in.Seat, retire)
}

func (fakeScripts) Check() string {
	return `s=; [ -d /run/systemd/system ] && s=$(systemctl --version | awk 'NR==1{print $2+0}')
if sudo -n true 2>/dev/null; then r=free; else case " $(id -Gn) " in *' sudo '*) r=password ;; *) r=none ;; esac; fi
printf 'fake %s %s %s %s\n' "$(uname -m)" "$(uname -r)" "${s:-0}" "$r"
`
}

func (fakeScripts) ParseCheck(out string) (Found, error) {
	f := Found{OS: "Ubuntu 26.04 LTS", Docker: true}
	if n, _ := fmt.Sscanf(out, "fake %s %s %d %s", &f.Arch, &f.Kernel, &f.Systemd, &f.Root); n != 4 {
		return f, errors.New("no answer")
	}
	switch f.Arch {
	case "x86_64":
		f.Arch = "amd64"
	case "aarch64":
		f.Arch = "arm64"
	default:
		f.Reason = CodeArch
	}
	switch {
	case f.Systemd == 0:
		f.Reason = CodeNoSystemd
	case f.Systemd < 249:
		f.Reason = CodeOldKernel
	case strings.Contains(f.Kernel, "fedora"):
		f.Reason = CodeOS
	}
	return f, nil
}

func (fakeScripts) Remove() string {
	return "echo 'step stop'; echo 'step remove'; rm -rf probe installed inbox seats\n"
}

func (f fakeScripts) Leave(seat string, shared bool) string {
	out := "echo 'step stop'; rm -rf 'seats/" + seat + "'\n"
	if shared {
		out += "rm -f inbox/config\n"
	}
	return out + "if [ -e inbox/config ] || [ -n \"$(ls seats)\" ]; then echo 'step stays'; exit 0; fi\n" + f.Remove()
}

func (fakeScripts) PutConfig(seat string) string {
	folder := "inbox"
	if seat != "" {
		folder = "seats/" + seat
	}
	return fmt.Sprintf("[ -w %[1]s ] || exit %[2]d; cat > %[1]s/new && mv -f %[1]s/new %[1]s/config\n", folder, NoPlace)
}

func (fakeScripts) Step(line string) (string, bool) { return strings.CutPrefix(line, "step ") }

func (fakeScripts) Files(health bool) []File {
	out := []File{{probe.Program, "the program"}, {probe.UnitFile, "its unit"}}
	if health {
		out = append(out, File{"/etc/systemd/system/" + probe.HealthTimer, "health checks"})
	}
	return out
}

func packedProgram() []byte {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	z.Write(bytes.Repeat([]byte("ferrybox-probe\n"), 5000))
	z.Close()
	return b.Bytes()
}

// rig is a Service whose servers are folders, with a clock of its own, and
// that does nothing by itself.
type rig struct {
	*Service
	clock     *clock
	t         *testing.T
	ws, dir   string
	db        *db.DB
	stopIt    func(context.Context) error
	page, cli http.Handler
	history   *historytest.Log
	askpass   *fakeAsker

	hmu     sync.Mutex
	hosts   map[string]string
	net     string
	reports map[string][]Report
	config  *probe.Config
}

type rigHost struct{ r *rig }

func (h rigHost) Workspace() daemon.Workspace { return daemon.Workspace{Dir: h.r.ws} }
func (h rigHost) DB() *db.DB                  { return h.r.db }
func (h rigHost) Logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(testLog{h.r.t}, &slog.HandlerOptions{Level: slog.LevelWarn}))
}

type testLog struct{ t *testing.T }

func (l testLog) Write(p []byte) (int, error) { l.t.Logf("%s", p); return len(p), nil }

func newRig(t *testing.T) *rig {
	t.Helper()
	ws := t.TempDir()
	reg := db.NewRegistry()
	RegisterMigrations(reg)
	d, err := db.OpenFile(context.Background(), filepath.Join(ws, "main.db"), reg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	g := &rig{t: t, ws: ws, dir: filepath.Join(ws, "servers"), db: d, clock: &clock{t: noon}, hosts: map[string]string{}, net: "wifi"}
	g.restart()
	return g
}

// restart is ferrybox started again: a new Service on the same workspace.
func (g *rig) restart() {
	g.t.Helper()
	g.halt()
	me, err := os.Executable()
	if err != nil {
		g.t.Fatal(err)
	}
	g.t.Setenv(fakeSSHDir, g.dir)
	g.t.Setenv("GORACE", noWait)
	g.history, g.askpass, g.reports = &historytest.Log{}, &fakeAsker{answers: make(chan string)}, map[string][]Report{}
	program := packedProgram()
	sum := sha256.Sum256(program)
	s := &Service{Version: "v0.9.0", Scripts: fakeScripts{}, SSH: me, Askpass: g.askpass, History: g.history, Now: g.clock.now, still: true,
		Binary: func(arch string) ([]byte, string, bool) { return program, hex.EncodeToString(sum[:]), arch == "arm64" },
		Seal: func(key string, c probe.Config) ([]byte, error) {
			b, err := json.Marshal(c)
			return append([]byte("sealed for "+key+"\n"), b...), err
		},
		SSHHosts: func() (map[string]string, bool) {
			g.hmu.Lock()
			defer g.hmu.Unlock()
			out := map[string]string{}
			for k, v := range g.hosts {
				out[k] = v
			}
			return out, true
		},
		Network: func() string { g.hmu.Lock(); defer g.hmu.Unlock(); return g.net },
	}
	s.OnReport(func(host string, r Report) {
		g.hmu.Lock()
		g.reports[host] = append(g.reports[host], r)
		g.hmu.Unlock()
	})
	s.SetConfig(func(string) (*probe.Config, error) { g.hmu.Lock(); defer g.hmu.Unlock(); return g.config, nil })
	stop, err := s.Start(context.Background(), rigHost{g})
	if err != nil {
		g.t.Fatal(err)
	}
	g.Service, g.stopIt = s, stop
	g.t.Cleanup(g.halt)
	g.page, g.cli = api.NewHTTPHandler(nil, s.Routes()...), api.NewHandler(nil, s.Routes()...)
}

func (g *rig) halt() {
	if g.stopIt == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := g.stopIt(ctx); err != nil {
		g.t.Error("stop:", err)
	}
	g.stopIt = nil
}

// server makes a server that can be monitored, in the ssh settings.
func (g *rig) server(host string) *server {
	g.t.Helper()
	v := &server{g: g, name: host, dir: filepath.Join(g.dir, host)}
	me, _ := os.Executable()
	for _, d := range []string{"bin", "tmp", "systemd"} {
		if err := os.MkdirAll(filepath.Join(v.dir, d), 0o700); err != nil {
			g.t.Fatal(err)
		}
	}
	v.tool("uname", `case $1 in -s) echo Linux ;; -m) echo aarch64 ;; -r) echo 7.0.0-12-generic ;; esac`)
	v.tool("systemctl", `case $1 in --version) echo 'systemd 259 (259-1)' ;; show) cat "$FAKE/show" ;; esac`)
	v.tool("id", `case $1 in -u) echo 1000 ;; -un) echo ana ;; -Gn) echo 'ana sudo' ;; esac`)
	v.sudo("")
	v.tool("docker", `case $1 in ps) [ "$2" = -q ] || cat "$FAKE/containers" ;; esac`)
	v.put("containers", "")
	v.put("program", "#!/bin/sh\n"+fakeProbeDir+"=\"$FAKE\" exec '"+me+"' \"$@\"\n")
	os.Chmod(filepath.Join(v.dir, "program"), 0o700)
	v.state.Head = probe.Head{Protocol: 1, Version: "v0.9.0", OS: "Ubuntu 26.04 LTS", Kernel: "7.0", Arch: "arm64", Cores: 4, Memory: 8 << 30, Swap: 2 << 30,
		Disks: []probe.Disk{{Mount: "/", Size: 100 << 30, Used: 40 << 30}, {Mount: "/data", Size: 500 << 30, Used: 10 << 30}},
		Key:   "key-of-" + host, Encrypted: true, Boot: g.now().Add(-90 * 24 * time.Hour), Started: g.now().Add(-time.Minute), BootID: "b1", Own: probe.Own{CPU: 0.08, Memory: 9 << 20, Disk: 3 << 20}}
	v.time()
	g.hmu.Lock()
	g.hosts[host] = "ana@" + host + ".example:22"
	g.hmu.Unlock()
	return v
}

type server struct {
	g         *rig
	name, dir string
	state     probeState
}

func (v *server) put(name, text string) {
	v.g.t.Helper()
	// Whole or not at all: a visit can be reading it.
	path := filepath.Join(v.dir, name)
	if err := os.WriteFile(path+".new", []byte(text), 0o600); err != nil {
		v.g.t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		v.g.t.Fatal(err)
	}
}

func (v *server) drop(name string) { os.Remove(filepath.Join(v.dir, name)) }

func (v *server) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(v.dir, name))
	return string(b)
}

func (v *server) tool(name, script string) {
	v.put("bin/"+name, "#!/bin/sh\n"+script+"\n")
	os.Chmod(filepath.Join(v.dir, "bin", name), 0o700)
}

// sudo is one that needs a password, or none (""). It never is the Mac's.
func (v *server) sudo(password string) {
	v.put("sudo-password", password)
	v.tool("sudo", `p=$(cat "$FAKE/sudo-password")
if [ "$1" = -n ]; then shift; [ -z "$p" ] || { echo 'sudo: a password is required' >&2; exit 1; }
else [ "$1 $2" = '-k -S' ] || exit 9; shift 2; printf '[sudo] password: ' >&2; IFS= read -r got; [ "$got" = "$p" ] || { echo 'sudo: 1 incorrect password attempt' >&2; exit 1; }; fi
exec "$@"`)
}

// fakeAsker asks for passwords, and gets them from answers.
type fakeAsker struct{ answers chan string }

func (a *fakeAsker) Hold(ctx context.Context, host, job, text string, wait time.Duration, shown func(sshm.PromptView)) ([]byte, error) {
	shown(sshm.PromptView{ID: "p1", Text: text})
	select {
	case s := <-a.answers:
		if s == "" {
			return nil, sshm.ErrDismissed
		}
		return []byte(s), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// time has the server's clock show the rig's, plus off, and saves its state.
func (v *server) time(off ...time.Duration) {
	now := v.g.now()
	for _, d := range off {
		now = now.Add(d)
	}
	v.state.Head.Now, v.state.Head.Alive = now, now
	v.save()
}

func (v *server) save() {
	b, err := json.Marshal(v.state)
	if err != nil {
		v.g.t.Fatal(err)
	}
	v.put("state.json", string(b))
}

// measure adds samples every step seconds, from after from until to, by the
// server's clock.
func (v *server) measure(step int, from, to time.Time, set func(at int64, s *probe.Sample)) {
	for at := (from.Unix()/int64(step) + 1) * int64(step); at <= to.Unix(); at += int64(step) {
		s := probe.Sample{At: at, Step: step, CPU: 10, CPUMax: 20, Load: 0.5, Memory: 2 << 30, Swap: 1 << 20, Disks: []int64{40 << 30, 10 << 30}, Read: 1000, Write: 2000, NetIn: 3000, NetOut: 4000}
		if set != nil {
			set(at, &s)
		}
		v.state.Samples = append(v.state.Samples, s)
	}
}

func (v *server) ran(part string) int { return strings.Count(v.read("ran"), part) }

// monitored is a server that is monitored since now.
func (g *rig) monitored(host string) *server {
	g.t.Helper()
	v := g.server(host)
	v.measure(15, g.now().Add(-time.Minute), g.now(), nil)
	v.time()
	if j := g.switchOn(host); j.State != StepDone {
		g.t.Fatalf("switching on: %+v", j)
	}
	return v
}

func (g *rig) switchOn(host string) Job {
	g.t.Helper()
	if _, err := g.SwitchOn(context.Background(), host, nil); err != nil {
		g.t.Fatal(err)
	}
	return g.jobDone(host)
}

func (g *rig) jobDone(host string) Job {
	g.t.Helper()
	g.Service.mu.Lock()
	j := g.jobs[host]
	g.Service.mu.Unlock()
	select {
	case <-j.done:
	case <-time.After(2 * time.Minute):
		g.t.Fatal("the job does not end")
	}
	g.Service.mu.Lock()
	defer g.Service.mu.Unlock()
	return j.copy()
}

// ask is a request, by the dashboard's way or the command line's.
func ask(t *testing.T, h http.Handler, method, path, body string, out any) int {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %d %q", method, path, w.Code, w.Body)
		}
	}
	return w.Code
}

func (g *rig) host(host string) Host {
	g.t.Helper()
	for _, h := range g.Hosts() {
		if h.Host == host {
			return h
		}
	}
	g.t.Fatalf("%s is not in the list", host)
	return Host{}
}

// collect visits now, and waits.
func (g *rig) collect(host string) Host {
	g.t.Helper()
	var h Host
	if code := ask(g.t, g.cli, "POST", "/v1/monitor/"+host+"/collect", "", &h); code != 200 {
		g.t.Fatalf("collect: %d", code)
	}
	return h
}

// settleTick is a tick, and waits for the visits that it began.
func (g *rig) settleTick() {
	g.t.Helper()
	g.tick()
	for _, b := range g.all() {
		b.mu.Lock()
		f := b.flight
		b.mu.Unlock()
		if f != nil {
			<-f.done
		}
	}
}

func (g *rig) now() time.Time { return g.clock.now() }

func (g *rig) add(d time.Duration) { g.clock.add(d) }

func (g *rig) network(n string) { g.hmu.Lock(); g.net = n; g.hmu.Unlock() }

func (g *rig) setConfig(c *probe.Config) { g.hmu.Lock(); g.config = c; g.hmu.Unlock() }

func (g *rig) lastReport(host string) Report {
	g.hmu.Lock()
	defer g.hmu.Unlock()
	return g.reports[host][len(g.reports[host])-1]
}

func (g *rig) move(from, to string) error {
	g.hmu.Lock()
	defer g.hmu.Unlock()
	g.hosts[to] = g.hosts[from]
	delete(g.hosts, from)
	return os.Rename(filepath.Join(g.dir, from), filepath.Join(g.dir, to))
}

func (g *rig) eventsOf(host string) []Event {
	g.t.Helper()
	var l EventList
	if code := ask(g.t, g.page, "GET", "/v1/monitor/"+host+"/events?range=7d", "", &l); code != 200 {
		g.t.Fatalf("events: %d", code)
	}
	return l.Events
}

func (g *rig) past(host, long, container string) History {
	g.t.Helper()
	var h History
	if code := ask(g.t, g.page, "GET", "/v1/monitor/"+host+"/history?range="+long+"&container="+container, "", &h); code != 200 {
		g.t.Fatalf("history: %d", code)
	}
	return h
}

func measuredIn(v []*float64) int {
	n := 0
	for _, x := range v {
		if x != nil {
			n++
		}
	}
	return n
}

// files is how many databases of servers there are.
func (g *rig) files() int {
	l, _ := filepath.Glob(filepath.Join(g.ws, "monitor", "*"))
	return len(l)
}

// everything is all that is in the workspace, but for the servers.
func (g *rig) everything() []string {
	var out []string
	filepath.WalkDir(g.ws, func(path string, d os.DirEntry, err error) error {
		if path == g.dir {
			return filepath.SkipDir
		}
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(path)
			out = append(out, string(b))
		}
		return nil
	})
	return out
}

func (v *server) leftovers() string {
	l, _ := filepath.Glob(filepath.Join(v.dir, "tmp", "*"))
	return strings.Join(l, " ")
}

func (v *server) mode(name string) { os.Chmod(filepath.Join(v.dir, name), 0o700) }

func writeFile(path, text string) error { return os.WriteFile(path, []byte(text), 0o600) }

func gz(t testing.TB, text string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	io.WriteString(z, text)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
