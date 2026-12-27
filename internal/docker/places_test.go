package docker

import (
	"context"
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
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/history/historytest"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// fakeSSHDir has the test program behave as ssh: see fakeSSH.
const fakeSSHDir = "FERRYBOX_TEST_FAKE_SSH"

func TestMain(m *testing.M) {
	if dir := os.Getenv(fakeSSHDir); dir != "" && slices.Contains(os.Args, "-T") || dir != "" && slices.Contains(os.Args, "-G") {
		os.Exit(fakeSSH(dir, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeSSH is an ssh whose servers are folders in dir: "says" is what ssh ends
// with (it gets in when there is none), "look" what the look script writes,
// and "sock" the socket that a connection leads to.
func fakeSSH(dir string, args []string) int {
	at := slices.Index(args, "--")
	host := filepath.Join(dir, args[at+1])
	read := func(name string) string { b, _ := os.ReadFile(filepath.Join(host, name)); return string(b) }
	if slices.Contains(args[:at], "-G") {
		fmt.Println("host x\nforkafterauthentication no")
		return 0
	}
	if says := read("says"); says != "" {
		fmt.Fprintln(os.Stderr, says)
		return 255
	}
	if len(args) > at+2 {
		line := args[at+2]
		script, err := remotesh.Decode(line[strings.LastIndexByte(line, ' ')+1:])
		f, _ := os.OpenFile(filepath.Join(host, "ran"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		fmt.Fprintf(f, "%s\n", strings.SplitN(script, "\n", 2)[0])
		f.Close()
		switch {
		case err != nil:
			return 2
		case strings.HasPrefix(script, "df -Pk "):
			fmt.Println("Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 1000 400 600 40% /")
		default:
			fmt.Println("Welcome to the server\n" + read("look"))
		}
		return 0
	}
	i := slices.Index(args, "-L")
	local, _, _ := strings.Cut(args[i+1], ":")
	ln, err := net.Listen("unix", local)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 255
	}
	fmt.Fprintln(os.Stderr, "Authenticated to server ([192.0.2.1]:22) using \"publickey\".")
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				far, err := net.Dial("unix", read("sock"))
				if err != nil {
					return
				}
				defer far.Close()
				go func() { io.Copy(far, c); far.Close() }()
				io.Copy(c, far)
			}()
		}
	}()
	for end := time.Now().Add(3 * time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if says := read("says"); says != "" {
			os.Remove(local)
			fmt.Fprintln(os.Stderr, says)
			return 255
		}
	}
	return 255
}

const lookFine = "ferrybox-look\nsocket=/var/run/docker.sock\nuse=yes\nclient=yes\nuser=ana\n"

// placesRig is Places with an ssh that goes nowhere.
type placesRig struct {
	*Places
	t         *testing.T
	ws, ssh   string
	db        *db.DB
	page, cli http.Handler
	history   *historytest.Log
	posts     chan notify.Event
	net       chan string // of size 1: this computer's network
	stopped   func()
}

func newPlacesRig(t *testing.T) *placesRig {
	t.Helper()
	old := []time.Duration{tunnelLeastPause, tunnelMostPause}
	tunnelLeastPause, tunnelMostPause = 50*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { tunnelLeastPause, tunnelMostPause = old[0], old[1] })
	// A socket's path may not be long.
	ws, err := os.MkdirTemp("", "fbp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(ws) })
	reg := db.NewRegistry()
	for _, r := range append([]func(*db.Registry){RegisterPlacesMigrations}, placeMigrations...) {
		r(reg)
	}
	d, err := db.OpenFile(context.Background(), filepath.Join(ws, "main.db"), reg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	g := &placesRig{t: t, ws: ws, ssh: filepath.Join(ws, "ssh"), db: d, net: make(chan string, 1)}
	g.net <- "a"
	t.Setenv(fakeSSHDir, g.ssh)
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(ws, "none.sock"))
	t.Setenv("COLIMA_HOME", filepath.Join(ws, "none"))
	g.start()
	t.Cleanup(func() { g.stopped() })
	return g
}

// start is ferrybox starting, also again.
func (g *placesRig) start() {
	g.t.Helper()
	exe, err := os.Executable()
	if err != nil {
		g.t.Fatal(err)
	}
	g.history, g.posts = &historytest.Log{}, make(chan notify.Event, 100)
	g.Places = &Places{SSH: exe, With: WithCompose, History: g.history, Known: func(h string) bool { return h != "typo" },
		Network: func() string { s := <-g.net; g.net <- s; return s },
		Notify:  notify.PostFunc(func(_ context.Context, e notify.Event) error { g.posts <- e; return nil })}
	stop, err := g.Places.Start(context.Background(), realHost{ctlHost{dir: g.ws, closing: make(chan struct{}), log: io.Discard}, g.db})
	if err != nil {
		g.t.Fatal(err)
	}
	g.stopped = func() {
		g.stopped = func() {}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := stop(ctx); err != nil {
			g.t.Errorf("stop: %v", err)
		}
	}
	g.page = api.NewHandler(ctlBackend{}, g.Routes()...)
	g.cli = g.page
}

// server makes a server whose Docker is h; nil has none.
func (g *placesRig) server(name string, h http.Handler) {
	g.t.Helper()
	if h != nil {
		sock := filepath.Join(g.ws, name+".sock")
		serveSocket(g.t, sock, h)
		g.set(name, "sock", sock)
	}
	g.set(name, "look", lookFine)
}

func (g *placesRig) set(host, file, text string) {
	g.t.Helper()
	dir := filepath.Join(g.ssh, host)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		g.t.Fatal(err)
	}
	if text == "" {
		os.Remove(filepath.Join(dir, file))
		return
	}
	if err := os.WriteFile(filepath.Join(dir, file+".new"), []byte(text), 0o600); err != nil {
		g.t.Fatal(err)
	}
	os.Rename(filepath.Join(dir, file+".new"), filepath.Join(dir, file))
}

func (g *placesRig) ask(method, path, body string, want int, out any) string {
	g.t.Helper()
	w := httptest.NewRecorder()
	g.page.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	if w.Code != want {
		g.t.Fatalf("%s %s: %d %s, want %d", method, path, w.Code, w.Body, want)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			g.t.Fatal(err)
		}
	}
	return w.Body.String()
}

func (g *placesRig) add(host string) Place {
	g.t.Helper()
	var p Place
	g.ask("POST", "/v1/docker/places", `{"host":"`+host+`"}`, 201, &p)
	return p
}

// until waits for the state of a place.
func (g *placesRig) until(at, what string, ok func(Status) bool) Status {
	g.t.Helper()
	var st Status
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
		if g.ask("GET", "/v1/docker?at="+at, "", 200, &st); ok(st) {
			return st
		}
	}
	g.t.Fatalf("%s: never %s: %+v", at, what, st)
	return st
}

