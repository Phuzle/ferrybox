package docker

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// openOf is the open alert of a kind about a container; "" is Docker.
func (g *alertRig) openOf(kind, container string) AlertDetail {
	g.t.Helper()
	for _, a := range g.all().Open {
		if a.Kind == kind && a.Container == container {
			return g.page(a.ID)
		}
	}
	g.t.Fatalf("no open alert %s of %q: %+v", kind, container, g.all().Open)
	return AlertDetail{}
}

// While Docker has too little memory, one alert speaks for all containers.
func TestAlertsWhileMemoryIsLow(t *testing.T) {
	g := newAlertRig(t)
	names := []string{"db", "queue", "search", "shop", "web"}
	for _, n := range names {
		g.box(n)
	}
	g.machine.MemoryUsed = 15 * gb
	g.run(4 * time.Minute)
	g.said("alert: Memory is running low")
	for _, n := range names[:3] {
		g.event(Event{At: g.at, Action: "oom", ID: g.box(n).ID, Name: n})
		g.die(n, 137)
	}
	g.at = g.at.Add(3 * time.Second)
	g.readKernel()
	g.die("shop", 137) // killed, and Docker does not say why
	g.at = g.at.Add(3 * time.Second)
	g.readKernel()
	g.box("web").State = StateUnhealthy
	g.run(time.Minute)
	g.said()
	if l := g.all(); len(l.Open) != 6 {
		t.Errorf("%d are in the list", len(l.Open))
	}
	low := g.openOf(AlertLowMemory, "")
	has(t, "body", low.Body, "Meanwhile, 5 containers ran out of memory, were killed or failed their health check: db, queue, search and 2 more.")
	if d := g.openOf(AlertOOM, "db"); d.Told || !strings.Contains(steps(d), "another one that is open speaks for it") {
		t.Errorf("%+v", d)
	}
	// It is still so after a start, and something else is told as ever.
	g.start()
	g.box("api").LogSize = 2 * gb
	g.run(time.Minute)
	g.said("alert: The log of api is large")

	// With memory again, what runs is well. What is still down or fails is
	// told.
	g.box("db").State, g.box("queue").State = StateRunning, StateRunning
	g.machine.MemoryUsed = 6 * gb
	g.run(3 * time.Minute)
	e := g.said("alert: search ran out of memory", "alert: shop was killed", "alert: web fails its health check", "recovered: Docker has enough memory again")
	has(t, "body", e[3].Body, "It lasted", "5 containers")
	// Whose beginning was not told, of that the end is not either.
	g.run(10 * time.Minute)
	g.said()
	if d := g.all(); slices.ContainsFunc(d.Open, func(a Alert) bool { return a.Container == "queue" }) {
		t.Errorf("%+v", d.Open)
	}
	// One that ends for memory after that is told again.
	g.event(Event{At: g.at, Action: "oom", ID: g.box("db").ID, Name: "db"})
	g.at = g.at.Add(3 * time.Second)
	g.readKernel()
	g.said("alert: db ran out of memory")
}

func TestAlertsWhileOutOfMemory(t *testing.T) {
	for _, full := range []bool{true, false} {
		testWhileOutOfMemory(t, full)
	}
}

func testWhileOutOfMemory(t *testing.T, full bool) {
	g := newAlertRig(t)
	c := g.box("vector")
	c.MemLimit = 256 << 20
	g.box("mongo")
	g.box("web")
	if full {
		g.machine.MemoryUsed = 15 * gb
	}
	g.run(20 * time.Second)
	g.kernel = kernelText(9000,
		globalKill(8995, "/docker/"+g.box("mongo").ID, "mongod", 11, 1000),
		ownKill(8996, g.box("vector").ID, "vector", 12, 1000))
	g.event(Event{At: g.at, Action: "oom", ID: g.box("mongo").ID, Name: "mongo"})
	g.event(Event{At: g.at, Action: "oom", ID: g.box("vector").ID, Name: "vector"})
	g.at = g.at.Add(3 * time.Second)
	g.readKernel()
	if !full {
		// Its own limit, with memory left, is another problem.
		if e := g.said("alert: Docker ran out of memory", "alert: vector hit its memory limit")[0]; e.Body != "The kernel ended mongod in mongo to free memory." {
			t.Errorf("%q", e.Body)
		}
		return
	}
	// The count is in the notification already.
	want := "The kernel ended mongod in mongo to free memory. Meanwhile, vector ran out of memory, was killed or failed its health check."
	if e := g.said("alert: Docker ran out of memory")[0]; e.Body != want {
		t.Errorf("%q", e.Body)
	}
	g.openOf(AlertOOM, "vector")
}

