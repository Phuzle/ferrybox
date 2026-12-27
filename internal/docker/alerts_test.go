package docker

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/notify"
)

const gb = int64(1) << 30

// alertRig is Alerts with a clock, a Docker and a kernel that the test turns.
type alertRig struct {
	*Alerts
	t       *testing.T
	db      *db.DB
	at      time.Time
	health  Health
	since   time.Time
	machine *Machine
	boxes   []Container
	posts   []notify.Event
	quiet   []string               // what only brought a row up to date
	fail    error                  // of the next posts
	kernel  func() ([]byte, error) // its log
	reads   int
	h       http.Handler
	server  *server       // nil: this computer's
	every   time.Duration // between rounds, 0 is 10 seconds
}

func newAlertRig(t *testing.T) *alertRig {
	t.Helper()
	reg := db.NewRegistry()
	RegisterMigrations(reg)
	RegisterAlertMigrations(reg)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "t.db"), reg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	g := &alertRig{t: t, db: d, at: time.Date(2026, 6, 1, 12, 0, 5, 0, time.Local), health: Healthy,
		machine: &Machine{CPUs: 4, Memory: 16 * gb, MemoryUsed: 8 * gb, Disk: 100 * gb, DiskUsed: 50 * gb}}
	g.kernel = func() ([]byte, error) { return nil, errors.New("sudo: a password is required") }
	g.since = g.at.Add(-time.Hour)
	g.start()
	return g
}

// start is ferrybox starting, also again.
func (g *alertRig) start() {
	g.t.Helper()
	s := &Service{Now: func() time.Time { return g.at }}
	s.sys = &system{run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != "ssh" || !strings.Contains(args[len(args)-1], "dmesg") {
			return nil, fmt.Errorf("%s was not expected", name)
		}
		g.reads++
		return g.kernel()
	}}
	s.init(newStore(g.db.DB, s.now), slog.New(slog.DiscardHandler))
	s.place = place{lima: "/x/colima", provider: ProviderColima}
	if s.server = g.server; g.server != nil {
		s.place = place{provider: ProviderServer}
	}
	g.Alerts = &Alerts{Engine: s, Now: func() time.Time { return g.at }}
	g.Notify = notify.PostFunc(func(_ context.Context, e notify.Event) error {
		if g.fail != nil {
			return g.fail
		}
		if e.Quiet {
			g.quiet = append(g.quiet, e.Title+": "+e.Body)
			return nil
		}
		g.posts = append(g.posts, e)
		return nil
	})
	if err := g.init(context.Background(), g.db.DB, slog.New(slog.DiscardHandler)); err != nil {
		g.t.Fatal(err)
	}
	g.h = api.NewHandler(ctlBackend{}, g.Routes()...)
	g.run(10 * time.Second) // something to compare with
}

func (g *alertRig) turn(h Health) { g.health, g.since = h, g.at }

// run lets time go by, with a round every 10 seconds, or as g.every has it.
func (g *alertRig) run(d time.Duration) {
	g.t.Helper()
	for end := g.at.Add(d); g.at.Before(end); {
		g.at = g.at.Add(cmp.Or(g.every, 10*time.Second))
		st := Status{Health: g.health, Since: g.since, Provider: g.Engine.place.provider, Machine: g.machine, At: g.at}
		s := g.Engine
		s.mu.Lock()
		s.status = st
		s.boxes = map[string]*box{}
		for _, c := range g.boxes {
			u := c.Usage
			s.boxes[c.ID] = &box{c: c, usage: u}
		}
		s.mu.Unlock()
		g.round(context.Background(), Snapshot{At: g.at, Status: st, Containers: slices.Clone(g.boxes)})
	}
}