func (g *placesRig) procs() []int {
	g.t.Helper()
	list, err := g.store.procs(context.Background())
	if err != nil {
		g.t.Fatal(err)
	}
	var out []int
	for _, p := range list {
		out = append(out, p.PID)
	}
	return out
}

func engineWith(names ...string) *fakeEngine {
	f := newFakeEngine()
	for i, n := range names {
		f.boxes = append(f.boxes, &fakeBox{ID: id64(i + 1), Name: n, State: "running", Status: "Up 1 hour", CPU: 1e9, Usage: 50 << 20})
	}
	return f
}

func TestPlacesAddErrors(t *testing.T) {
	g := newPlacesRig(t)
	old := http.NewServeMux()
	old.HandleFunc("/_ping", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Api-Version", "1.41")
		io.WriteString(w, "OK")
	})
	g.server("old", old)
	g.server("silent", nil)
	g.server("typo", nil)
	look := func(host, socket, use, client string) {
		g.set(host, "look", "ferrybox-look\nsocket="+socket+"\nuse="+use+"\nclient="+client+"\nuser=ana\n")
	}
	look("bare", "", "no", "no")
	look("off", "", "no", "yes")
	look("closed", "/var/run/docker.sock", "no", "yes")
	g.set("blocked", "look", strings.Replace(lookFine, "user=", "answers=yes\nuser=", 1))
	g.set("asks", "says", "ana@asks: Permission denied (publickey,password).")
	g.set("nokey", "says", "ana@nokey: Permission denied (publickey).")
	g.set("new", "says", "No ED25519 host key is known for new and you have requested strict checking.\nHost key verification failed.")
	g.set("gone", "says", "ssh: connect to host gone port 22: Connection refused")
	for _, c := range []struct{ host, code, say string }{
		{"typo", "ssh", "ssh settings"},
		{"asks", "needs_password", "password"},
		{"nokey", "ssh", "did not accept your key"},
		{"new", "host_key", "compare the key"},
		{"gone", "ssh", "Connection refused"},
		{"bare", "no_docker", "no Docker on bare"},
		{"off", "no_docker", "does not run"},
		{"silent", "no_docker", "does not answer"},
		{"closed", "no_permission", "sudo usermod -aG docker ana"},
		{"old", "old_docker", "1.44"},
		{"blocked", "ssh", "AllowStreamLocalForwarding"},
	} {
		var no Refusal
		g.ask("POST", "/v1/docker/places", `{"host":"`+c.host+`"}`, 422, &no)
		if no.Code != c.code || !strings.Contains(no.Error, c.say) {
			t.Errorf("%s: %+v, want %s with %q", c.host, no, c.code, c.say)
		}
	}
	g.ask("POST", "/v1/docker/places", `{"host":"-oProxyCommand=x"}`, 400, nil)
	// Nothing is left of them.
	if s := g.Servers(); len(s) != 0 {
		t.Errorf("servers: %v", s)
	}
	if p := g.procs(); len(p) != 0 {
		t.Errorf("ssh runs: %v", p)
	}
	if files, _ := filepath.Glob(filepath.Join(g.ws, "docker", "*.db")); len(files) != 0 {
		t.Errorf("files: %v", files)
	}
}

