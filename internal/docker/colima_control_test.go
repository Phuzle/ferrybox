package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/history/historytest"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/selfupdate"
)

const colimaYAML = `# my own note
cpu: 2 # enough
disk: 60
memory: 4

# the rest is as it was
runtime: docker
mounts: []
`

// cBox is a container in the fake machine.
type cBox struct {
	id, name, rule, status string
	rm, sick               bool // --rm; health "starting" for a while
	labels                 map[string]string
	network                string
	refuse                 string // what Docker says to a start
	dies                   bool   // right after its start
}

// colimaRig is a Mac whose colima, launchctl and Docker are all made up. No
// program of the real computer is ever run: sys.run and sys.detach are the
// only ways to one, and both end here.
type colimaRig struct {
	t *testing.T
	*Colima
	sys     *system
	home    string
	history *historytest.Log
	page    http.Handler
	quit    func()

	mu       sync.Mutex
	up       bool
	boxes    []*cBox
	srv      *http.Server
	asks     []string          // of Docker: "POST /containers/<name>/start"
	ran      []string          // programs
	jobs     map[string]string // loaded launchd jobs, and their files
	runs     map[string]int
	busy     map[string]bool
	exit     map[string]int
	posts    []notify.Event
	inside   error                                      // of ssh into the machine
	noDocker bool                                       // nothing answers on the socket when it starts
	onStop   func(detached) error                       // instead of a stop that works
	onStart  func(label string) (exit int, said string) // before a start
	diskMost int                                        // the disk does not get bigger than that; 0: it does
}

func newColimaRig(t *testing.T, profiles ...string) *colimaRig {
	t.Helper()
	if len(profiles) == 0 {
		profiles = []string{"default"}
	}
	f := newFakeMac(t, profiles...)
	g := &colimaRig{t: t, sys: f.sys, home: f.home, history: &historytest.Log{}, up: true, jobs: map[string]string{}, runs: map[string]int{}, busy: map[string]bool{}, exit: map[string]int{}}
	for _, p := range profiles {
		f.write(".colima/"+p+"/colima.yaml", colimaYAML)
		lima := "colima"
		if p != "default" {
			lima += "-" + p
		}
		f.write(".colima/_lima/"+lima+"/colima.yaml", colimaYAML)
	}
	f.write("bin/colima", "#!/bin/sh\nexit 99\n")
	f.write("box/logs/x", "")
	if err := os.Chmod(filepath.Join(f.home, "bin/colima"), 0o700); err != nil {
		t.Fatal(err)
	}
	g.sys.getenv = func(n string) string {
		return map[string]string{"PATH": filepath.Join(f.home, "bin"), "USER": "me", "LIMA_HOME": "/elsewhere", "FERRYBOX_X": "secret"}[n]
	}
	g.sys.goos, g.sys.uid, g.sys.run, g.sys.detach = "darwin", 501, g.run, g.detach
	g.sys.alive = func(int) bool { g.mu.Lock(); defer g.mu.Unlock(); return g.up }
	g.boxes = []*cBox{
		{id: id64(1), name: "web", rule: "no", status: "running", labels: map[string]string{labelProject: "shop", labelService: "web", labelNeeds: "db:service_healthy:false"}},
		{id: id64(2), name: "db", rule: "no", status: "running", sick: true, labels: map[string]string{labelProject: "shop", labelService: "db"}},
		{id: id64(3), name: "cache", rule: "always", status: "running"},
		{id: id64(4), name: "tmp", rule: "no", rm: true, status: "running"},
		{id: id64(5), name: "old", rule: "no", status: "exited"},
	}
	g.serve(true)
	t.Cleanup(func() { g.quit(); g.serve(false) })
	g.boot()
	return g
}

// boot is ferrybox starting, also again.
func (g *colimaRig) boot() {
	g.t.Helper()
	host := ctlHost{filepath.Join(g.home, "box"), make(chan struct{}), io.Discard}
	s := &Service{sys: g.sys}
	s.init(nil, host.Logger())
	c := &Control{Engine: s, Reconnect: s.Reconnect, History: g.history, Home: g.home, Hide: HideText}
	x := &Colima{Engine: s, Control: c, wait: colimaWait{poll: time.Millisecond, settle: time.Millisecond, stop: 5 * time.Second, start: 5 * time.Second,
		docker: time.Second, back: 300 * time.Millisecond, healthy: 2 * time.Second, stays: time.Millisecond, left: 5 * time.Second},
		Notify: notify.PostFunc(func(_ context.Context, e notify.Event) error {
			g.mu.Lock()
			defer g.mu.Unlock()
			g.posts = append(g.posts, e)
			return nil
		})}
	g.Colima = x
	var stops []func(context.Context) error
	for _, start := range []func(context.Context) (func(context.Context) error, error){
		func(ctx context.Context) (func(context.Context) error, error) { return colimaFirst{x}.Start(ctx, host) },
		func(ctx context.Context) (func(context.Context) error, error) { return c.Start(ctx, host) },
		func(ctx context.Context) (func(context.Context) error, error) { return x.Start(ctx, host) },
	} {
		stop, err := start(context.Background())
		if err != nil {
			g.t.Fatal(err)
		}
		if stop != nil {
			stops = append(stops, stop)
		}
	}
	g.page = api.NewHTTPHandler(ctlBackend{}, x.Routes()...)
	g.quit = sync.OnceFunc(func() {
		for _, stop := range slices.Backward(stops) {
			if err := stop(short(g.t)); err != nil {
				g.t.Error(err)
			}
		}
	})
}

// serve has Docker answer on the socket, or not any more.
func (g *colimaRig) serve(on bool) {
	socket := filepath.Join(g.home, ".colima/default/docker.sock")
	if g.srv != nil {
		g.srv.Close()
		g.srv = nil
	}
	os.Remove(socket)
	if on {
		g.srv = serveSocket(g.t, socket, http.HandlerFunc(g.docker))
	}
}