// What fails before the alert about Docker's memory waits for it.
func TestAlertsBeforeMemoryIsLow(t *testing.T) {
	g := newAlertRig(t)
	g.box("web")
	g.box("api")
	g.machine.MemoryUsed = 15 * gb
	g.run(time.Minute)
	g.box("web").State = StateUnhealthy
	g.event(Event{At: g.at, Action: "oom", ID: g.box("api").ID, Name: "api"})
	g.at = g.at.Add(3 * time.Second)
	g.readKernel()
	g.start()
	g.run(4 * time.Minute)
	e := g.said("alert: Memory is running low")[0]
	has(t, "body", e.Body, "Meanwhile, 2 containers", "api and web")
	// A look at the kernel's log is about to come.
	g = newAlertRig(t)
	g.box("web")
	g.run(20 * time.Second)
	g.event(Event{At: g.at, Action: "oom", ID: id64(9), Name: "quick"})
	g.box("web").State = StateUnhealthy
	g.run(20 * time.Second)
	g.said()
	g.readKernel()
	g.said("alert: web fails its health check")
}

// Snoozes, quiet hours and a start of ferrybox with alerts that are held.
func TestAlertsHeld(t *testing.T) {
	setup := func() *alertRig {
		g := newAlertRig(t)
		g.box("web")
		g.machine.MemoryUsed = 15 * gb
		g.run(4 * time.Minute)
		g.said("alert: Memory is running low")
		g.box("web").State = StateUnhealthy
		g.run(time.Minute)
		g.said()
		return g
	}
	snooze := func(g *alertRig, d AlertDetail) {
		g.ask("POST", fmt.Sprintf("/%d/snooze", d.ID), `{"for":"1h"}`, 200, nil)
	}
	g := setup()
	snooze(g, g.openOf(AlertHealth, "web"))
	g.start()
	g.machine.MemoryUsed = 6 * gb
	g.run(10 * time.Minute)
	g.said("recovered: Docker has enough memory again")
	g.start()
	g.run(time.Hour)
	g.said("alert: web fails its health check")

	// Whoever snoozed the one alert does not hear of the others instead.
	g = setup()
	snooze(g, g.openOf(AlertLowMemory, ""))
	g.start()
	g.run(50 * time.Minute)
	g.said()
	g.run(time.Hour)
	g.said("alert: web fails its health check", "alert: Memory is running low")

	g = setup()
	g.ask("PUT", "/settings", `{"quiet":{"on":true,"from":"12:00","to":"14:00"}}`, 200, nil)
	g.machine.MemoryUsed = 6 * gb
	g.run(10 * time.Minute)
	g.said("recovered: Docker has enough memory again (silent)")
	g.start()
	g.run(time.Hour)
	g.said()
	g.run(time.Hour)
	g.said("alert: web fails its health check")
}

// An alert that the user does not hear of speaks for nobody.
func TestAlertsMemoryTurnedOff(t *testing.T) {
	g := newAlertRig(t)
	g.ask("PUT", "/settings", `{"kinds":{"low-memory":false}}`, 200, nil)
	g.box("web")
	g.machine.MemoryUsed = 15 * gb
	g.run(4 * time.Minute)
	g.box("web").State = StateUnhealthy
	g.run(time.Minute)
	g.said("alert: web fails its health check")
}