func TestPlaces(t *testing.T) {
	g := newPlacesRig(t)
	a, b := engineWith("web", "one"), engineWith("web", "db")
	b.boxes[1].State, b.boxes[1].Status = "exited", "Exited (0) 1 hour ago"
	g.server("alpha", a)
	g.server("beta", b)
	p := g.add("alpha")
	if p.At != "alpha" || p.Kind != KindServer || p.Status.Health != Healthy || p.Status.Kind != KindServer || p.Status.Provider != ProviderServer || p.Containers.Running != 2 {
		t.Fatalf("%+v", p)
	}
	g.add("beta")
	var no Refusal
	if g.ask("POST", "/v1/docker/places", `{"host":"beta"}`, 409, &no); no.Code != "exists" {
		t.Errorf("%+v", no)
	}
	var list PlaceList
	g.ask("GET", "/v1/docker/places", "", 200, &list)
	if len(list.Places) != 3 || list.Places[0].At != "" || list.Places[0].Kind != KindLocal || list.Places[1].At != "alpha" || list.Places[2].Containers != (PlaceCount{1, 1, 0}) {
		t.Errorf("%+v", list)
	}

	// Each place has its own.
	names := func(at string) string {
		var l Containers
		g.ask("GET", "/v1/docker/containers?at="+at, "", 200, &l)
		var out []string
		for _, c := range l.Containers {
			out = append(out, c.Name)
		}
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	if a, b, here := names("alpha"), names("beta"), names(""); a != "one web" || b != "db web" || here != "" {
		t.Errorf("%q %q %q", a, b, here)
	}
	if g.ask("GET", "/v1/docker/containers?at=gamma", "", 404, &no); no.Code != "no_place" {
		t.Errorf("%+v", no)
	}
	// Every route is there for a server, but for Colima's.
	for _, r := range routesOf(g.Local()) {
		if strings.Contains(r.Pattern, " /v1/docker/colima") {
			continue
		}
		if g.servers["alpha"].routes[r.Pattern] == nil {
			t.Errorf("no %s for a server", r.Pattern)
		}
	}
	if g.ask("GET", "/v1/docker/colima?at=alpha", "", 409, &no); no.Code != "not_supported" {
		t.Errorf("%+v", no)
	}
	g.ask("PUT", "/v1/docker/alerts/settings?at=alpha", `{"kinds":{"oom":false}}`, 200, nil)
	type settings struct{ Kinds map[string]bool }
	for at, want := range map[string]bool{"alpha": false, "beta": true, "": true} {
		var set settings
		if g.ask("GET", "/v1/docker/alerts/settings?at="+at, "", 200, &set); set.Kinds["oom"] != want {
			t.Errorf("%q: %+v", at, set)
		}
	}
	// A server has no Colima, and its rules none that repairs it.
	var rules RuleList
	g.ask("GET", "/v1/docker/rules?at=alpha", "", 200, &rules)
	for _, r := range rules.Rules {
		if r.On || r.Kind == "repair" {
			t.Errorf("rule %+v", r)
		}
	}
	// What is written about a server names it, and leads there.
	g.history.Events()
	g.At("alpha").Control.History.Record(history.Event{Kind: history.Docker, Text: "Stopped web", Link: "/docker/containers/web"})
	last := g.history.Events()[0]
	if last.Text != "Stopped web on alpha" || last.Link != "/docker/containers/web?at=alpha" {
		t.Errorf("%+v", last)
	}

	// ferrybox starts again: both are back, with the socket that was found.
	pids := g.procs()
	if len(pids) != 2 {
		t.Fatalf("ssh: %v", pids)
	}
	g.stopped()
	if left := g.procs(); len(left) != 0 {
		t.Errorf("left: %v", left)
	}
	if socks, _ := filepath.Glob(filepath.Join(g.ws, "docker", "s", "*")); len(socks) != 0 {
		t.Errorf("sockets: %v", socks)
	}
	g.start()
	for _, at := range []string{"alpha", "beta"} {
		g.until(at, "healthy", func(s Status) bool { return s.Health == Healthy })
	}
	var set settings
	if g.ask("GET", "/v1/docker/alerts/settings?at=alpha", "", 200, &set); set.Kinds["oom"] {
		t.Error("alpha's settings are gone")
	}

	// Removed: the page confirms, and nothing is asked of the server.
	alpha := g.At("alpha")
	file := g.servers["alpha"].file
	ask, err := g.Remove(short(t), "alpha", true, "", "in the dashboard")
	if err != nil || ask == nil || ask.Code != "confirm_needed" || ask.Confirm == "" || !strings.Contains(ask.Error, "alpha") || ask.Place.At != "alpha" {
		t.Fatalf("%+v %v", ask, err)
	}
	if _, err := g.Remove(short(t), "beta", true, ask.Confirm, ""); err == nil {
		t.Error("alpha's token removed beta")
	}
	if ask, err = g.Remove(short(t), "alpha", true, "", ""); err != nil {
		t.Fatal(err)
	}
	if ask, err = g.Remove(short(t), "alpha", true, ask.Confirm, "in the dashboard"); err != nil || ask != nil {
		t.Fatalf("%+v %v", ask, err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("its history is still there: %v", err)
	}
	if len(g.procs()) != 1 || alpha.Service.Socket() == "" {
		t.Errorf("ssh: %v", g.procs())
	}
	g.ask("GET", "/v1/docker?at=alpha", "", 404, nil)
	g.ask("DELETE", "/v1/docker/places/alpha", "", 404, nil)
	g.ask("DELETE", "/v1/docker/places/beta", "", 204, nil) // the CLI has asked already
	if len(a.writes)+len(b.writes) != 0 {
		t.Errorf("the servers were changed: %v %v", a.writes, b.writes)
	}
	if len(g.procs()) != 0 {
		t.Errorf("ssh: %v", g.procs())
	}
}

func TestPlaceLostAndBack(t *testing.T) {
	g := newPlacesRig(t)
	g.server("alpha", engineWith("web"))
	g.add("alpha")
	first := g.procs()
	// It breaks once: ssh is back before anybody is told.
	g.servers["alpha"].server.tunnel.kick()
	for end := time.Now().Add(10 * time.Second); slices.Equal(g.procs(), first) || len(g.procs()) != 1; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("no new ssh: %v", g.procs())
		}
	}
	g.until("alpha", "healthy", func(s Status) bool { return s.Health == Healthy })

	g.set("alpha", "says", "ssh: connect to host alpha port 22: Operation timed out")
	st := g.until("alpha", "unreachable", func(s Status) bool { return s.Health == Unreachable })
	if !strings.Contains(st.Why, "alpha") || len(st.Evidence) == 0 || st.Evidence[0].OK {
		t.Errorf("%+v", st)
	}
	var l Containers
	if g.ask("GET", "/v1/docker/containers?at=alpha", "", 200, &l); len(l.Containers) != 1 || l.Health != Unreachable {
		t.Errorf("the last list is gone: %+v", l)
	}
	if adv := AdviseFor("alpha", st); strings.Contains(adv.Affected+adv.Next, "this computer") || !strings.Contains(adv.Next, "--on alpha") {
		t.Errorf("%+v", adv)
	}
	g.set("alpha", "says", "")
	g.until("alpha", "back", func(s Status) bool { return s.Health == Healthy })

	// Docker there stops, while ssh gets in.
	g.set("alpha", "sock", filepath.Join(g.ws, "nothing"))
	g.set("alpha", "look", "ferrybox-look\nsocket=\nuse=no\nclient=yes\nuser=ana\n")
	g.servers["alpha"].server.tunnel.kick() // the old connections break
	g.until("alpha", "stopped", func(s Status) bool { return s.Health == Stopped })
	g.set("alpha", "sock", filepath.Join(g.ws, "alpha.sock"))
	g.until("alpha", "back again", func(s Status) bool { return s.Health == Healthy })
}