func (g *colimaRig) docker(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	path := r.URL.Path
	if strings.HasPrefix(path, "/v1.") {
		path = path[strings.Index(path[1:], "/")+1:]
	}
	if path == "/_ping" {
		w.Header().Set("Api-Version", "1.44")
		io.WriteString(w, "OK")
		return
	}
	if path == "/containers/json" {
		out := []map[string]string{}
		for _, b := range g.boxes {
			if b.status != "exited" {
				out = append(out, map[string]string{"Id": b.id})
			}
		}
		json.NewEncoder(w).Encode(out)
		return
	}
	part := strings.Split(path, "/") // "", containers, id, verb
	at := slices.IndexFunc(g.boxes, func(b *cBox) bool { return len(part) == 4 && b.id == part[2] })
	if at < 0 {
		dockerNo(w, 404, "No such container")
		return
	}
	b := g.boxes[at]
	switch part[3] {
	case "json":
		json.NewEncoder(w).Encode(g.inspect(b))
		return
	case "start":
		if b.refuse != "" {
			dockerNo(w, 500, b.refuse)
			return
		}
		if b.status = "running"; b.dies {
			b.status = "exited"
		}
	case "pause":
		b.status = "paused"
	}
	g.asks = append(g.asks, r.Method+" "+part[3]+" "+b.name)
	w.WriteHeader(204)
}

func (g *colimaRig) inspect(b *cBox) map[string]any {
	state := map[string]any{"Status": b.status, "ExitCode": 7}
	if b.sick && b.status == "running" {
		state["Health"] = map[string]string{"Status": "starting"}
		b.sick = false // the next time it is well
	}
	return map[string]any{"Id": b.id, "Name": "/" + b.name, "State": state, "Config": map[string]any{"Labels": b.labels},
		"HostConfig": map[string]any{"AutoRemove": b.rm, "RestartPolicy": map[string]string{"Name": b.rule}, "NetworkMode": b.network}}
}

// off is what `colima stop` does.
func (g *colimaRig) off() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.up = false
	g.serve(false)
	for _, b := range g.boxes {
		if b.status != "exited" {
			b.status = "exited"
		}
	}
	g.boxes = slices.DeleteFunc(g.boxes, func(b *cBox) bool { return b.rm })
}

// on is what `colima start` does. Callers hold mu.
func (g *colimaRig) on() {
	g.up = true
	now := time.Now()
	os.Chtimes(filepath.Join(g.home, ".colima/_lima/colima/vz.pid"), now, now)
	b, _ := os.ReadFile(filepath.Join(g.home, ".colima/default/colima.yaml"))
	if s, err := parseColima(b); err == nil && g.diskMost > 0 && s.Disk > g.diskMost {
		s.Disk = g.diskMost
		b, _ = editColima(b, s)
	}
	os.WriteFile(filepath.Join(g.home, ".colima/_lima/colima/colima.yaml"), b, 0o600)
	for _, b := range g.boxes {
		if b.rule == "always" {
			b.status = "running"
		}
	}
	if !g.noDocker {
		g.serve(true)
	}
}

func (g *colimaRig) detach(ctx context.Context, p detached) error {
	g.mu.Lock()
	g.ran = append(g.ran, filepath.Base(p.name)+" "+strings.Join(p.args, " "))
	do := g.onStop
	g.mu.Unlock()
	if p.name != filepath.Join(g.home, "bin/colima") {
		g.t.Errorf("ran %s", p.name)
	}
	if p.started != nil {
		p.started(4711)
	}
	if do != nil {
		return do(p)
	}
	g.off()
	return nil
}

func (g *colimaRig) run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := filepath.Base(name) + " " + strings.Join(args, " ")
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case name == "ps":
		return []byte("/opt/bin/limactl\n"), nil
	case line == "sysctl -n hw.memsize":
		return []byte("25769803776\n"), nil // 24 GiB
	case line == "colima version":
		return []byte("colima version 0.10.3\ngit commit: x\n"), nil
	case name == "ssh":
		if g.inside != nil {
			return nil, g.inside
		}
		var out []any
		ids := ""
		for _, b := range g.boxes {
			if b.status == "running" {
				ids += b.id + "\n"
				out = append(out, g.inspect(b))
			}
		}
		if strings.Contains(line, "docker ps") {
			return []byte(ids), nil
		}
		return json.Marshal(out)
	case name != "launchctl":
		return nil, errors.New("not expected: " + line)
	}
	if args[0] != "print" {
		g.ran = append(g.ran, line)
	}
	no := &runError{code: 113, said: "Could not find service"}
	label := strings.TrimPrefix(args[1], "gui/501/")
	file, loaded := g.jobs[label]
	switch args[0] {
	case "bootstrap":
		b, err := os.ReadFile(args[2])
		if err != nil {
			return nil, err
		}
		top, err := readPlist(b)
		if err != nil {
			return nil, err
		}
		g.jobs[top["Label"].(string)] = args[2]
		return nil, nil
	case "bootout":
		if !loaded {
			return nil, no
		}
		delete(g.jobs, label)
		delete(g.runs, label)
		return nil, nil
	case "print":
		if !loaded {
			return nil, no
		}
		state, exit := "not running", "(never exited)"
		if g.busy[label] {
			state = "running"
		}
		if g.runs[label] > 0 {
			exit = fmt.Sprint(g.exit[label])
		}
		return fmt.Appendf(nil, "%s = {\n\tactive count = 0\n\tpath = %s\n\tstate = %s\n\n\tprogram = /x/colima\n\truns = %d\n\tlast exit code = %s\n\n\tresource coalition = {\n\t\tstate = active\n\t}\n}\n",
			args[1], file, state, g.runs[label], exit), nil
	case "kickstart":
		if !loaded {
			return nil, no
		}
		if g.busy[label] {
			return nil, nil
		}
		g.runs[label]++
		if g.onStart != nil {
			exit, said := g.onStart(label)
			if g.exit[label] = exit; exit != 0 {
				b, _ := os.ReadFile(file)
				top, _ := readPlist(b)
				if log, _ := top["StandardErrorPath"].(string); log != "" {
					os.WriteFile(log, []byte(said), 0o600)
				}
				return nil, nil
			}
		}
		g.exit[label] = 0
		g.on()
		return nil, nil
	}
	return nil, errors.New("not expected: " + line)
}