// The same problem of a container is one alert, told once.
func TestAlertAgain(t *testing.T) {
	g := newAlertRig(t)
	flap := func(after time.Duration) {
		g.box("web").State = StateUnhealthy
		g.run(time.Minute)
		g.box("web").State = StateRunning
		g.run(6 * time.Minute)
		g.none()
		g.run(after)
	}
	flap(time.Hour)
	g.said("alert: web fails its health check", "recovered: web is healthy again")
	flap(time.Hour)
	g.start() // it is known from the database
	g.box("web").State = StateUnhealthy
	g.run(time.Minute)
	g.said()
	d := g.one()
	has(t, "body", d.Body, "It happened 3 times since")
	has(t, "steps", steps(d), "It is back")
	if l := g.all(); d.Title != "web fails its health check" || d.Ended != nil || !d.Told || l.EndedTotal != 0 {
		t.Errorf("%+v, %d are over", d, l.EndedTotal)
	}
	// The row in the bell says how it is, each time.
	if len(g.quiet) != 3 || !strings.HasPrefix(g.quiet[0], "web fails") || !strings.HasPrefix(g.quiet[1], "web is healthy again: It happened 2 times") || !strings.HasPrefix(g.quiet[2], "web fails") {
		t.Errorf("%q", g.quiet)
	}
	// Another problem, and another container, are others.
	g.box("web").LogSize = 2 * gb
	g.box("api").State = StateUnhealthy
	g.run(10 * time.Second)
	g.said("alert: The log of web is large", "alert: api fails its health check")
	g.box("web").LogSize = 5
	g.box("api").State = StateRunning
	g.box("web").State = StateRunning
	g.run(6 * time.Minute)
	g.posts = nil
	// Much later it is a new one.
	g.run(sameAgain)
	g.box("web").State = StateUnhealthy
	g.run(10 * time.Second)
	g.said("alert: web fails its health check")
	if a := g.one(); a.ID == d.ID || strings.Contains(a.Body, "times since") {
		t.Errorf("%+v", a)
	}
}

// What was before it began again says nothing about how it is now.
func TestAlertAgainBegins(t *testing.T) {
	g := newAlertRig(t)
	g.box("web").State = StateUnhealthy
	g.run(time.Minute)
	g.box("web").State = StateRunning
	g.event(Event{At: g.at, Action: "health_status: healthy", ID: "x", Name: "web"})
	g.run(2 * time.Minute)
	g.said("alert: web fails its health check", "recovered: web is healthy again")
	g.box("web").State = StateUnhealthy
	g.run(time.Minute)
	g.box("web").State = StateRunning // it only starts again
	g.run(3 * time.Minute)
	g.one()
	g.run(3 * time.Minute)
	g.none()

	hit := func() *AlertChart {
		for i := range 60 {
			g.Engine.store.add("db", g.at.Add(time.Duration(i-60)*time.Minute), sample{memory: gb})
		}
		g.event(Event{At: g.at, Action: "oom", ID: g.box("db").ID, Name: "db"})
		g.at = g.at.Add(3 * time.Second)
		g.readKernel()
		return g.openOf(AlertOOM, "db").Chart
	}
	g.box("db")
	g.run(20 * time.Second)
	hit()
	g.run(2 * time.Hour)
	at := g.at
	if c := hit(); c == nil || c.From.Before(at.Add(-2*time.Hour)) || c.From.After(at) {
		t.Errorf("chart %+v, not of the hour before %s", c, at)
	}
}