// TestPlacesLeftOver is a ferrybox that was killed: its ssh does not stay.
// A server far away gets more time and more questions at once, and events
// alone do not make a list that was never read.
func TestFarAway(t *testing.T) {
	here, far := &Service{}, &Service{server: &server{}}
	if here.allow(time.Second) != time.Second || far.allow(time.Second) <= time.Second {
		t.Errorf("allowed: %s here, %s far away", here.allow(time.Second), far.allow(time.Second))
	}
	for s, want := range map[*Service]int32{here: atOnce, far: atOnceFar} {
		var now, most atomic.Int32
		s.each(30, func(int) {
			n := now.Add(1)
			for old := most.Load(); n > old && !most.CompareAndSwap(old, n); old = most.Load() {
			}
			time.Sleep(5 * time.Millisecond)
			now.Add(-1)
		})
		if most.Load() > want || most.Load() < want/2 {
			t.Errorf("%d at once, want %d", most.Load(), want)
		}
	}
	far.following, far.client = 1, &Client{}
	far.status.Health = Healthy
	if far.current(time.Now()); !far.listAt.IsZero() || far.Containers().Health != Checking {
		t.Error("a list that was never read counts as read")
	}
}

// A server's total is only told with every container in it.
func TestServerSum(t *testing.T) {
	at := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	reg := db.NewRegistry()
	RegisterMigrations(reg)
	d, err := db.OpenFile(t.Context(), filepath.Join(t.TempDir(), "a.db"), reg)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	made := func(mem int64) *box {
		b := &box{}
		b.c.State = StateRunning
		if mem > 0 {
			b.usage = &Usage{Memory: mem}
		}
		return b
	}
	a, b := made(100), made(0)
	s := &Service{server: &server{}, client: &Client{}, about: Machine{CPUs: 2}, boxes: map[string]*box{"a": a, "b": b}, store: newStore(d.DB, func() time.Time { return at })}
	look := func(after time.Duration, want int64) {
		t.Helper()
		s.status.Machine = nil
		s.serverMachine(at.Add(after))
		got := int64(-1)
		if m := s.status.Machine; m != nil {
			got = m.MemoryUsed
		}
		if got != want {
			t.Errorf("after %s: %d, want %d", after, got, want)
		}
	}
	look(0, -1) // no list yet
	s.listAt = at
	look(0, -1)
	look(time.Minute, -1)
	b.usage = &Usage{Memory: 50}
	look(2*time.Minute, 150)
	b.usage = nil
	look(3*time.Minute, -1)
	look(8*time.Minute, 100) // it cannot be measured
	b.c.State = StateRestarting
	look(9*time.Minute, 100)
}