// userJob puts a job of the user's into LaunchAgents.
func (g *colimaRig) userJob(label string, loaded bool, args []string, more string) string {
	g.t.Helper()
	file := filepath.Join(g.home, "Library/LaunchAgents", label+".plist")
	text := `<?xml version="1.0"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "x"><plist version="1.0"><dict><key>Label</key><string>` + label +
		`</string><key>ProgramArguments</key><array><string>` + strings.Join(args, "</string><string>") + `</string></array><key>RunAtLoad</key><true/>` + more + `</dict></plist>`
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		g.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		g.t.Fatal(err)
	}
	if loaded {
		g.mu.Lock()
		g.jobs[label] = file
		g.mu.Unlock()
	}
	return file
}

func (g *colimaRig) ask(method, path, body string, want int, out any) string {
	g.t.Helper()
	return (&ctlRig{t: g.t}).ask(g.page, method, "/v1/docker/colima"+path, body, want, out)
}

func (g *colimaRig) refused(method, path, body string, want int, code string) Refusal {
	g.t.Helper()
	return (&ctlRig{t: g.t}).refused(g.page, method, "/v1/docker/colima"+path, body, want, code)
}

// agreed asks for a stop or restart, and says yes.
func (g *colimaRig) agreed(action, body string) ColimaJob {
	g.t.Helper()
	var q ConfirmColima
	g.ask("POST", "/default/"+action, body, 409, &q)
	if q.Code != "confirm_needed" {
		g.t.Fatalf("%+v", q)
	}
	var j ColimaJob
	g.ask("POST", "/default/"+action+"?confirm="+q.Confirm, body, 202, &j)
	return j
}

// over waits for a job.
func (g *colimaRig) over(j ColimaJob, state string) ColimaJob {
	g.t.Helper()
	until(g.t, "the job", func() bool { g.ask("GET", "/jobs/"+j.ID, "", 200, &j); return j.Ended != nil })
	if j.State != state {
		g.t.Fatalf("%s: %s, want %s: %+v", j.State, j.Error, state, j)
	}
	// Its turn ends right after it.
	until(g.t, "its turn", func() bool {
		g.Control.turns.mu.Lock()
		defer g.Control.turns.mu.Unlock()
		return g.Control.turns.alone == ""
	})
	return j
}

func (g *colimaRig) did() (ran, asks []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	ran, asks = g.ran, g.asks
	g.ran, g.asks = nil, nil
	return ran, asks
}

func (g *colimaRig) one() ColimaProfile {
	g.t.Helper()
	var l ColimaList
	g.ask("GET", "", "", 200, &l)
	if !l.Supported || len(l.Profiles) != 1 {
		g.t.Fatalf("%+v", l)
	}
	return l.Profiles[0]
}

func (g *colimaRig) statusOf(name string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, b := range g.boxes {
		if b.name == name {
			return b.status
		}
	}
	return "none"
}

func (g *colimaRig) told() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []string
	for _, p := range g.posts {
		out = append(out, p.Title+": "+p.Body)
	}
	g.posts = nil
	return out
}

func (g *colimaRig) label() string { return ns.Label(ns.Name()) + ".colima" }