func TestAlertAgainForMemory(t *testing.T) {
	g := newAlertRig(t)
	g.box("web")
	g.run(20 * time.Second)
	hit := func() {
		g.event(Event{At: g.at, Action: "oom", ID: g.box("web").ID, Name: "web"})
		g.at = g.at.Add(3 * time.Second)
		g.readKernel()
	}
	hit()
	g.run(20 * time.Minute)
	g.said("alert: web ran out of memory", "recovered: web runs normally again")
	hit()
	g.run(20 * time.Minute)
	hit()
	g.said()
	d := g.one()
	if n := strings.Count(d.Body, "It happened"); n != 1 || !strings.Contains(d.Body, "It happened 3 times since") {
		t.Errorf("%q", d.Body)
	}
	// Snoozed by the user: told again if it goes on then.
	g.ask("POST", fmt.Sprintf("/%d/snooze", d.ID), `{"for":"5m"}`, 200, nil)
	g.run(6 * time.Minute)
	g.said("alert: web ran out of memory")
	g.run(10 * time.Minute)
	g.said("recovered: web runs normally again")
}

// "Keeps restarting" says all there is to say about a container.
func TestAlertsWhileRestarting(t *testing.T) {
	g := newAlertRig(t)
	for range 7 {
		g.box("worker").Restarts++
		g.run(10 * time.Second)
	}
	g.said("alert: worker keeps restarting")
	g.event(Event{At: g.at, Action: "oom", ID: g.box("worker").ID, Name: "worker"})
	g.at = g.at.Add(3 * time.Second)
	g.readKernel()
	g.box("worker").LogSize = 2 * gb
	g.box("worker").State = StateUnhealthy
	g.box("web").State = StateUnhealthy
	g.run(time.Minute)
	g.said("alert: web fails its health check")
	if l := g.all(); len(l.Open) != 5 {
		t.Errorf("%+v", l.Open)
	}
}

// What comes back and stays is told after a quarter of an hour, and then its
// end is too.
func TestAlertBackAndStays(t *testing.T) {
	unhealthy := func(g *alertRig) {
		g.box("web").State = StateUnhealthy
		g.run(time.Minute)
		g.box("web").State = StateRunning
		g.run(20 * time.Minute)
		g.said("alert: web fails its health check", "recovered: web is healthy again")
		g.box("web").State = StateUnhealthy
	}
	well := func(g *alertRig) {
		g.box("web").State = StateRunning
		g.run(6 * time.Minute)
	}
	g := newAlertRig(t)
	unhealthy(g)
	g.run(10 * time.Minute)
	g.start()
	g.run(4 * time.Minute)
	g.said()
	g.run(2 * time.Minute)
	g.said("alert: web fails its health check")
	has(t, "steps", steps(g.one()), "It is back, and has not gone away")
	g.run(time.Hour)
	g.said()
	well(g)
	g.said("recovered: web is healthy again")

	// In quiet hours it waits, and is not told when it went away in them.
	for _, over := range []bool{false, true} {
		g = newAlertRig(t)
		unhealthy(g)
		g.ask("PUT", "/settings", `{"quiet":{"on":true,"from":"12:00","to":"14:00"}}`, 200, nil)
		g.run(time.Hour)
		g.start()
		if over {
			well(g)
			g.run(time.Hour)
			g.said()
			continue
		}
		g.said()
		g.run(time.Hour)
		g.said("alert: web fails its health check")
	}

	// Whoever ended its snooze has seen it.
	g = newAlertRig(t)
	unhealthy(g)
	g.run(time.Minute)
	g.ask("POST", fmt.Sprintf("/%d/wake", g.one().ID), "", 200, nil)
	g.run(time.Hour)
	g.said()

	// Ended for memory: only when it is down.
	for _, down := range []bool{false, true} {
		g = newAlertRig(t)
		g.box("db")
		g.run(20 * time.Second)
		hit := func() {
			g.event(Event{At: g.at, Action: "oom", ID: g.box("db").ID, Name: "db"})
			g.at = g.at.Add(3 * time.Second)
			g.readKernel()
		}
		hit()
		g.run(20 * time.Minute)
		g.said("alert: db ran out of memory", "recovered: db runs normally again")
		hit()
		if down {
			g.box("db").State, g.box("db").Usage = StateStopped, nil
		}
		g.run(8 * time.Minute)
		if !down {
			hit() // so that it stays open
		}
		g.run(6 * time.Minute)
		g.said()
		g.run(2 * time.Minute)
		if !down {
			g.one()
			g.said()
			continue
		}
		g.said("alert: db ran out of memory")
	}

	// Still restarting, also after a start of ferrybox.
	g = newAlertRig(t)
	restart := func(n int) {
		for range n {
			g.box("worker").Restarts++
			g.run(time.Minute)
		}
	}
	restart(7)
	g.run(10 * time.Minute)
	g.said("alert: worker keeps restarting", "recovered: worker runs again")
	restart(7)
	d := g.one()
	began := d.At
	for _, s := range d.Steps {
		if s.Text == "It is back" {
			began = s.At
		}
	}
	restart(3)
	g.start()
	for g.at.Sub(began) < 14*time.Minute {
		restart(1)
	}
	g.said()
	restart(2)
	g.said("alert: worker keeps restarting")
}