// Until the first list of a server is read, nobody says that none runs there.
func TestPlacesFirstList(t *testing.T) {
	g := newPlacesRig(t)
	f, held := engineWith("web", "db"), make(chan struct{})
	g.server("far", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/containers/json") {
			select {
			case <-held:
			case <-r.Context().Done():
				return
			}
		}
		f.ServeHTTP(w, r)
	}))
	if p := g.add("far"); p.Status.Health != Checking || p.Containers.Running != 0 {
		t.Errorf("added: %+v", p)
	}
	var l Containers
	if g.ask("GET", "/v1/docker/containers?at=far", "", 200, &l); l.Health != Checking {
		t.Errorf("list: %+v", l)
	}
	close(held)
	for end := time.Now().Add(20 * time.Second); l.Health != Healthy && time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
		g.ask("GET", "/v1/docker/containers?at=far", "", 200, &l)
	}
	if l.Health != Healthy || len(l.Containers) != 2 {
		t.Errorf("list: %+v", l)
	}
}

func TestPlacesLeftOver(t *testing.T) {
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("no ps")
	}
	g := newPlacesRig(t)
	g.server("alpha", engineWith("web"))
	g.stopped()
	tn := newTunnel("alpha", filepath.Join(g.ws, "left.sock"), "/var/run/docker.sock", g.tool(), slog.New(slog.DiscardHandler))
	cmd := exec.Command(tn.ssh.program(), tn.arguments(short(t))...)
	cmd.Env = os.Environ()
	setLeftOver(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	over := make(chan struct{})
	go func() { cmd.Wait(); close(over) }()
	t.Cleanup(func() { cmd.Process.Kill(); <-over })
	if err := g.store.started(context.Background(), cmd.Process.Pid, "alpha", strings.Join(cmd.Args, " ")); err != nil {
		t.Fatal(err)
	}
	g.start()
	select {
	case <-over:
	case <-time.After(10 * time.Second):
		t.Error("it still runs")
	}
	if p := g.procs(); len(p) != 0 {
		t.Errorf("noted: %v", p)
	}
}