func sameLines(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

// A restart names what stops before anything does, has the list on the disk
// before the machine stops, and brings back what ran, in order.
func TestColimaRestart(t *testing.T) {
	g := newColimaRig(t)
	var q ConfirmColima
	g.ask("POST", "/default/restart", "{}", 409, &q)
	var got []string
	for _, c := range q.Containers {
		got = append(got, c.Name+" "+c.Back)
	}
	sameLines(t, "containers", got, []string{"cache docker", "db ferrybox", "tmp gone", "web ferrybox"})
	if q.Code != "confirm_needed" || q.Confirm == "" || !strings.HasPrefix(q.Error, "This stops 4 containers.") {
		t.Errorf("%+v", q)
	}
	if ran, asks := g.did(); len(ran)+len(asks) > 0 {
		t.Errorf("asking did %q %q", ran, asks)
	}

	var onDisk colimaRecord
	g.onStop = func(p detached) error {
		b, err := os.ReadFile(filepath.Join(g.home, "box/docker/colima/colima.json"))
		if err != nil || json.Unmarshal(b, &onDisk) != nil {
			t.Errorf("no record before the stop: %v", err)
		}
		if !slices.Contains(p.env, "HOME="+g.home) || slices.ContainsFunc(p.env, func(e string) bool { return strings.HasPrefix(e, "LIMA_HOME") || strings.Contains(e, "secret") }) {
			t.Errorf("env %q", p.env)
		}
		g.off()
		return nil
	}
	var j ColimaJob
	g.ask("POST", "/default/restart?confirm="+q.Confirm, "{}", 202, &j)
	j = g.over(j, ColimaDone)
	if onDisk.ID != j.ID || onDisk.Ended != nil || !onDisk.Stopping || len(onDisk.Containers) != 4 {
		t.Errorf("on the disk before the stop: %+v", onDisk)
	}
	ran, asks := g.did()
	target := "gui/501/" + g.label()
	plist := filepath.Join(g.home, "box/docker/colima", g.label()+".plist")
	sameLines(t, "programs", ran, []string{"colima stop --profile=default", "launchctl bootout " + target, "launchctl bootstrap gui/501 " + plist, "launchctl kickstart " + target})
	// cache comes back by itself, and web waits for db.
	sameLines(t, "Docker", asks, []string{"POST start db", "POST start web"})
	for _, c := range j.Containers {
		if want := map[string]string{"tmp": BoxGone}[c.Name]; c.State != want && c.State != BoxRuns {
			t.Errorf("%+v", c)
		}
	}
	if g.statusOf("old") != "exited" {
		t.Error("a container that did not run before was started")
	}
	for _, s := range j.Steps {
		if s.State != stepDone {
			t.Errorf("%+v", s)
		}
	}
	sameLines(t, "timeline", g.history.Take(), []string{"docker ok Docker: Restarted Colima from the dashboard (4 containers)"})
	if told := g.told(); len(told) > 0 {
		t.Errorf("told %q", told)
	}

	// The token was for one use.
	g.refused("POST", "/default/restart?confirm="+q.Confirm, "{}", 409, "confirm_stale")

	// ferrybox's own job starts nothing at login, and lets the machine live on.
	b, err := os.ReadFile(plist)
	if err != nil {
		t.Fatal(err)
	}
	top, err := readPlist(b)
	if err != nil {
		t.Fatal(err)
	}
	env, _ := top["EnvironmentVariables"].(map[string]any)
	if top["AbandonProcessGroup"] != true || top["RunAtLoad"] != nil || top["KeepAlive"] != nil || env["COLIMA_SAVE_CONFIG"] != "false" || env["LIMA_HOME"] != nil {
		t.Errorf("plist %v", top)
	}
	if _, err := os.Stat(filepath.Join(g.home, "Library")); err == nil {
		t.Error("ferrybox wrote into ~/Library")
	}
}

// A token is good for one profile, action, settings and list only.
func TestColimaToken(t *testing.T) {
	g := newColimaRig(t, "default", "work")
	token := func(path, body string) string {
		var q ConfirmColima
		g.ask("POST", path, body, 409, &q)
		return q.Confirm
	}
	const more = `{"settings":{"cpus":3}}`
	g.refused("POST", "/default/stop?confirm="+token("/default/restart", "{}"), "{}", 409, "confirm_stale")
	g.refused("POST", "/default/restart?confirm="+token("/default/restart", "{}"), more, 409, "confirm_stale")
	g.refused("POST", "/default/restart?confirm="+token("/default/restart", more), `{"settings":{"cpus":4}}`, 409, "confirm_stale")
	g.refused("POST", "/work/restart?confirm="+token("/default/restart", "{}"), "{}", 409, "confirm_stale")
	g.refused("POST", "/default/restart?confirm=nonsense", "{}", 409, "confirm_stale")
	g.refused("POST", "/none/stop", "{}", 404, "not_found")
	g.ask("POST", "/default/stop", more, 400, nil)

	// One more container than was shown: nothing is stopped.
	tok := token("/default/stop", "{}")
	g.mu.Lock()
	g.boxes[4].status = "running"
	g.mu.Unlock()
	g.refused("POST", "/default/stop?confirm="+tok, "{}", 409, "changed")
	// One less is fine.
	tok = token("/default/stop", "{}")
	g.mu.Lock()
	g.boxes[4].status = "exited"
	g.mu.Unlock()
	if ran, _ := g.did(); len(ran) > 0 {
		t.Errorf("ran %q", ran)
	}
	var j ColimaJob
	g.ask("POST", "/default/stop?confirm="+tok, "{}", 202, &j)
	if j = g.over(j, ColimaDone); len(j.Containers) != 4 {
		t.Errorf("%+v", j.Containers)
	}
}

// Without a list nothing is stopped. The list also comes from inside the
// machine, when only the way to it is broken.
func TestColimaNotListed(t *testing.T) {
	g := newColimaRig(t)
	var q ConfirmColima
	g.ask("POST", "/default/restart", "{}", 409, &q)
	g.mu.Lock()
	g.serve(false)
	g.inside = &runError{code: 255, said: "Connection refused"}
	g.mu.Unlock()
	g.refused("POST", "/default/restart", "{}", 409, "not_listed")
	no := g.refused("POST", "/default/restart?confirm="+q.Confirm, "{}", 409, "not_listed")
	if !strings.Contains(no.Error, "stops nothing") {
		t.Errorf("%q", no.Error)
	}
	if ran, _ := g.did(); len(ran) > 0 || g.one().Job != nil {
		t.Errorf("ran %q", ran)
	}
	g.mu.Lock()
	g.inside = nil
	g.mu.Unlock()
	g.ask("POST", "/default/restart", "{}", 409, &q)
	if len(q.Containers) != 4 {
		t.Errorf("%+v", q.Containers)
	}
	g.over(g.agreed("restart", "{}"), ColimaDone)
	if g.statusOf("web") != "running" {
		t.Error("web does not run")
	}
}

// What runs when Colima was stopped with ferrybox runs again when ferrybox
// starts it.
func TestColimaStopStart(t *testing.T) {
	g := newColimaRig(t)
	g.mu.Lock()
	g.boxes[2].status = "paused" // cache
	g.mu.Unlock()
	g.refused("POST", "/default/start", "{}", 409, "not_needed")
	j := g.over(g.agreed("stop", "{}"), ColimaDone)
	if ran, _ := g.did(); len(ran) != 1 || len(j.Steps) != 2 {
		t.Errorf("ran %q, %+v", ran, j.Steps)
	}
	is := g.one()
	if is.Running || !slices.Equal(is.Missing, []string{"cache", "db", "web"}) {
		t.Errorf("%+v", is)
	}
	g.refused("POST", "/default/stop", "{}", 409, "not_needed")
	g.refused("POST", "/default/restart", "{}", 409, "not_running")
	g.quit()
	g.boot() // the list is on the disk
	g.ask("POST", "/default/start", "{}", 202, &j)
	g.over(j, ColimaDone)
	ran, asks := g.did()
	if len(ran) != 3 || ran[2] != "launchctl kickstart gui/501/"+g.label() {
		t.Errorf("ran %q", ran)
	}
	sameLines(t, "Docker", asks, []string{"POST start db", "POST start web", "POST pause cache"})
	if is := g.one(); !is.Running || len(is.Missing) > 0 || g.statusOf("cache") != "paused" {
		t.Errorf("%+v", is)
	}
	sameLines(t, "timeline", g.history.Take(), []string{"docker ok Docker: Stopped Colima from the dashboard (4 containers)", "docker ok Docker: Started Colima from the dashboard (3 containers)"})
}

// Someone starts it without ferrybox: then what runs is their choice.
func TestColimaStartedByHand(t *testing.T) {
	g := newColimaRig(t)
	g.over(g.agreed("stop", "{}"), ColimaDone)
	if len(g.one().Missing) == 0 {
		t.Fatal("nothing is missing")
	}
	time.Sleep(20 * time.Millisecond)
	g.mu.Lock()
	g.on()
	g.mu.Unlock()
	if is := g.one(); !is.Running || len(is.Missing) > 0 {
		t.Errorf("%+v", is)
	}
	g.refused("POST", "/default/start", "{}", 409, "not_needed")
}

func TestColimaSettings(t *testing.T) {
	g := newColimaRig(t)
	file := filepath.Join(g.home, ".colima/default/colima.yaml")
	for body, want := range map[string]string{
		`{"cpus":999}`:      "processors",
		`{"cpus":-1}`:       "at least 1",
		`{"memory":19}`:     "up to 18 GB",
		`{"memory":2.5}`:    "whole GB",
		`{"disk":59}`:       "60 GB, and can only become larger",
		`{"disk":99999999}`: "disk of this computer",
	} {
		if no := g.refused("PUT", "/default/settings", body, 400, "bad_settings"); !strings.Contains(no.Error, want) {
			t.Errorf("%s: %q", body, no.Error)
		}
		g.refused("POST", "/default/restart", `{"settings":`+body+`}`, 400, "bad_settings")
	}
	if b, _ := os.ReadFile(file); string(b) != colimaYAML {
		t.Fatalf("a refused change wrote:\n%s", b)
	}

	// Saved only: the machine goes on with the old ones, and the page says so.
	var saved ColimaSaved
	g.ask("PUT", "/default/settings", `{"memory":6}`, 200, &saved)
	if is := g.one(); !saved.Restart || !is.Pending || is.Settings.Memory != 6 || is.InUse.Memory != 4 {
		t.Errorf("%+v, %+v", saved, is)
	}
	if b, _ := os.ReadFile(saved.Backup); string(b) != colimaYAML {
		t.Errorf("backup %s:\n%s", saved.Backup, b)
	}
	if ran, _ := g.did(); len(ran) > 0 {
		t.Errorf("ran %q", ran)
	}

	// With a restart: every other line stays, and they are in use after it.
	var q ConfirmColima
	g.ask("POST", "/default/restart", `{"settings":{"cpus":1,"disk":80}}`, 409, &q)
	if q.From == nil || *q.From != (ColimaSettings{2, 6, 60}) || *q.To != (ColimaSettings{1, 6, 80}) {
		t.Errorf("%+v %+v", q.From, q.To)
	}
	j := g.over(g.agreed("restart", `{"settings":{"cpus":1,"disk":80}}`), ColimaDone)
	want := strings.NewReplacer("cpu: 2 #", "cpu: 1 #", "disk: 60", "disk: 80", "memory: 4", "memory: 6").Replace(colimaYAML)
	if b, _ := os.ReadFile(file); string(b) != want {
		t.Errorf("the file:\n%s", b)
	}
	if is := g.one(); is.Pending || *is.InUse != *j.To {
		t.Errorf("%+v", is)
	}

	// Colima only warns when it cannot make the disk larger.
	g.diskMost = 80
	if j = g.over(g.agreed("restart", `{"settings":{"disk":90}}`), ColimaTrouble); !strings.Contains(j.Error, "The disk has 80 GB and not 90") {
		t.Errorf("%q", j.Error)
	}
	// It did not get it, so it can be taken back.
	g.ask("PUT", "/default/settings", `{"disk":80}`, 200, nil)

	// A file that somebody wrote in another way is theirs to change.
	for text, why := range map[string]string{
		"cpu: 2\ncpu: 3\nmemory: 2\ndisk: 60\n": "twice", "cpu: 2\nmemory: 2\n": "does not say disk", "cpu: &n 2\nmemory: 2\ndisk: 60\n": "plain number",
		"cpu: 2\nmemory: 2\ndisk: 60\n---\ncpu: 4\n": "more than one part",
	} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if no := g.refused("PUT", "/default/settings", `{"cpus":1}`, 409, "odd_file"); !strings.Contains(no.Error, why) {
			t.Errorf("%q: %q", text, no.Error)
		}
		if b, _ := os.ReadFile(file); string(b) != text {
			t.Errorf("wrote %q", b)
		}
	}
}