func (g *alertRig) box(name string) *Container {
	for i := range g.boxes {
		if g.boxes[i].Name == name {
			return &g.boxes[i]
		}
	}
	g.boxes = append(g.boxes, Container{ID: id64(len(g.boxes) + 1), Name: name, State: StateRunning, Restart: "always", Since: g.at.Add(-time.Hour), Usage: &Usage{CPU: 1, Memory: gb / 10}})
	return &g.boxes[len(g.boxes)-1]
}

func (g *alertRig) drop(name string) {
	g.boxes = slices.DeleteFunc(g.boxes, func(c Container) bool { return c.Name == name })
}

// said is what was told since the last time, as "kind: title".
func (g *alertRig) said(want ...string) []notify.Event {
	g.t.Helper()
	var got []string
	for _, e := range g.posts {
		line := strings.TrimPrefix(string(e.Kind), "docker.") + ": " + e.Title
		if e.NoAlert {
			line += " (silent)"
		}
		got = append(got, line)
	}
	if !slices.Equal(got, want) {
		g.t.Fatalf("at %s told %q, want %q", g.at.Format("15:04:05"), got, want)
	}
	out := g.posts
	g.posts = nil
	return out
}

func (g *alertRig) ask(method, path, body string, want int, out any) string {
	g.t.Helper()
	w := httptest.NewRecorder()
	g.h.ServeHTTP(w, httptest.NewRequest(method, "/v1/docker/alerts"+path, strings.NewReader(body)))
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

func (g *alertRig) all() AlertList {
	g.t.Helper()
	var l AlertList
	g.ask("GET", "", "", 200, &l)
	return l
}

func (g *alertRig) page(id int64) AlertDetail {
	g.t.Helper()
	var d AlertDetail
	g.ask("GET", "/"+strconv.FormatInt(id, 10), "", 200, &d)
	return d
}

// one is the only open alert.
func (g *alertRig) one() AlertDetail {
	g.t.Helper()
	l := g.all()
	if len(l.Open) != 1 {
		g.t.Fatalf("open: %+v", l.Open)
	}
	return g.page(l.Open[0].ID)
}

func (g *alertRig) none() {
	g.t.Helper()
	if l := g.all(); len(l.Open) != 0 || l.Waiting != 0 {
		g.t.Fatalf("open: %+v, %d waiting", l.Open, l.Waiting)
	}
}

func steps(d AlertDetail) string {
	var out []string
	for _, s := range d.Steps {
		out = append(out, s.Text)
	}
	return strings.Join(out, " | ")
}

func has(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s: %q is not in %q", what, w, text)
		}
	}
}

func TestAlertConnection(t *testing.T) {
	g := newAlertRig(t)
	g.box("web")
	g.run(time.Minute)
	g.turn(Unreachable)
	g.run(20 * time.Second)
	g.said()
	g.none()
	g.run(20 * time.Second)
	e := g.said("alert: Docker can't be reached")[0]
	d := g.one()
	if e.Severity != notify.Error || e.Link != "/docker/alerts/"+strconv.FormatInt(d.ID, 10) || e.Key == "" || !d.Urgent || !d.Told || d.Fix.Do != FixRepair || !d.At.Equal(g.since) {
		t.Errorf("%+v %+v", e, d)
	}
	has(t, "steps", steps(d), "stops answering", "but Docker runs", "sends this alert")

	// It gets worse, which is no other alert.
	g.turn(Fault)
	g.run(time.Minute)
	if d := g.one(); d.Title != "Docker has stopped working" || d.Fix != nil || len(d.Todo) != 2 {
		t.Errorf("%+v", d)
	}
	g.said()

	// It answers for a moment only.
	g.turn(Healthy)
	g.run(20 * time.Second)
	g.turn(Unreachable)
	g.run(time.Minute)
	g.said()
	g.turn(Healthy)
	g.box("job").Since = g.at
	g.run(time.Minute)
	back := g.said("recovered: Docker answers again")[0]
	if back.Key != e.Key || back.Severity != notify.Success {
		t.Errorf("%+v", back)
	}
	g.none()
	d = g.page(d.ID)
	if d.Ended == nil || d.Title != "Docker could not be reached" || d.Ended.Before(g.since) {
		t.Errorf("%+v", d)
	}
	has(t, "facts", fmt.Sprint(d.Facts), "1 of the 2 containers", "Nothing was measured")

	// Turned off is no alert, and neither is one short miss.
	for _, h := range []Health{Stopped, Checking, Absent, Healthy} {
		g.turn(h)
		g.run(5 * time.Minute)
	}
	g.said()
	// A computer that slept did not wait.
	g.turn(Unreachable)
	g.run(20 * time.Second)
	g.at = g.at.Add(time.Hour)
	g.run(20 * time.Second)
	g.said()
	g.run(20 * time.Second)
	g.said("alert: Docker can't be reached")
	g.turn(Stopped)
	g.run(time.Minute)
	g.said("recovered: Docker is turned off")
}