func TestServerRounds(t *testing.T) {
	at := time.Date(2026, 6, 1, 12, 0, 5, 0, time.UTC)
	s := &Service{server: &server{host: "alpha"}, hurry: make(chan struct{}, 1), Now: func() time.Time { return at }}
	if d := s.untilNext(at); d <= slotLength || d > slowRound+slotLength {
		t.Errorf("nobody looks: %s", d)
	}
	s.Asked()
	if d := s.untilNext(at); d > slotLength || len(s.hurry) != 1 {
		t.Errorf("somebody looks: %s", d)
	}
	<-s.hurry
	at = at.Add(50 * time.Second)
	if s.Asked(); len(s.hurry) != 0 {
		t.Error("it was watched already")
	}
	at = at.Add(61 * time.Second)
	if !s.slow(at) {
		t.Error("nobody has looked for a minute")
	}
	// The slow rounds all fall into the same second of each minute.
	for range 3 {
		at = at.Add(s.untilNext(at))
		if at.Second() != 55 {
			t.Errorf("a round at %s", at)
		}
		at = at.Add(300 * time.Millisecond)
	}
}

// TestSlowHistory: a chart of readings a minute apart has no holes, and the
// same height as one of readings every 10 seconds.
func TestSlowHistory(t *testing.T) {
	at := time.Date(2026, 6, 1, 12, 0, 55, 0, time.UTC)
	read := func(every time.Duration) []string {
		now := at
		s := testStore(t, func() time.Time { return now })
		var from time.Time
		for ; now.Sub(at) <= 5*time.Minute; now = now.Add(every) {
			s.addSpan("web", from, now, sample{cpu: 20, memory: 100})
			from = now
		}
		if err := s.flush(context.Background(), true); err != nil {
			t.Fatal(err)
		}
		rows, err := s.conn.Query(`SELECT minute, hex(points) FROM docker_detail ORDER BY minute`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var minute, points string
			if err := rows.Scan(&minute, &points); err != nil {
				t.Fatal(err)
			}
			out = append(out, minute+" "+points)
		}
		return out
	}
	fast, slow := read(10*time.Second), read(time.Minute)
	if len(fast) < 5 || !slices.Equal(fast, slow) {
		t.Errorf("every 10 seconds %v\nevery minute     %v", fast, slow)
	}
}