// The alert about Docker's memory speaks for a container for an hour.
func TestAlertsMemoryStaysLow(t *testing.T) {
	setup := func(quiet bool) *alertRig {
		g := newAlertRig(t)
		for _, n := range []string{"web", "db", "queue"} {
			g.box(n)
		}
		g.machine.MemoryUsed = 15 * gb
		g.run(4 * time.Minute)
		g.said("alert: Memory is running low")
		if quiet {
			g.ask("PUT", "/settings", `{"quiet":{"on":true,"from":"12:00","to":"14:00","urgent":true}}`, 200, nil)
		}
		g.box("web").State = StateUnhealthy
		for _, n := range []string{"db", "queue"} {
			g.event(Event{At: g.at, Action: "oom", ID: g.box(n).ID, Name: n})
			g.die(n, 137)
		}
		g.box("queue").State = StateRunning // Docker started it again
		g.at = g.at.Add(3 * time.Second)
		g.readKernel()
		g.run(30 * time.Minute)
		g.start()
		g.run(29 * time.Minute)
		g.said()
		return g
	}
	g := setup(false)
	g.run(2 * time.Minute)
	g.said("alert: db ran out of memory", "alert: web fails its health check")
	if l := g.all(); !slices.ContainsFunc(l.Open, func(a Alert) bool { return a.Kind == AlertLowMemory }) {
		t.Errorf("%+v", l.Open)
	}
	g.run(2 * time.Hour)
	g.said()
	// Its end is told, as its beginning was.
	g.box("web").State = StateRunning
	g.run(6 * time.Minute)
	g.said("recovered: web is healthy again")

	g = setup(true)
	g.run(20 * time.Minute)
	g.said()
	g.run(time.Hour)
	g.said("alert: db ran out of memory", "alert: web fails its health check")
}

func (g *alertRig) tests(session string, n int, age time.Duration) {
	for i := range n {
		c := g.box(fmt.Sprintf("test-%s-%d", session, i))
		c.Temporary, c.tests, c.Since, c.Restart = true, &testMark{session: session}, g.at.Add(-age), "no"
		c.ID = fmt.Sprintf("%x", sha256.Sum256([]byte(c.Name))) // told apart by their beginning
	}
}