// Links to a file of dotfiles stay, and so do modes and Windows' line ends.
func TestColimaSettingsFile(t *testing.T) {
	g := newColimaRig(t)
	file, real := filepath.Join(g.home, ".colima/default/colima.yaml"), filepath.Join(g.home, "dot.yaml")
	text := strings.ReplaceAll(colimaYAML, "\n", "\r\n")
	if err := os.WriteFile(real, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(real, 0o644); err != nil { // whatever the umask is
		t.Fatal(err)
	}
	os.Remove(file)
	if err := os.Symlink(real, file); err != nil {
		t.Fatal(err)
	}
	for i := range colimaBackups + 3 {
		g.ask("PUT", "/default/settings", fmt.Sprintf(`{"cpus":%d}`, 1+i%2), 200, nil)
		time.Sleep(2 * time.Millisecond) // backups are named by the time
	}
	if st, err := os.Lstat(file); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is gone: %v", err)
	}
	st, _ := os.Stat(real)
	if b, _ := os.ReadFile(real); st.Mode().Perm() != 0o644 || string(b) != strings.Replace(text, "cpu: 2", "cpu: 1", 1) {
		t.Errorf("%v %q", st.Mode(), b)
	}
	if list, _ := os.ReadDir(filepath.Join(g.home, "box/docker/colima/backups")); len(list) != colimaBackups {
		t.Errorf("%d backups", len(list))
	}
}

func TestMemoryMost(t *testing.T) {
	for have, want := range map[int64]int{0: 0, 4: 1, 8: 4, 16: 12, 24: 18, 64: 48} {
		if got := memoryMost(have * gib); got != want {
			t.Errorf("%d GB: %d, want %d", have, got, want)
		}
	}
}