func TestAlertLowMemory(t *testing.T) {
	g := newAlertRig(t)
	big := g.box("clickhouse")
	big.Usage = &Usage{Memory: 6 * gb}
	big.MemPeak = 5 * gb
	g.box("web")
	// It grew for two hours.
	for i := range 6 * 60 {
		at := g.at.Add(time.Duration(i-6*60) * time.Minute)
		used := 1 * gb
		if i > 4*60 {
			used += int64(i-4*60) * 5 * gb / 120
		}
		g.Engine.store.add("clickhouse", at, sample{memory: used})
		g.Engine.store.add("web", at, sample{memory: gb / 10})
		g.Engine.store.add(machineName, at, sample{memory: used + 7*gb})
	}
	if err := g.Engine.store.flush(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	g.machine.MemoryUsed = 14 * gb
	g.run(2 * time.Minute)
	g.machine.MemoryUsed = 12 * gb // a moment of air
	g.run(10 * time.Second)
	g.machine.MemoryUsed = 14 * gb
	g.run(2 * time.Minute)
	g.said()
	g.run(2 * time.Minute)
	e := g.said("alert: Memory is running low")[0]
	has(t, "body", e.Body, "2 GB of 16 GB left. clickhouse uses 6 GB and has no limit.")
	d := g.one()
	if len(d.Growing) != 1 || d.Growing[0].Container != "clickhouse" || d.Growing[0].To != 6*gb || d.Growing[0].From > 2*gb || d.Growing[0].Limit != 0 {
		t.Errorf("growing: %+v", d.Growing)
	}
	if age := g.at.Sub(d.Growing[0].Since); age < 100*time.Minute || age > 130*time.Minute {
		t.Errorf("it grows for %s", age)
	}
	if d.Chart == nil || d.Chart.Container != "" || d.Chart.Metric != "memory" || d.Chart.Level != float64(16*gb) || len(d.Chart.Values) < 100 {
		t.Errorf("chart: %+v", d.Chart)
	}
	if len(d.Todo) != 1 || d.Todo[0].Text != "Limit clickhouse to 7.5 GB" || d.Todo[0].Fix.Do != FixLimits || d.Fix.Container != "clickhouse" {
		t.Errorf("todo: %+v", d.Todo)
	}
	has(t, "steps", steps(d), "clickhouse starts to grow", "Less than 3.2 GB left")

	// A little better is not over, or only after a while.
	g.machine.MemoryUsed = 12*gb + gb/2
	g.run(10 * time.Minute)
	g.said()
	g.machine.MemoryUsed = 13 * gb
	g.run(time.Minute)
	g.machine.MemoryUsed = 12*gb + gb/2
	g.run(14 * time.Minute)
	g.said()
	g.run(2 * time.Minute)
	g.said("recovered: Docker has enough memory again")
	g.machine.MemoryUsed = 14 * gb
	g.run(4 * time.Minute)
	g.said("alert: Memory is running low")
	g.machine.MemoryUsed = 8 * gb
	g.run(3 * time.Minute)
	g.said("recovered: Docker has enough memory again")
	if d := g.page(d.ID); d.Chart == nil || d.Title != "Memory was running low" || d.Fix != nil {
		t.Errorf("%+v", d)
	}
}

func TestAlertCrashLoop(t *testing.T) {
	g := newAlertRig(t)
	c := g.box("worker")
	c.Restarts = 900 // from before ferrybox started
	g.run(time.Minute)
	one := 1
	crash := func(n int) {
		for range n {
			c := g.box("worker")
			g.event(Event{At: g.at, Action: "die", ID: c.ID, Name: "worker", Exit: &one})
			c.Restarts++
			c.State = StateRestarting
			g.run(time.Minute)
		}
	}
	crash(5)
	g.said()
	crash(1)
	e := g.said("alert: worker keeps restarting")[0]
	if e.Body != "6 restarts in 10 minutes, exit code 1." {
		t.Errorf("%q", e.Body)
	}
	crash(20)
	g.said()
	d := g.one()
	if d.Container != "worker" || d.Urgent || d.Fix.Do != FixLogs || !strings.HasPrefix(d.Body, "10 restarts") && !strings.HasPrefix(d.Body, "11 restarts") {
		t.Errorf("%+v", d)
	}
	// It runs for a while, but not for long.
	g.box("worker").State = StateRunning
	g.run(4 * time.Minute)
	crash(1)
	g.box("worker").State = StateRunning
	g.run(4 * time.Minute)
	g.said()
	g.run(2 * time.Minute)
	g.said("recovered: worker runs again")

	// The user's own restarts are none.
	for range 10 {
		c := g.box("worker")
		c.Restarts, c.Since = 0, g.at
		g.run(20 * time.Second)
	}
	g.said()
	// Again, and then it is removed.
	for range 7 {
		g.box("worker").Restarts++
		g.run(10 * time.Second)
	}
	g.said() // the same alert as before
	if again := g.one(); again.ID != d.ID || !strings.Contains(again.Body, "It happened 2 times since") {
		t.Errorf("%+v", again)
	}
	g.at = g.at.Add(sameFor)
	g.box("worker").State = StateRunning
	g.run(6 * time.Minute)
	g.none()
	for range 7 {
		g.box("worker").Restarts++
		g.run(10 * time.Second)
	}
	g.said("alert: worker keeps restarting") // a day later it is told anew
	g.drop("worker")
	g.run(2 * time.Minute)
	g.said("recovered: worker was removed")
	g.none()
}

func TestAlertHealthLogsDiskBusy(t *testing.T) {
	g := newAlertRig(t)
	g.box("minio").State = StateUnhealthy
	g.run(10 * time.Second)
	g.said("alert: minio fails its health check")
	g.box("minio").State = StateRunning
	g.run(4 * time.Minute)
	g.box("minio").State = StateUnhealthy // it was only starting
	g.run(time.Minute)
	g.said()
	g.box("minio").State = StateRunning
	g.event(Event{At: g.at, Action: "health_status: healthy", ID: "x", Name: "minio"})
	g.run(2 * time.Minute)
	g.said("recovered: minio is healthy again")

	g.box("api").LogSize = 2 * gb
	g.run(10 * time.Second)
	if e := g.said("alert: The log of api is large")[0]; e.Body != "It takes 2 GB, and has no size limit." {
		t.Errorf("%q", e.Body)
	}
	g.box("api").LogSize = 0 // could not be read
	g.run(time.Minute)
	g.box("api").LogSize = gb - 1
	g.run(time.Minute)
	g.said()
	g.box("api").LogSize = gb / 2
	g.run(time.Minute)
	g.said("recovered: The log of api is small again")

	g.machine.DiskUsed = 91 * gb
	g.run(3 * time.Minute)
	if e := g.said("alert: Docker's disk is nearly full")[0]; e.Severity != notify.Warning || !strings.HasPrefix(e.Body, "9 GB of 100 GB left") {
		t.Errorf("%+v", e)
	}
	g.machine.DiskUsed = 89 * gb
	g.run(5 * time.Minute)
	g.said()
	g.machine.DiskUsed = 80 * gb
	g.run(3 * time.Minute)
	g.said("recovered: Docker has disk space again")

	// Busy is listed, and told only when that is on.
	c := g.box("vector")
	c.CPULimit, c.MemLimit = 1, gb
	c.Usage = &Usage{CPU: 95, Memory: gb / 2}
	g.run(14 * time.Minute)
	g.none()
	g.run(3 * time.Minute)
	g.said()
	if d := g.one(); d.Kind != AlertBusy || d.Told || !strings.HasPrefix(d.Body, "It uses 95% of its CPU limit of 1 core") {
		t.Errorf("%+v", d)
	}
	g.box("vector").Usage = &Usage{CPU: 5, Memory: gb / 2}
	g.run(20 * time.Second)
	g.box("vector").Usage = &Usage{CPU: 95, Memory: gb / 2}
	g.run(10 * time.Minute)
	g.one()
	g.box("vector").Usage = &Usage{CPU: 5, Memory: gb / 2}
	g.run(9 * time.Minute)
	g.none()
	g.said()
	g.ask("PUT", "/settings", `{"kinds":{"busy":true}}`, 200, nil)
	g.box("vector").Usage = &Usage{CPU: 5, Memory: gb * 9 / 10}
	g.run(16 * time.Minute)
	if e := g.said("alert: vector is busy for long")[0]; !strings.HasPrefix(e.Body, "It uses 90% of its memory limit of 1 GB. It happened 2 times since ") {
		t.Errorf("%q", e.Body)
	}
}

// While Docker does not answer nobody knows how the containers are.
func TestAlertsPause(t *testing.T) {
	g := newAlertRig(t)
	g.box("minio").State = StateUnhealthy
	g.run(time.Minute)
	g.said("alert: minio fails its health check")
	id := g.one().ID
	g.turn(Unreachable)
	g.box("minio").State = StateRunning // as seen through the machine
	g.box("api").LogSize = 2 * gb
	g.run(20 * time.Minute)
	g.said("alert: Docker can't be reached")
	l := g.all()
	if len(l.Open) != 1 || l.Open[0].Kind != AlertConnection || l.Waiting != 1 {
		t.Errorf("%+v", l)
	}
	if d := g.page(id); !d.Waiting || d.Ended != nil {
		t.Errorf("%+v", d)
	}
	g.turn(Healthy)
	g.box("minio").State = StateUnhealthy
	g.run(time.Minute)
	g.said("alert: The log of api is large", "recovered: Docker answers again")
	has(t, "steps", steps(g.page(id)), "In the 20 minutes before, nothing was measured")
	if l := g.all(); len(l.Open) != 2 || l.Waiting != 0 {
		t.Errorf("%+v", l)
	}
	g.turn(Stopped)
	g.run(time.Minute)
	if l := g.all(); len(l.Open) != 0 || l.Waiting != 2 || len(l.Ended) != 1 || l.EndedTotal != 1 {
		t.Errorf("%+v", l)
	}
	g.said()
}

func TestAlertsRestart(t *testing.T) {
	g := newAlertRig(t)
	g.box("minio").State = StateUnhealthy
	g.box("api").LogSize = 2 * gb
	c := g.box("worker")
	for range 7 {
		c = g.box("worker")
		c.Restarts++
		g.run(10 * time.Second)
	}
	g.said("alert: minio fails its health check", "alert: The log of api is large", "alert: worker keeps restarting")
	before := g.all()
	g.start() // ferrybox starts again
	g.run(4 * time.Minute)
	g.said()
	after := g.all()
	if len(after.Open) != 3 || after.Open[0].ID != before.Open[0].ID || !after.Open[1].Told || len(after.Ended) != 0 {
		t.Errorf("%+v", after)
	}
	g.run(2 * time.Minute) // worker did not restart in the meantime
	g.said("recovered: worker runs again")
	g.box("minio").State = StateRunning
	g.box("api").LogSize = 5
	g.start()
	g.run(6 * time.Minute)
	g.said("recovered: The log of api is small again", "recovered: minio is healthy again")
	g.none()
	g.run(time.Hour)
	g.said()
}

func TestAlertQuietHours(t *testing.T) {
	g := newAlertRig(t)
	var s AlertSettings
	g.ask("GET", "/settings", "", 200, &s)
	if s.Quiet.On || !s.Quiet.Urgent || s.Kinds[AlertBusy] || !s.Kinds[AlertOOM] || len(s.Kinds) != len(AlertKinds) || s.Muted == nil {
		t.Fatalf("%+v", s)
	}
	g.ask("PUT", "/settings", `{"quiet":{"on":true}}`, 200, &s)
	if q := *s.Quiet; q != (QuietHours{On: true, From: "22:00", To: "08:00", Urgent: true}) {
		t.Fatalf("%+v", q)
	}
	g.at = time.Date(2026, 6, 1, 23, 30, 0, 0, time.Local)
	g.box("minio").State = StateUnhealthy
	g.machine.MemoryUsed = 15 * gb
	g.run(5 * time.Minute)
	g.said("alert: Memory is running low") // the urgent one
	g.machine.MemoryUsed = 5 * gb
	g.box("api").LogSize = 2 * gb
	g.run(5 * time.Minute)
	g.box("api").LogSize = 5
	g.run(time.Minute)
	g.said("recovered: Docker has enough memory again (silent)")
	g.at = time.Date(2026, 6, 2, 7, 50, 0, 0, time.Local)
	g.start() // it remembers what it has not told
	g.run(9 * time.Minute)
	g.said()
	g.run(2 * time.Minute)
	g.said("alert: minio fails its health check")

	g.ask("PUT", "/settings", `{"quiet":{"on":true,"from":"08:00","to":"10:00","urgent":false}}`, 200, nil)
	g.machine.MemoryUsed = 15 * gb
	g.run(5 * time.Minute)
	g.said()
	q := &QuietHours{On: true, From: "13:00", To: "14:00"}
	for clock, want := range map[string]bool{"12:59": false, "13:00": true, "13:59": true, "14:00": false} {
		at, _ := time.ParseInLocation("2006-01-02 15:04", "2026-06-01 "+clock, time.Local)
		if q.at(at) != want {
			t.Errorf("%s: %v", clock, !want)
		}
	}
	for _, body := range []string{`{"quiet":{"from":"9:00"}}`, `{"quiet":{"on":true,"from":"08:00","to":"08:00"}}`, `{"kinds":{"nope":true}}`, `{"other":1}`, `{"muted":[{"kind":"disk","container":"x"}]}`, `{"muted":[{"kind":"logs","container":"a b"}]}`, `[]`} {
		var no Refusal
		if g.ask("PUT", "/settings", body, 400, &no); no.Code != "bad_request" || no.Error == "" {
			t.Errorf("%s: %+v", body, no)
		}
	}
}

func TestAlertSnooze(t *testing.T) {
	g := newAlertRig(t)
	g.box("minio").State = StateUnhealthy
	g.run(10 * time.Second)
	g.said("alert: minio fails its health check")
	id := "/" + strconv.FormatInt(g.one().ID, 10)
	var a Alert
	g.ask("POST", id+"/snooze", `{"for":"1h"}`, 200, &a)
	if a.Snoozed == nil || a.Snoozed.Until == nil || !a.Snoozed.Until.Equal(g.at.Add(time.Hour)) {
		t.Fatalf("%+v", a)
	}
	g.start()
	g.run(59 * time.Minute)
	g.said()
	g.run(2 * time.Minute)
	g.said("alert: minio fails its health check")
	has(t, "steps", steps(g.one()), "no longer snoozed")
	g.ask("POST", id+"/snooze", `{"for":"tomorrow"}`, 200, &a)
	if u := a.Snoozed.Until.Local(); u.Hour() != 8 || u.Day() != g.at.Day()+1 {
		t.Errorf("tomorrow is %s", u)
	}
	g.ask("POST", id+"/wake", "", 200, &a)
	if a.Snoozed != nil {
		t.Errorf("%+v", a)
	}
	g.run(time.Minute)
	g.said() // whoever woke it knows

	// For always: this kind, for this container.
	g.ask("POST", id+"/snooze", `{"for":"always"}`, 200, &a)
	if !a.Snoozed.Always {
		t.Errorf("%+v", a)
	}
	g.box("minio").State = StateRunning
	g.run(6 * time.Minute)
	g.said("recovered: minio is healthy again (silent)")
	g.start()
	g.box("minio").State = StateUnhealthy
	g.box("other").State = StateUnhealthy
	g.run(time.Minute)
	g.said("alert: other fails its health check")
	var s AlertSettings
	g.ask("GET", "/settings", "", 200, &s)
	if len(s.Muted) != 1 || s.Muted[0] != (AlertMute{AlertHealth, "minio"}) {
		t.Errorf("%+v", s.Muted)
	}
	g.box("minio").State = StateRunning
	g.run(6 * time.Minute)
	g.said()
	g.ask("POST", id+"/snooze", `{"for":"1h"}`, 409, nil) // over
	g.ask("POST", id+"/wake", "", 200, &a)                // but it can be woken
	if g.ask("GET", "/settings", "", 200, &s); len(s.Muted) != 0 || a.Snoozed != nil {
		t.Errorf("%+v %+v", s, a)
	}

	g.turn(Unreachable)
	g.run(time.Minute)
	g.said("alert: Docker can't be reached")
	conn := "/" + strconv.FormatInt(g.one().ID, 10)
	for _, body := range []string{`{"for":"always"}`, `{"for":"soon"}`, `{"for":"5s"}`, `{"for":"-1h"}`, `{"for":"99d"}`, `{}`, `{"until":"1h"}`} {
		g.ask("POST", conn+"/snooze", body, 400, nil)
	}
	g.ask("POST", "/999/snooze", `{"for":"1h"}`, 404, nil)
	g.ask("GET", "/nope", "", 404, nil)
	g.ask("GET", "?ended=x", "", 400, nil)
}

// What could not be told is told with the next round.
func TestAlertPostFails(t *testing.T) {
	g := newAlertRig(t)
	g.fail = errors.New("not now")
	g.box("minio").State = StateUnhealthy
	g.run(20 * time.Second)
	if g.one().Told {
		t.Error("nobody was told")
	}
	g.fail = nil
	g.run(20 * time.Second)
	g.said("alert: minio fails its health check")
	if s := steps(g.one()); strings.Count(s, "sends this alert") != 1 {
		t.Error(s)
	}
}

// Tests start containers that fail on purpose, and are gone in a moment:
// that is in the list, and nobody is told.
func TestAlertsOfTests(t *testing.T) {
	g := newAlertRig(t)
	c := g.box("test-minio")
	c.State, c.Temporary = StateUnhealthy, true
	g.run(20 * time.Second)
	g.said()
	if a := g.one(); a.Told || a.Container != "test-minio" {
		t.Errorf("%+v", a.Alert)
	}
	g.drop("test-minio")
	g.run(2 * time.Minute)
	g.none()
	g.said()

	// One for memory, whose container the next round does not have any more.
	g.event(Event{At: g.at, Action: "oom", ID: id64(9), Name: "quick"})
	g.Alerts.kernel(context.Background(), g.at.Add(3*time.Second))
	if a := g.one(); a.Told || a.Container != "quick" {
		t.Errorf("%+v", a.Alert)
	}
	g.run(20 * time.Minute)
	g.none()
	g.said()
}

func TestAlertsKept(t *testing.T) {
	g := newAlertRig(t)
	tx, err := g.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := range mostAlerts + 20 {
		at := g.at.Add(time.Duration(i) * -time.Minute).UnixMilli()
		if _, err := tx.Exec(`INSERT INTO docker_alerts (kind, object, tone, urgent, title, body, at, ended, told, pending, snoozed, more) VALUES ('logs', 'x', 'warn', 0, 'T', 'B', ?, ?, 0, 0, 0, '{}')`, at, at); err != nil {
			t.Fatal(err)
		}
	}
	old := g.at.Add(-2 * keepAlerts).UnixMilli()
	if _, err := tx.Exec(`UPDATE docker_alerts SET at = ?, ended = ? WHERE id < 50`, old, old); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	g.box("minio").State = StateUnhealthy
	g.run(20 * time.Second)
	g.drop("minio")
	g.run(2 * time.Minute)
	if l := g.all(); l.EndedTotal != mostAlerts+20-49+1 || len(l.Ended) != endedShown || l.Ended[0].Title != "minio failed its health check" {
		t.Errorf("%d are kept, %d shown, %+v", l.EndedTotal, len(l.Ended), l.Ended[0])
	}
}

// The hooks hand over and never wait, and the worker ends with the daemon.
func TestAlertsService(t *testing.T) {
	g := newAlertRig(t)
	x := &Alerts{Engine: &Service{}}
	var mu sync.Mutex
	var told []string
	x.Notify = notify.PostFunc(func(_ context.Context, e notify.Event) error {
		mu.Lock()
		defer mu.Unlock()
		told = append(told, e.Title)
		return nil
	})
	x.Engine.sys = &system{contained: func() bool { return true }}
	x.Engine.init(newStore(g.db.DB, x.Engine.now), slog.New(slog.DiscardHandler))
	stop, err := x.Start(context.Background(), realHost{ctlHost{dir: t.TempDir(), log: io.Discard}, g.db})
	if err != nil {
		t.Fatal(err)
	}
	var _ daemon.Service = x
	snap := func(at time.Time) Snapshot {
		return Snapshot{At: at, Status: Status{Health: Healthy}, Containers: []Container{{ID: "1", Name: "a", State: StateUnhealthy}}}
	}
	start := time.Now()
	for i := range 2000 {
		x.heardEvent(Event{At: start, Action: "start", ID: "1", Name: "a"})
		x.heardRound(snap(start.Add(time.Duration(i) * time.Millisecond)))
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("the collector waited %s", d)
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		x.heardRound(snap(time.Now()))
		mu.Lock()
		n := len(told)
		mu.Unlock()
		if n > 0 {
			break
		}
	}
	if err := stop(short(t)); err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 {
		t.Errorf("told %q", told)
	}
}

// Lines as the kernel of Colima's machine writes them, with IDs made up.
func TestParseKillsColima(t *testing.T) {
	id := id64(7)
	uptime, kills := parseKills("334021.14 2221674.45\n" +
		"[290963.132221] oom-kill:constraint=CONSTRAINT_MEMCG,nodemask=(null),cpuset=" + id + ",mems_allowed=0,oom_memcg=/docker/" + id + ",task_memcg=/docker/" + id + ",task=sh,pid=2389711,uid=0\n" +
		"[290963.132230] Memory cgroup out of memory: Killed process 2389711 (sh) total-vm:12212kB, anon-rss:7040kB, file-rss:1920kB, shmem-rss:0kB, UID:0 pgtables:68kB oom_score_adj:0\n")
	if uptime != 334021.14 || len(kills) != 1 {
		t.Fatalf("%v %+v", uptime, kills)
	}
	if k := kills[0]; k.process != "sh" || k.pid != 2389711 || k.container != id || !k.own || k.memory != 8960<<10 {
		t.Errorf("%+v", k)
	}
}