func TestServerFolder(t *testing.T) {
	for _, dir := range []string{"/", "/root", "/home", "/home/ana", "/home/ana/", "/home/ana/../ana", "/etc", "/etc/ssh", "/var/run/docker.sock", "/run/docker.sock", "/run",
		"/var", "/var/lib", "/var/lib/docker/volumes", "/usr", "/home/ana/.ssh", "/home/ana/.config", "/root/.aws/x", "/srv/x/.ssh", "/proc/1/root", "srv", "~/x", ""} {
		if got, err := serverFolder("alpha", dir); err == nil {
			t.Errorf("%q was allowed: %q", dir, got)
		} else if strings.Contains(err.Error(), "this computer") || !strings.Contains(err.Error(), "alpha") {
			t.Errorf("%q: %v", dir, err)
		}
	}
	for _, dir := range []string{"/srv/site", "/opt/shop", "/home/ana/site", "/root/site", "/var/www", "/data", "/mnt/etc"} {
		if got, err := serverFolder("alpha", dir); err != nil || got != dir {
			t.Errorf("%q: %q %v", dir, got, err)
		}
	}
}

func TestNamesPlace(t *testing.T) {
	for text, want := range map[string]bool{"Stopped web-1": false, "Stopped web on web": true, "web runs normally again": false, "Added Docker on web in the dashboard": true, "Stopped x on web-1": false} {
		if names(text, "web") != want {
			t.Errorf("%q: %v", text, !want)
		}
	}
	for in, want := range map[string]string{"/docker": "/docker?at=a", "/docker?x=1": "/docker?x=1&at=a", "/docker?at=b": "/docker?at=b", "": ""} {
		if got := atLink(in, "a"); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestParseDF(t *testing.T) {
	size, used, ok := parseDF("hello\nFilesystem 1024-blocks Used Available Capacity Mounted on\n/dev/mapper/a b 1000 400 600 40% /var\n/dev/sda1 2000 500 1500 25% /\n")
	if !ok || size != 2000<<10 || used != 500<<10 {
		t.Errorf("%d %d %v", size, used, ok)
	}
	if _, _, ok := parseDF("df: nope\n"); ok {
		t.Error("that is no answer")
	}
}