// The user's own job is used where there is one, and never changed.
func TestColimaUserJob(t *testing.T) {
	const abandon = "<key>AbandonProcessGroup</key><true/>"
	for name, c := range map[string]struct {
		args   []string
		more   string
		loaded bool
		used   bool
	}{
		"plain":           {[]string{"/opt/bin/colima", "start"}, abandon, true, true},
		"with a shell":    {[]string{"/bin/zsh", "-lc", "exec /opt/bin/colima start --profile default"}, abandon, true, true},
		"with flags":      {[]string{"/opt/bin/colima", "start", "--runtime", "docker", "default"}, abandon, true, true},
		"brew, ended":     {[]string{"/opt/bin/colima", "start", "-f"}, "<key>KeepAlive</key><dict><key>SuccessfulExit</key><true/></dict>", true, true},
		"not loaded":      {[]string{"/opt/bin/colima", "start"}, abandon, false, false},
		"ends the group":  {[]string{"/opt/bin/colima", "start"}, "", true, false},
		"another profile": {[]string{"/opt/bin/colima", "start", "-p", "work"}, abandon, true, false},
		"another home":    {[]string{"/opt/bin/colima", "start"}, abandon + "<key>EnvironmentVariables</key><dict><key>COLIMA_HOME</key><string>/x</string></dict>", true, false},
		"another command": {[]string{"/opt/bin/colima", "status"}, abandon, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			g := newColimaRig(t)
			file := g.userJob("me.colima", c.loaded, c.args, c.more)
			before, _ := os.ReadFile(file)
			if is := g.one(); is.Starter.Own == c.used || c.used && is.Starter.File != file {
				t.Errorf("%+v", is.Starter)
			}
			g.over(g.agreed("restart", "{}"), ColimaDone)
			ran, _ := g.did()
			mine := slices.ContainsFunc(ran, func(l string) bool { return strings.Contains(l, g.label()) })
			theirs := slices.ContainsFunc(ran, func(l string) bool {
				return strings.Contains(l, "me.colima") && l != "launchctl kickstart gui/501/me.colima"
			})
			if mine == c.used || theirs {
				t.Errorf("ran %q", ran)
			}
			if b, _ := os.ReadFile(file); string(b) != string(before) {
				t.Error("the user's file changed")
			}
			if list, _ := os.ReadDir(filepath.Dir(file)); len(list) != 1 {
				t.Errorf("a second starter at login: %v", list)
			}
		})
	}
}

// A job that starts Colima again whenever it ends does not let it stop. One
// of Homebrew's stays in the foreground, also after `colima stop`.
func TestColimaKept(t *testing.T) {
	g := newColimaRig(t)
	g.userJob("homebrew.mxcl.colima", true, []string{"/opt/bin/colima", "start"}, "<key>KeepAlive</key><true/>")
	for _, a := range []string{"stop", "restart"} {
		if no := g.refused("POST", "/default/"+a, "{}", 409, "kept_by_job"); !strings.Contains(no.Error, "`brew services stop colima`") {
			t.Errorf("%q", no.Error)
		}
	}
	if g.one().Kept == "" {
		t.Error("the page does not say it")
	}

	g = newColimaRig(t)
	g.userJob("homebrew.mxcl.colima", true, []string{"/opt/bin/colima", "start", "-f"}, "<key>KeepAlive</key><dict><key>SuccessfulExit</key><true/></dict>")
	g.busy["homebrew.mxcl.colima"] = true
	g.over(g.agreed("restart", "{}"), ColimaDone)
	if ran, _ := g.did(); !slices.Contains(ran, "launchctl kickstart gui/501/"+g.label()) {
		t.Errorf("ran %q", ran)
	}
}

func TestColimaFixedByJob(t *testing.T) {
	g := newColimaRig(t)
	file := g.userJob("me.colima", true, []string{"/opt/bin/colima", "start", "--cpu", "4"}, "<key>AbandonProcessGroup</key><true/>")
	if no := g.refused("PUT", "/default/settings", `{"cpus":1}`, 409, "fixed_by_job"); !strings.Contains(no.Error, file) {
		t.Errorf("%q", no.Error)
	}
	g.ask("PUT", "/default/settings", `{"memory":5}`, 200, nil)
}

// While a job goes on nothing else begins, and it does not begin while
// something else goes on.
func TestColimaAlone(t *testing.T) {
	g := newColimaRig(t)
	leave, err := g.Control.turns.join("space on Docker's disk is being freed")
	if err != nil {
		t.Fatal(err)
	}
	var q ConfirmColima
	g.ask("POST", "/default/restart", "{}", 409, &q)
	if no := g.refused("POST", "/default/restart?confirm="+q.Confirm, "{}", 409, "busy"); !strings.Contains(no.Error, "is being freed") {
		t.Errorf("%q", no.Error)
	}
	leave()
	leave() // twice is once
	if ran, _ := g.did(); len(ran) > 0 {
		t.Errorf("ran %q", ran)
	}

	in, out := make(chan struct{}), make(chan struct{})
	g.onStop = func(detached) error { close(in); <-out; g.off(); return nil }
	j := g.agreed("restart", "{}")
	<-in
	busy := func(what string, err error) {
		t.Helper()
		var no *ctlError
		if !errors.As(err, &no) || no.Code != "busy" || !strings.Contains(no.Error(), "Colima is being restarted") {
			t.Errorf("%s: %v", what, err)
		}
	}
	c, ctx := g.Control, short(t)
	_, err = c.act(ctx, "web", verbStop, "")
	busy("an action", err)
	_, err = c.remove(ctx, "old", false, "", "")
	busy("a removal", err)
	n := 1.0
	_, err = c.setLimits(ctx, "web", LimitsRequest{CPUs: &n}, "")
	busy("limits", err)
	_, err = c.repair(ctx, "")
	busy("a repair", err)
	clean := &Cleanup{Control: c}
	_, err = clean.begin(nil, "")
	busy("a cleanup", err)
	if len(clean.jobs) > 0 {
		t.Error("the cleanup is there")
	}
	comp := &Compose{Control: c, ctx: ctx}
	_, err = comp.begin(&composeJob{ComposeJob: ComposeJob{Project: "shop"}}, func(context.Context) { t.Error("compose ran") })
	busy("compose", err)
	rules := &Rules{Control: c, ctx: ctx}
	r := &rule{}
	if rules.begin(r, func(job) { t.Error("a rule acted") }); r.stop != nil {
		t.Error("the rule thinks that it acts")
	}
	g.refused("PUT", "/default/settings", `{"cpus":1}`, 409, "busy")
	g.refused("POST", "/default/start", "{}", 409, "busy")
	g.refused("DELETE", "/default/missing", "", 409, "busy")

	// It is in Activity with its step, and holds back a restart of ferrybox.
	list := g.Activity()
	if len(list) != 1 || list[0].State != activity.Running || list[0].Title != "Restart Colima" || list[0].Detail != "Step 2 of 5: stopping the virtual machine" {
		t.Errorf("%+v", list)
	}
	sameLines(t, "busy", selfupdate.ActivityBusy(g.Colima).Busy(), []string{"Restart Colima"})
	if err := g.Act(ctx, list[0].ID, activity.Cancel); !errors.Is(err, activity.ErrAction) {
		t.Errorf("cancel: %v", err)
	}
	if err := g.Act(ctx, "docker-cleanup:x", activity.Cancel); !errors.Is(err, activity.ErrUnknown) {
		t.Errorf("another's: %v", err)
	}
	close(out)
	g.over(j, ColimaDone)
	if busy := selfupdate.ActivityBusy(g.Colima).Busy(); len(busy) > 0 {
		t.Errorf("busy %q", busy)
	}
	if leave, err = c.turns.join("x"); err != nil {
		t.Error(err)
	} else {
		leave()
	}
}