func TestAlertLeftovers(t *testing.T) {
	g := newAlertRig(t)
	g.tests("live", 20, time.Hour)
	reaper := g.box("reaper_live")
	reaper.Temporary, reaper.tests = true, &testMark{session: "live", reaper: true}
	reaper.ID = strings.Repeat("ab", 32)
	g.tests("new", 20, 0) // without one, and just begun
	g.tests("old", 9, time.Hour)
	g.run(10 * time.Minute)
	g.none()
	g.drop("test-new-0")
	g.boxes = slices.DeleteFunc(g.boxes, func(c Container) bool { return strings.HasPrefix(c.Name, "test-new") })
	g.tests("other", 3, time.Hour)
	g.box("test-old-0").State = StateUnhealthy
	g.run(3 * time.Minute)
	e := g.said("alert: Test containers are left behind")[0]
	if want := "12 containers that tests made still run, and use " + bytesText(12*(gb/10)) + " of memory together. The helper that removes them after a test is gone."; e.Body != want {
		t.Errorf("%q, want %q", e.Body, want)
	}
	d := g.openOf(AlertLeftovers, "")
	remove := d.Todo[1].Command
	if ids := strings.Fields(strings.TrimPrefix(remove, "docker rm -f -v ")); !strings.HasPrefix(remove, "docker rm -f -v ") || len(ids) != 12 || !strings.HasSuffix(d.Todo[0].Command, strings.Join(ids, " ")) {
		t.Errorf("%q, %q", remove, d.Todo[0].Command)
	}
	// Those of the test that runs now, and its reaper, are in no command.
	for _, c := range g.boxes {
		old := strings.HasPrefix(c.Name, "test-old") || strings.HasPrefix(c.Name, "test-other")
		if old != strings.Contains(remove, c.ID[:12]) {
			t.Errorf("%s: in the command is %v", c.Name, !old)
		}
	}
	if d.Tone != toneWarn || d.Urgent || d.Fix == nil || d.Fix.Do != FixRules || len(d.Todo) != 3 {
		t.Errorf("%+v", d)
	}
	// The run of tests ends with its reaper killed: these are left too.
	g.drop("reaper_live")
	g.run(5 * time.Minute)
	has(t, "body", g.openOf(AlertLeftovers, "").Body, "32 containers")
	g.said()
	g.boxes = slices.DeleteFunc(g.boxes, func(c Container) bool { return !strings.HasPrefix(c.Name, "test-other") })
	g.run(3 * time.Minute)
	g.said("recovered: Most test containers are gone")
	g.none()
}

func TestTestMark(t *testing.T) {
	const base = "org.testcontainers"
	for _, c := range []struct {
		labels map[string]string
		image  string
		want   *testMark
	}{
		{nil, "mongo:8", nil},
		{map[string]string{TemporaryLabel: "1"}, "mongo:8", nil}, // of ferrybox: no helper removes it
		{map[string]string{base: "true"}, "mongo:8", &testMark{}},
		{map[string]string{base: "true", base + ".sessionId": "a"}, "mongo:8", &testMark{session: "a"}},
		{map[string]string{base: "true", base + ".session-id": "b"}, "mongo:8", &testMark{session: "b"}},
		{map[string]string{base: "true", base + ".resource-reaper-session": "c"}, "mongo:8", &testMark{session: "c"}},
		{map[string]string{base: "true", base + ".sessionId": "a", base + ".ryuk": "true"}, "mirror/ryuk:1", &testMark{session: "a", reaper: true}},
		{nil, "testcontainers/ryuk:0.13.0", &testMark{reaper: true}},
	} {
		got := testMarkOf(c.labels, c.image)
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%v %s: %+v, want %+v", c.labels, c.image, got, c.want)
		}
	}
	// A reaper whose labels do not name the session has it in its name.
	at := time.Now()
	list := []Container{{Name: "x", State: StateRunning, Since: at.Add(-time.Hour), tests: &testMark{session: "s1"}},
		{Name: "testcontainers-ryuk-s1", State: StateRunning, tests: &testMark{reaper: true}}}
	if left := leftBehind(at, list); len(left) != 0 {
		t.Errorf("%+v", left)
	}
	list[1].State = StateStopped
	if left := leftBehind(at, list); len(left) != 1 {
		t.Errorf("%+v", left)
	}
}

// From the labels that Docker lists to the mark.
func TestTestMarkRead(t *testing.T) {
	b := newBox(listed{ID: id64(1), Names: []string{"/t"}, Image: "mongo:8", State: "running", Labels: map[string]string{"org.testcontainers": "true", "org.testcontainers.sessionId": "s"}}, inspected{})
	if !b.c.Temporary || b.c.tests == nil || b.c.tests.session != "s" {
		t.Errorf("%+v", b.c)
	}
}