// What goes wrong at each step, what is said, and what is left.
func TestColimaFails(t *testing.T) {
	t.Run("no room for the record", func(t *testing.T) {
		g := newColimaRig(t)
		var q ConfirmColima
		g.ask("POST", "/default/restart", "{}", 409, &q)
		if err := os.WriteFile(filepath.Join(g.home, "box/docker"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		g.refused("POST", "/default/restart?confirm="+q.Confirm, "{}", 500, "not_saved")
		if ran, _ := g.did(); len(ran) > 0 {
			t.Errorf("ran %q", ran)
		}
	})
	t.Run("it does not stop", func(t *testing.T) {
		g := newColimaRig(t)
		g.onStop = func(p detached) error {
			os.WriteFile(p.log, []byte("time=\"x\" level=info msg=\"stopping\"\ntime=\"x\" level=fatal msg=\"error stopping: \\\"vm\\\" hangs\"\n"), 0o600)
			return errors.New("exit status 1")
		}
		j := g.over(g.agreed("restart", "{}"), ColimaFailed)
		if j.Error != `The virtual machine did not stop. Colima says: error stopping: "vm" hangs.` {
			t.Errorf("%q", j.Error)
		}
		if is := g.one(); len(is.Missing) > 0 || !is.Running || !is.Open {
			t.Errorf("%+v", is) // all of it still runs
		}
		g.ask("DELETE", "/default/missing", "", 200, nil)
		if g.one().Open {
			t.Error("put away, and still there")
		}
		if told := g.told(); len(told) != 1 || !strings.HasPrefix(told[0], "Could not restart Colima: ") {
			t.Errorf("told %q", told)
		}
	})
	t.Run("it hangs", func(t *testing.T) {
		g := newColimaRig(t)
		g.onStop = func(detached) error { return errStillRuns }
		if j := g.over(g.agreed("stop", "{}"), ColimaFailed); !strings.Contains(j.Error, "Colima did not stop within") {
			t.Errorf("%q", j.Error)
		}
	})
	t.Run("an error, but it is off", func(t *testing.T) {
		g := newColimaRig(t)
		g.onStop = func(detached) error { g.off(); return errors.New("exit status 1") }
		g.over(g.agreed("restart", "{}"), ColimaDone)
	})
	t.Run("it does not start", func(t *testing.T) {
		g := newColimaRig(t)
		g.onStart = func(string) (int, string) {
			return 1, "time=\"x\" level=fatal msg=\"error starting vm: not enough memory\"\n"
		}
		j := g.over(g.agreed("restart", `{"settings":{"memory":8}}`), ColimaFailed)
		if !strings.Contains(j.Error, "did not start. Colima says: error starting vm: not enough memory") || j.From.Memory != 4 || j.Backup == "" {
			t.Errorf("%+v", j)
		}
		is := g.one()
		if is.Running || !is.Open || !slices.Equal(is.Missing, []string{"cache", "db", "web"}) {
			t.Errorf("%+v", is)
		}
		// With the old settings again, all of it comes back.
		g.mu.Lock()
		g.onStart = nil
		g.mu.Unlock()
		g.ask("POST", "/default/start", `{"settings":{"memory":4}}`, 202, &j)
		g.over(j, ColimaDone)
		if g.statusOf("web") != "running" || g.one().Open {
			t.Error("web does not run, or it is still open")
		}
	})
	t.Run("Docker does not answer after it", func(t *testing.T) {
		g := newColimaRig(t)
		g.noDocker = true
		if j := g.over(g.agreed("restart", "{}"), ColimaFailed); !strings.Contains(j.Error, "ferrybox docker repair") {
			t.Errorf("%q", j.Error)
		}
	})
	t.Run("a container does not start", func(t *testing.T) {
		g := newColimaRig(t)
		g.boxes[0].refuse, g.boxes[1].dies = "port is already allocated", true
		j := g.over(g.agreed("restart", "{}"), ColimaTrouble)
		if j.Error != "Not running any more: db and web." {
			t.Errorf("%q", j.Error)
		}
		for _, c := range j.Containers {
			if c.Name == "web" && !strings.Contains(c.Why, "port is already allocated") || c.Name == "db" && !strings.Contains(c.Why, "exit code 7") {
				t.Errorf("%+v", c)
			}
		}
		// Once that is mended, a start brings back only these.
		g.mu.Lock()
		g.boxes[0].refuse, g.boxes[1].dies = "", false
		g.mu.Unlock()
		g.did()
		sameLines(t, "missing", g.one().Missing, []string{"db", "web"})
		if !g.one().Open {
			t.Error("nothing says that two are missing")
		}
		g.ask("POST", "/default/start", "{}", 202, &j)
		g.over(j, ColimaDone)
		ran, asks := g.did()
		sameLines(t, "programs", ran, nil)
		sameLines(t, "Docker", asks, []string{"POST start db", "POST start web"})
	})
	t.Run("the user does not want them", func(t *testing.T) {
		g := newColimaRig(t)
		g.boxes[0].refuse = "no"
		g.over(g.agreed("restart", "{}"), ColimaTrouble)
		g.ask("DELETE", "/default/missing", "", 200, nil)
		if is := g.one(); len(is.Missing) > 0 || is.Open {
			t.Errorf("%+v", is)
		}
		g.quit()
		g.boot()
		if is := g.one(); len(is.Missing) > 0 {
			t.Errorf("after a new start: %+v", is)
		}
	})
}

// ferrybox ends in the middle. The next start finds that, keeps other work
// away until it knows, says what is missing, and starts nothing by itself.
func TestColimaInterrupted(t *testing.T) {
	for name, c := range map[string]struct {
		at      func(g *colimaRig, in chan struct{})
		then    func(g *colimaRig) // while no ferrybox runs
		says    string
		missing []string
		told    bool
	}{
		"while it stops": {
			at: func(g *colimaRig, in chan struct{}) {
				g.onStop = func(detached) error { close(in); time.Sleep(20 * time.Millisecond); return errStillRuns }
			},
			then: func(g *colimaRig) { g.off() },
			says: "The virtual machine is off. Start it to have cache, db and web run again", missing: []string{"cache", "db", "web"},
		},
		"while it starts": {
			at: func(g *colimaRig, in chan struct{}) {
				g.onStart = func(label string) (int, string) { close(in); g.busy[label] = true; g.noDocker = true; return 0, "" }
			},
			then: func(g *colimaRig) {
				g.mu.Lock()
				defer g.mu.Unlock()
				g.busy[g.label()] = false
				g.serve(true)
			},
			says: "The virtual machine runs. Not running any more: db and web.", missing: []string{"db", "web"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newColimaRig(t)
			in := make(chan struct{})
			c.at(g, in)
			var j ColimaJob
			j = g.agreed("restart", "{}")
			<-in
			g.quit()
			g.did()
			g.boot()
			if _, err := g.Control.turns.join("x"); err == nil {
				t.Error("other work could begin before ferrybox knew what is there")
			}
			if list := g.Activity(); len(list) != 1 || list[0].State != activity.Running {
				t.Errorf("%+v", list)
			}
			c.then(g)
			j = g.over(j, ColimaInterrupted)
			if !strings.HasPrefix(j.Error, "ferrybox ended in the middle of it. ") || !strings.Contains(j.Error, c.says) {
				t.Errorf("%q", j.Error)
			}
			sameLines(t, "missing", g.one().Missing, c.missing)
			ran, asks := g.did()
			sameLines(t, "programs", ran, nil)
			sameLines(t, "Docker", asks, nil)
			if told := g.told(); len(told) != 1 || !strings.HasPrefix(told[0], "ferrybox ended while Colima is being restarted") {
				t.Errorf("told %q", told)
			}
			// The user has the rest done.
			g.mu.Lock()
			g.onStop, g.onStart, g.noDocker = nil, nil, false
			g.mu.Unlock()
			g.ask("POST", "/default/start", "{}", 202, &j)
			g.over(j, ColimaDone)
			if g.statusOf("web") != "running" || g.statusOf("db") != "running" {
				t.Error("not all is back")
			}
		})
	}
	// The machine goes off after it was looked at, and before Docker is asked.
	t.Run("between the two looks", func(t *testing.T) {
		g := newColimaRig(t)
		g.quit()
		r := g.newJob(g.profiles()[0], ColimaRestart, "", []string{StepStop, StepStart}, []ColimaContainer{{ID: id64(1), Name: "web"}})
		r.Stopping, r.Steps[0].State, r.Containers[0].State = true, stepRunning, BoxStopped
		if err := g.save(r); err != nil {
			t.Fatal(err)
		}
		var looks atomic.Int32
		run := g.sys.run
		g.sys.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			out, err := run(ctx, name, args...)
			if name == "ps" && looks.Add(1) == 1 {
				g.off()
			}
			return out, err
		}
		g.boot()
		if j := g.over(r.ColimaJob, ColimaInterrupted); !strings.Contains(j.Error, "The virtual machine is off. Start it to have web run again") || looks.Load() != 1 {
			t.Errorf("%q after %d looks", j.Error, looks.Load())
		}
	})
	t.Run("it stays without Docker", func(t *testing.T) {
		g := newColimaRig(t)
		g.quit()
		r := g.newJob(g.profiles()[0], ColimaRestart, "", []string{StepStop, StepStart}, []ColimaContainer{{ID: id64(1), Name: "web"}})
		r.Stopping = true
		if err := g.save(r); err != nil {
			t.Fatal(err)
		}
		g.serve(false)
		g.boot()
		if j := g.over(r.ColimaJob, ColimaInterrupted); !strings.Contains(j.Error, "The virtual machine runs, but Docker does not answer here") {
			t.Errorf("%q", j.Error)
		}
	})
	t.Run("before anything stopped", func(t *testing.T) {
		g := newColimaRig(t)
		g.quit()
		r := g.newJob(g.profiles()[0], ColimaRestart, "", []string{StepLook, StepStop}, []ColimaContainer{{ID: id64(1), Name: "web"}})
		if err := g.save(r); err != nil {
			t.Fatal(err)
		}
		g.boot()
		if j := g.over(r.ColimaJob, ColimaInterrupted); !strings.Contains(j.Error, "Nothing was stopped") || len(g.one().Missing) > 0 {
			t.Errorf("%q", j.Error)
		}
	})
	t.Run("a file that is not whole", func(t *testing.T) {
		g := newColimaRig(t)
		g.quit()
		dir := filepath.Join(g.home, "box/docker/colima")
		os.MkdirAll(dir, 0o700)
		if err := os.WriteFile(filepath.Join(dir, "colima.json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		g.boot()
		g.over(g.agreed("restart", "{}"), ColimaDone)
	})
}

func TestColimaNotHere(t *testing.T) {
	g := newColimaRig(t)
	for name, change := range map[string]func(){
		"linux":       func() { g.sys.goos = "linux" },
		"a container": func() { g.sys.goos, g.sys.contained = "darwin", func() bool { return true } },
		"no colima":   func() { g.sys.contained = func() bool { return false }; os.Remove(filepath.Join(g.home, "bin/colima")) },
	} {
		change()
		var l ColimaList
		if g.ask("GET", "", "", 200, &l); l.Supported || l.Why == "" {
			t.Errorf("%s: %+v", name, l)
		}
		g.refused("POST", "/default/restart", "{}", 409, "not_supported")
		g.sys.goos = "darwin"
	}
	if ran, _ := g.did(); len(ran) > 0 {
		t.Errorf("ran %q", ran)
	}
}

// Containers that use another's network go after it.
func TestColimaOrder(t *testing.T) {
	box := func(n int, name, network string) colimaBox {
		b := colimaBox{ID: id64(n), Name: "/" + name}
		b.HostConfig.NetworkMode = network
		return b
	}
	var got []string
	for _, c := range colimaOrder([]colimaBox{box(1, "app", "container:"+id64(2)), box(2, "vpn", "bridge"), box(3, "sidecar", "container:app")}) {
		got = append(got, c.Name)
	}
	sameLines(t, "order", got, []string{"vpn", "app", "sidecar"})
}
