package docker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// ruleRig is the rules on a fake Docker, with a clock the test turns. Nothing
// runs by itself: round is what the collector does every 10 seconds.
type ruleRig struct {
	*Rules
	t     *testing.T
	g     *ctlRig
	conn  *db.DB
	at    time.Time
	loc   *time.Location
	state Health
	since time.Time
	used  map[string]sample // what each container uses
	needs map[string][]string
	of    map[string]string // the project of each
	temp  map[string]bool
	host  Machine
	keep  bool // the history too
	any   bool // containers of one wave are stopped side by side

	mu   sync.Mutex
	told []notify.Event
}

var ruleStart = time.Date(2026, 6, 3, 12, 0, 5, 0, time.UTC) // a Wednesday

func newRuleRig(t *testing.T) *ruleRig {
	t.Helper()
	reg := db.NewRegistry()
	RegisterMigrations(reg)
	RegisterRulesMigrations(reg)
	conn, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "t.db"), reg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	x := &ruleRig{t: t, g: newCtlRig(t), conn: conn, at: ruleStart, loc: time.UTC, state: Healthy, since: ruleStart.Add(-time.Hour),
		used: map[string]sample{}, needs: map[string][]string{}, of: map[string]string{}, temp: map[string]bool{},
		host: Machine{CPUs: 4, Memory: 8 << 30, MemoryUsed: 2 << 30}}
	clear(x.g.docker.box)
	x.restart()
	return x
}

// restart is ferrybox that ends and starts again: only the database stays.
func (x *ruleRig) restart() {
	x.t.Helper()
	e := &Service{Now: func() time.Time { return x.at }}
	e.init(newStore(x.conn.DB, e.now), slog.New(slog.DiscardHandler))
	ctx, stop := context.WithCancel(context.Background())
	x.t.Cleanup(stop)
	x.Rules = &Rules{Engine: e, Control: x.g.Control, Now: e.now, Zone: func() *time.Location { return x.loc }, log: e.log, db: &ruleStore{x.conn.DB}, ctx: ctx,
		Notify: notify.PostFunc(func(_ context.Context, e notify.Event) error {
			x.mu.Lock()
			defer x.mu.Unlock()
			x.told = append(x.told, e)
			return nil
		})}
	if err := x.load(); err != nil {
		x.t.Fatal(err)
	}
}

// box makes a running container. Its ID comes from how many there are.
func (x *ruleRig) box(name, project, image string, needs ...string) *ctlFakeBox {
	x.g.docker.mu.Lock()
	defer x.g.docker.mu.Unlock()
	b := &ctlFakeBox{id: id64(len(x.g.docker.box) + 1), name: name, image: image, status: "running", started: "2026-06-01T10:00:00Z", finished: never}
	x.g.docker.box[b.id] = b
	x.needs[name], x.of[name] = needs, project
	x.used[name] = sample{cpu: 50, memory: 100 << 20, in: 1000}
	return b
}

// snap has the engine know what the fake Docker has, and is its round.
func (x *ruleRig) snap() Snapshot {
	e := x.Engine
	e.mu.Lock()
	e.status = Status{Health: x.state, Since: x.since, Provider: ProviderColima, At: x.at}
	m := x.host
	e.status.Machine, e.about = &m, m
	if x.state == Healthy {
		x.g.cl2(true)
		e.boxes, e.listAt = map[string]*box{}, x.at
		x.g.docker.mu.Lock()
		for _, f := range x.g.docker.box {
			since, state := dockerTime(f.started), StateRunning
			if f.status != "running" {
				since, state = dockerTime(f.finished), map[string]string{"exited": StateStopped, "paused": StatePaused, "restarting": StateRestarting}[f.status]
			}
			b := &box{c: Container{ID: f.id, Name: f.name, Image: f.image, Project: x.of[f.name], Service: f.name, State: state, Since: since, Temporary: x.temp[f.name],
				MemLimit: f.mem, CPULimit: float64(f.nano) / 1e9, Ports: []Port{}}, needs: x.needs[f.name]}
			if u := x.used[f.name]; state == StateRunning {
				b.usage = &Usage{At: x.at, CPU: u.cpu, Memory: u.memory, NetIn: u.in, NetOut: u.out}
				if x.keep {
					e.store.add(f.name, x.at, u)
				}
			}
			e.boxes[f.id] = b
		}
		x.g.docker.mu.Unlock()
		if x.keep {
			e.store.add(machineName, x.at, sample{cpu: 10, memory: x.host.MemoryUsed})
		}
	} else {
		x.g.cl2(false)
	}
	e.mu.Unlock()
	return Snapshot{At: x.at, Status: Status{Health: x.state, Since: x.since, Provider: ProviderColima, At: x.at, Machine: &m}, Containers: e.Containers().Containers}
}

// cl2 lets Docker answer, or not.
func (g *ctlRig) cl2(on bool) {
	if on && g.cl == nil {
		g.cl = fakeDocker(g.t, g.docker)
	} else if !on {
		g.cl, g.st = nil, Status{Health: Unreachable, Why: "Docker does not answer."}
	}
}

// run lets d go by, a round every step, and waits for what the rules do.
func (x *ruleRig) run(d, step time.Duration) {
	x.t.Helper()
	for end := x.at.Add(d); x.at.Before(end); {
		x.at = x.at.Add(step)
		x.look(x.snap())
		x.wg.Wait()
		if x.keep && x.at.Second() < int(step/time.Second) {
			if err := x.Engine.store.flush(context.Background(), false); err != nil {
				x.t.Fatal(err)
			}
		}
	}
}

// sleep is time in which this computer did nothing.
func (x *ruleRig) sleep(d time.Duration) { x.at = x.at.Add(d) }

func (x *ruleRig) turn(h Health) { x.state, x.since = h, x.at }

// rule adds one, and gives back its ID.
func (x *ruleRig) rule(kind RuleKind, s RuleSettings) string {
	x.t.Helper()
	d, err := x.add(NewRule{Kind: kind, Settings: s})
	if err != nil {
		x.t.Fatal(err)
	}
	return d.ID
}

func (x *ruleRig) edit(id string, q RuleChange) {
	x.t.Helper()
	if _, err := x.change(id, q); err != nil {
		x.t.Fatal(err)
	}
}

func on(v bool) *bool { return &v }

// wrote are the changes Docker was asked for, "stop web", in their order.
func (x *ruleRig) wrote(want ...string) {
	x.t.Helper()
	got := []string{}
	for _, a := range x.g.docker.took() {
		part := strings.Split(strings.Fields(a)[1], "/")
		name := part[2]
		x.g.docker.mu.Lock()
		if b := x.g.docker.box[name]; b != nil {
			name = b.name
		}
		x.g.docker.mu.Unlock()
		got = append(got, part[3]+" "+name)
	}
	if x.any {
		slices.Sort(got)
	}
	if !slices.Equal(got, want) {
		x.t.Errorf("at %s Docker was asked for %q, want %q", x.at.Format(time.DateTime), got, want)
	}
}

func (x *ruleRig) logOf(id string) string {
	x.t.Helper()
	d, err := x.detail(id)
	if err != nil {
		x.t.Fatal(err)
	}
	var out []string
	for _, l := range d.Log {
		out = append(out, l.Result+": "+l.Text)
	}
	return strings.Join(out, "\n")
}

func (x *ruleRig) logged(id, want string) {
	x.t.Helper()
	if got := x.logOf(id); got != want {
		x.t.Errorf("at %s the log is\n%s\nwant\n%s", x.at.Format(time.DateTime), got, want)
	}
}

// hand is somebody who starts or stops a container without ferrybox.
func (x *ruleRig) hand(b *ctlFakeBox, status string) {
	x.g.docker.mu.Lock()
	defer x.g.docker.mu.Unlock()
	b.status = status
	if status == "running" {
		b.started = x.at.Format(time.RFC3339Nano)
	} else {
		b.finished = x.at.Format(time.RFC3339Nano)
	}
}

func clockAt(x *ruleRig, day, h, m int) { x.at = time.Date(2026, 6, day, h, m, 5, 0, x.loc) }

var nights = RuleSettings{Project: "shop", Days: "daily", StopAt: "22:00", StartAt: "06:00"}

func TestSchedule(t *testing.T) {
	x := newRuleRig(t)
	x.box("web", "shop", "web:1", "api")
	x.box("api", "shop", "api:1", "db")
	x.box("db", "shop", "postgres:17")
	x.box("other", "blog", "web:1")
	x.hand(x.box("job", "shop", "job:1"), "exited")
	id := x.rule(RuleSchedule, nights)
	clockAt(x, 3, 21, 58)
	x.run(time.Minute, 10*time.Second)
	x.wrote()
	x.run(5*time.Minute, 10*time.Second)
	x.wrote("stop web", "stop api") // web needs api; db is a database; job was off
	x.logged(id, "did: Stopped api and web")
	x.run(7*time.Hour, 5*time.Minute)
	x.wrote()
	if d, _ := x.detail(id); !slices.Equal(d.Stopped, []string{"api", "web"}) {
		t.Errorf("held: %v", d.Stopped)
	}
	x.run(2*time.Hour, 5*time.Minute)
	x.wrote("start api", "start web")
	x.logged(id, "did: Started api and web again\ndid: Stopped api and web")
	lines := x.g.history.Take()
	if len(lines) != 4 || lines[0] != `docker ok web: Stopped by the rule "Stop shop at 10 pm every day, start it at 6 am"` {
		t.Errorf("timeline: %q", lines)
	}
	if len(x.told) != 2 || !x.told[0].NoAlert || x.told[0].Kind != notify.DockerRule || x.told[0].Link != "/docker/rules/"+id {
		t.Errorf("told: %+v", x.told)
	}
	x.run(20*time.Hour, 5*time.Minute)
	x.wrote("stop web", "stop api") // and again
}

func TestScheduleEverythingAndDays(t *testing.T) {
	x := newRuleRig(t)
	x.box("web", "", "web:1")
	x.box("cache", "", "redis:8")
	id := x.rule(RuleSchedule, RuleSettings{All: true, Days: "weekends", StopAt: "20:00"})
	clockAt(x, 3, 19, 50)
	x.run(3*24*time.Hour, 10*time.Minute) // to Saturday 19:50
	x.wrote()
	x.run(20*time.Minute, time.Minute)
	x.wrote("stop web")
	x.run(24*time.Hour, 10*time.Minute) // it stays off; on Sunday there is nothing to do
	x.wrote()
	x.logged(id, "skipped: Nothing to stop: it was off already\ndid: Stopped web")
	if d, _ := x.detail(id); len(d.Stopped) != 0 {
		t.Errorf("without a start it holds %v", d.Stopped)
	}
}

// Who starts or stops by hand has the last word.
func TestScheduleLeavesTheUsersHand(t *testing.T) {
	x := newRuleRig(t)
	a, b, c, d := x.box("a", "shop", "i"), x.box("b", "shop", "i"), x.box("c", "shop", "i"), x.box("d", "shop", "i")
	x.any = true
	id := x.rule(RuleSchedule, nights)
	clockAt(x, 3, 21, 59)
	x.run(2*time.Minute, time.Minute)
	x.wrote("stop a", "stop b", "stop c", "stop d")
	x.run(time.Hour, time.Minute)
	x.hand(a, "running") // late work
	x.hand(b, "running")
	x.run(time.Hour, time.Minute)
	x.wrote() // and is not stopped again
	x.hand(b, "exited")
	x.g.docker.mu.Lock()
	delete(x.g.docker.box, c.id)
	x.g.docker.mu.Unlock()
	x.run(9*time.Hour, 5*time.Minute)
	x.wrote("start d")
	_ = d
	x.logged(id, "skipped: Left c alone: it is gone\nskipped: Left a and b alone: they were started or stopped by someone else meanwhile\ndid: Started d again\ndid: Stopped a, b, c and d")
}

func TestScheduleSleep(t *testing.T) {
	for _, c := range []struct {
		name        string
		sleep, wake [3]int // day, hour, minute
		wrote       []string
		log         string
	}{
		{"wakes in the night", [3]int{3, 21, 0}, [3]int{4, 2, 0}, []string{"stop web"}, "did: Stopped web"},
		{"wakes in the morning", [3]int{3, 21, 0}, [3]int{4, 9, 0}, nil, "skipped: Did not stop shop at 10 pm: this computer slept, or Docker or ferrybox was off"},
		{"sleeps after the stop", [3]int{3, 22, 30}, [3]int{4, 9, 0}, []string{"stop web", "start web"}, "did: Started web again\ndid: Stopped web"},
		// The start of the first night and the stop of the second were missed:
		// it stays off, and nothing is started to be stopped.
		{"wakes in the next night", [3]int{3, 22, 30}, [3]int{4, 23, 0}, []string{"stop web"}, "skipped: Nothing to stop: it was off already\ndid: Stopped web"},
		{"wakes days later", [3]int{3, 22, 30}, [3]int{8, 12, 0}, []string{"stop web", "start web"},
			"did: Started web again\nskipped: Did not stop shop at 10 pm: this computer slept, or Docker or ferrybox was off\ndid: Stopped web"},
	} {
		t.Run(c.name, func(t *testing.T) {
			x := newRuleRig(t)
			x.box("web", "shop", "i")
			id := x.rule(RuleSchedule, nights)
			clockAt(x, c.sleep[0], c.sleep[1], c.sleep[2])
			if c.sleep[1] == 22 {
				x.at = x.at.Add(-31 * time.Minute)
				x.run(31*time.Minute, time.Minute)
			}
			clockAt(x, c.wake[0], c.wake[1], c.wake[2])
			x.run(30*time.Minute, time.Minute)
			x.wrote(c.wrote...)
			x.logged(id, c.log)
		})
	}
}

func TestScheduleHeldOverTwoNightsStartsOnce(t *testing.T) {
	x := newRuleRig(t)
	x.box("web", "shop", "i")
	x.rule(RuleSchedule, nights)
	clockAt(x, 3, 21, 59)
	x.run(2*time.Minute, time.Minute)
	clockAt(x, 4, 23, 0) // the start was slept through, and it is night again
	x.run(10*time.Minute, time.Minute)
	clockAt(x, 5, 5, 59)
	x.run(10*time.Minute, time.Minute)
	x.wrote("stop web", "start web")
}

// While Docker does not answer nothing is done, and then what still makes sense.
func TestScheduleWaitsForDocker(t *testing.T) {
	x := newRuleRig(t)
	x.box("web", "shop", "i")
	id := x.rule(RuleSchedule, nights)
	clockAt(x, 3, 21, 50)
	x.turn(Unreachable)
	x.run(time.Hour, time.Minute)
	x.wrote()
	x.turn(Healthy)
	x.run(5*time.Minute, time.Minute)
	x.wrote("stop web")
	x.turn(Fault)
	x.run(10*time.Hour, 5*time.Minute)
	x.turn(Healthy)
	x.run(5*time.Minute, time.Minute)
	x.wrote("start web")
	x.logged(id, "did: Started web again\ndid: Stopped web")
}

// Docker goes away in the middle: the rest is stopped once it is back.
func TestScheduleGoesOnAfterDockerWasAway(t *testing.T) {
	x := newRuleRig(t)
	x.box("web", "shop", "i", "api")
	api := x.box("api", "shop", "i")
	id := x.rule(RuleSchedule, nights)
	var broken atomic.Bool
	broken.Store(true)
	x.g.docker.over["POST /containers/"+api.id+"/stop"] = func(w http.ResponseWriter, _ *http.Request) {
		if broken.Load() {
			panic(http.ErrAbortHandler)
		}
		x.hand(api, "exited")
		w.WriteHeader(http.StatusNoContent)
	}
	clockAt(x, 3, 21, 59)
	x.run(time.Minute, 30*time.Second)
	x.wrote("stop web", "stop api")
	broken.Store(false)
	x.run(5*time.Minute, 10*time.Second)
	x.wrote("stop api")
	x.logged(id, "did: Stopped api\nskipped: Left api alone: Docker does not answer\ndid: Stopped web")
	x.run(8*time.Hour, 5*time.Minute)
	x.wrote("start api", "start web")
}

func TestScheduleOverARestart(t *testing.T) {
	x := newRuleRig(t)
	x.box("web", "shop", "i")
	id := x.rule(RuleSchedule, nights)
	clockAt(x, 3, 21, 59)
	x.run(2*time.Minute, time.Minute)
	x.restart()
	x.run(time.Hour, time.Minute)
	x.wrote("stop web") // not again
	clockAt(x, 4, 5, 59)
	x.restart()
	x.run(2*time.Minute, time.Minute)
	x.wrote("start web")
	x.logged(id, "did: Started web again\ndid: Stopped web")

	// It ended between the stop and hearing of it.
	clockAt(x, 4, 21, 59)
	x.run(2*time.Minute, time.Minute)
	if _, err := x.conn.Exec(`UPDATE docker_rule_stopped SET finished = 0, asked = ?`, dockerTime("2026-12-26T11:00:00Z").UnixMilli()); err != nil {
		t.Fatal(err)
	}
	x.restart()
	clockAt(x, 5, 6, 1)
	x.run(2*time.Minute, time.Minute)
	x.wrote("stop web", "start web")
}

// Turning a rule on does not make up for what was before.
func TestScheduleTurnedOnInTheNight(t *testing.T) {
	x := newRuleRig(t)
	x.box("web", "shop", "i")
	clockAt(x, 3, 23, 0)
	id := x.rule(RuleSchedule, nights)
	x.run(30*time.Minute, time.Minute)
	x.wrote()
	x.edit(id, RuleChange{On: on(false)})
	x.run(24*time.Hour, 10*time.Minute)
	x.wrote()

	// Off and on again in one night: the morning still comes.
	x.edit(id, RuleChange{On: on(true)})
	clockAt(x, 5, 21, 59)
	x.run(5*time.Minute, time.Minute)
	x.edit(id, RuleChange{On: on(false)})
	if d, _ := x.detail(id); len(d.Stopped) != 0 {
		t.Errorf("a rule that is off says it will start %v", d.Stopped)
	}
	x.run(5*time.Minute, time.Minute)
	x.edit(id, RuleChange{On: on(true)})
	x.run(9*time.Hour, 5*time.Minute)
	x.wrote("stop web", "start web")

	// Off over the morning: it does not start it days later.
	clockAt(x, 6, 21, 59)
	x.run(5*time.Minute, time.Minute)
	x.edit(id, RuleChange{On: on(false)})
	clockAt(x, 7, 12, 0)
	x.edit(id, RuleChange{On: on(true)})
	x.run(17*time.Hour, 10*time.Minute)
	x.wrote("stop web")
}

func TestSummerTime(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct{ time, day, want string }{
		{"02:30", "2026-03-28T12:00:00Z", "2026-03-28T02:30:00+01:00"},
		{"02:30", "2026-03-29T12:00:00Z", "2026-03-29T03:00:00+02:00"}, // there is no 02:30
		{"03:00", "2026-03-29T12:00:00Z", "2026-03-29T03:00:00+02:00"},
		{"22:00", "2026-03-29T12:00:00Z", "2026-03-29T22:00:00+02:00"},
		{"02:30", "2026-10-25T12:00:00Z", "2026-10-25T02:30:00+02:00"}, // the first of two
		{"03:00", "2026-10-25T12:00:00Z", "2026-10-25T03:00:00+01:00"},
		{"01:59", "2026-10-25T12:00:00Z", "2026-10-25T01:59:00+02:00"},
	} {
		ct, _ := parseClock(c.time)
		if got := ct.on(at(c.day).In(berlin), 0); !got.Equal(at(c.want)) {
			t.Errorf("%s on %s: %s, want %s", c.time, c.day, got, c.want)
		}
	}
	cairo, err := time.LoadLocation("Africa/Cairo") // its summer begins at midnight
	if err == nil {
		mid, _ := parseClock("00:00")
		if got := mid.on(time.Date(2026, 4, 24, 12, 0, 0, 0, cairo), 0); got.Format(time.DateTime) != "2026-04-24 01:00:00" {
			t.Errorf("midnight that is skipped: %s", got)
		}
	}

	// The night in which the clock goes on is an hour shorter, and stops and
	// starts come once each, both nights.
	for _, day := range []time.Time{time.Date(2026, 3, 28, 21, 0, 5, 0, berlin), time.Date(2026, 10, 24, 21, 0, 5, 0, berlin)} {
		x := newRuleRig(t)
		x.loc, x.at = berlin, day
		x.box("web", "shop", "i")
		x.rule(RuleSchedule, RuleSettings{Project: "shop", StopAt: "02:30", StartAt: "06:00"})
		x.run(7*time.Hour, time.Minute)
		x.wrote("stop web")
		x.run(5*time.Hour, time.Minute)
		x.wrote("start web")
		if l, _ := x.db.log(x.sorted()[0].id); len(l) != 2 || l[0].At.In(berlin).Format("15:04") != "06:00" {
			t.Errorf("%s: %+v", day, l)
		}
	}
	// 02:30 is 03:00 that night: nothing is off for no time at all.
	x := newRuleRig(t)
	x.loc, x.at = berlin, time.Date(2026, 3, 28, 21, 0, 5, 0, berlin)
	x.box("web", "shop", "i")
	x.rule(RuleSchedule, RuleSettings{Project: "shop", StopAt: "02:30", StartAt: "03:00"})
	x.run(12*time.Hour, time.Minute)
	x.wrote()
}

func TestThreshold(t *testing.T) {
	x := newRuleRig(t)
	b := x.box("vector", "", "vector:1")
	b.mem = 200 << 20
	x.box("free", "", "app:1")
	id := x.rule(RuleThreshold, RuleSettings{All: true, Of: "memory", Percent: 80, Minutes: 5, Do: "tell", Cooldown: 60})
	x.run(20*time.Minute, 10*time.Second)
	x.logged(id, "") // 50% of its limit
	x.used["vector"] = sample{cpu: 1, memory: 170 << 20}
	x.used["free"] = sample{memory: 6 << 30} // 75% of the machine's
	x.run(4*time.Minute, 10*time.Second)
	x.used["vector"] = sample{memory: 100 << 20} // a short time is not long
	x.run(time.Minute, 10*time.Second)
	x.used["vector"] = sample{memory: 170 << 20}
	x.run(4*time.Minute, 10*time.Second)
	x.logged(id, "")
	x.run(3*time.Minute, 10*time.Second)
	x.logged(id, "did: Told you: vector used 85% of its memory for 5 min")
	if len(x.told) != 1 || x.told[0].Title != "vector used 85% of its memory for 5 min" || x.told[0].NoAlert || x.told[0].Link != "/docker/containers/vector" {
		t.Errorf("told %+v", x.told)
	}
	x.run(50*time.Minute, 10*time.Second)
	if len(x.told) != 1 {
		t.Errorf("told %d times in an hour", len(x.told))
	}
	x.run(15*time.Minute, 10*time.Second)
	if len(x.told) != 2 {
		t.Errorf("told %d times in more than an hour", len(x.told))
	}
	x.wrote()
}

func TestThresholdActs(t *testing.T) {
	x := newRuleRig(t)
	web := x.box("web", "", "app:1")
	x.used["web"] = sample{cpu: 390} // of 4 cores
	restart := x.rule(RuleThreshold, RuleSettings{Container: "web", Of: "cpu", Percent: 90, Minutes: 2, Do: "restart", Cooldown: 30})
	x.run(4*time.Minute, 10*time.Second)
	x.wrote("restart web")
	x.logged(restart, "did: Restarted web: it used 98% of its CPU for 2 min")
	x.run(20*time.Minute, 10*time.Second)
	x.wrote() // the pause
	x.restart()
	x.run(3*time.Minute, 10*time.Second)
	x.wrote() // also after a restart of ferrybox
	x.run(10*time.Minute, 10*time.Second)
	x.wrote("restart web")
	x.edit(restart, RuleChange{On: on(false)})
	x.run(time.Hour, time.Minute)
	x.wrote() // off is off

	limit := x.rule(RuleThreshold, RuleSettings{Container: "web", Of: "cpu", Percent: 90, Minutes: 2, Do: "limit", Cores: 1.5, Cooldown: 1})
	x.run(4*time.Minute, 10*time.Second)
	x.wrote("update web")
	x.logged(limit, "did: Limited web to 1.5 cores: it used 98% of its CPU for 2 min")
	x.used["web"] = sample{cpu: 150} // all of what it may have now
	x.run(time.Hour, time.Minute)
	x.wrote()
	web.nano = 1e9 // less than the rule: it does not get more
	x.run(time.Hour, time.Minute)
	x.wrote()
	if err := x.remove(limit); err != nil {
		t.Fatal(err)
	}

	stop := x.rule(RuleThreshold, RuleSettings{Container: "web", Of: "cpu", Percent: 90, Minutes: 2, Do: "stop"})
	x.g.docker.over["POST /containers/"+web.id+"/stop"] = func(w http.ResponseWriter, _ *http.Request) { dockerNo(w, 500, "it will not") }
	x.run(5*time.Minute, 10*time.Second)
	x.wrote("stop web")
	x.logged(stop, "failed: Could not stop web: Docker says: it will not")
	if e := x.told[len(x.told)-1]; e.Severity != notify.Error || e.NoAlert {
		t.Errorf("a failure is told as %+v", e)
	}
	delete(x.g.docker.over, "POST /containers/"+web.id+"/stop")
	x.run(20*time.Minute, time.Minute)
	x.wrote() // the pause is for what failed too
}

// The container is read again before anything is done to it.
func TestRulesActOnWhatIsTrueNow(t *testing.T) {
	x := newRuleRig(t)
	web := x.box("web", "", "app:1")
	x.used["web"] = sample{cpu: 390}
	id := x.rule(RuleThreshold, RuleSettings{Container: "web", Of: "cpu", Percent: 90, Minutes: 2, Do: "stop", Cooldown: 1})
	s := x.snap()
	x.run(3*time.Minute, 10*time.Second)
	x.wrote("stop web")
	c := s.Containers[0]
	try := func(do func(), want string) {
		t.Helper()
		do()
		x.Rules.mu.Lock()
		x.begin(x.rules[id], func(j job) { j.full([]Container{c}, map[string]string{"web": "much"}) })
		x.Rules.mu.Unlock()
		x.wg.Wait()
		x.wrote()
		if got, _, _ := strings.Cut(x.logOf(id), "\n"); got != "skipped: Left web alone: "+want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	try(func() {}, string(skipChanged)) // it is stopped
	try(func() { x.hand(web, "running") }, string(skipChanged))
	try(func() { c.Since = dockerTime(web.started); c.ID = id64(99) }, string(skipNew))
	try(func() { c.ID = web.id; x.Engine.protect("web", true) }, string(skipProtected))
	try(func() { x.Engine.protect("web", false); x.g.cl2(false) }, string(skipAway))
	try(func() { x.g.cl2(true); delete(x.g.docker.box, web.id) }, string(skipGone))
	if err := x.remove(id); err != nil {
		t.Fatal(err)
	}
}

// Turning a rule off ends what it does now: the rest stays as it is.
func TestTurnOffInTheMiddle(t *testing.T) {
	x := newRuleRig(t)
	x.box("web", "shop", "i", "api")
	api := x.box("api", "shop", "i", "back")
	x.box("back", "shop", "i")
	id := x.rule(RuleSchedule, nights)
	x.g.docker.over["POST /containers/"+api.id+"/stop"] = func(w http.ResponseWriter, _ *http.Request) {
		if busy := x.Busy(); len(busy) != 1 {
			t.Errorf("busy: %q", busy)
		}
		if _, err := x.change(id, RuleChange{On: on(false)}); err != nil {
			t.Error(err)
		}
		x.hand(api, "exited")
		w.WriteHeader(http.StatusNoContent)
	}
	clockAt(x, 3, 21, 59)
	x.run(30*time.Minute, time.Minute)
	x.wrote("stop web", "stop api")
	if busy := x.Busy(); busy != nil {
		t.Errorf("busy: %q", busy)
	}
	if err := x.remove(id); err != nil {
		t.Fatal(err)
	}
	if _, err := x.detail(id); err == nil {
		t.Error("it is still there")
	}
	var n int
	if err := x.conn.QueryRow(`SELECT (SELECT COUNT(*) FROM docker_rules) + (SELECT COUNT(*) FROM docker_rule_log) + (SELECT COUNT(*) FROM docker_rule_stopped)`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d rows are left, %v", n, err)
	}
}

func TestIdle(t *testing.T) {
	x := newRuleRig(t)
	x.box("site", "docs", "i", "search")
	x.box("search", "docs", "i")
	x.box("db", "docs", "mariadb:11")
	quiet := sample{cpu: 0.4, memory: 1 << 20, in: 100, out: 50}
	for _, n := range []string{"site", "search", "db"} {
		x.used[n] = quiet
	}
	x.run(5*time.Hour, time.Minute) // before the rule there was one: that does not count
	id := x.rule(RuleIdle, RuleSettings{Project: "docs", Hours: 2})
	x.run(time.Hour, time.Minute)
	x.wrote()
	x.used["site"] = sample{cpu: 0.4, in: 5000} // somebody reads
	x.run(2*time.Minute, time.Minute)
	x.used["site"] = quiet
	x.run(90*time.Minute, time.Minute)
	x.wrote() // search is idle for long, but site needs it and is not
	x.run(40*time.Minute, time.Minute)
	x.wrote("stop site", "stop search")
	x.logged(id, "did: Stopped search and site: no activity for 2 h")
	if !x.told[0].NoAlert {
		t.Error("that is no alert")
	}
}

func TestIdleStartsOver(t *testing.T) {
	for name, gap := range map[string]func(*ruleRig){
		"asleep":            func(x *ruleRig) { x.sleep(10 * time.Minute) },
		"Docker away":       func(x *ruleRig) { x.turn(Unreachable); x.run(time.Minute, 10*time.Second); x.turn(Healthy) },
		"ferrybox off":      func(x *ruleRig) { x.restart() },
		"started by a hand": func(x *ruleRig) { x.hand(x.g.docker.find("web"), "running") },
		"a busy moment": func(x *ruleRig) {
			x.used["web"] = sample{cpu: 30} // in one reading of six
			x.run(10*time.Second, 10*time.Second)
			x.used["web"] = sample{}
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := newRuleRig(t)
			x.box("web", "", "i")
			x.used["web"] = sample{}
			x.rule(RuleIdle, RuleSettings{Container: "web", Hours: 1})
			x.run(50*time.Minute, 10*time.Second)
			gap(x)
			x.run(55*time.Minute, 10*time.Second)
			x.wrote()
			x.run(10*time.Minute, 10*time.Second)
			x.wrote("stop web")
		})
	}
}

func TestTestsRule(t *testing.T) {
	x := newRuleRig(t)
	x.box("mongo-1", "", "mongo:8")
	x.box("mongo-2", "", "mongo:8")
	x.box("keep", "", "mongo:8")
	x.box("app", "", "app:1")
	x.temp["mongo-1"], x.temp["mongo-2"], x.temp["keep"] = true, true, true
	x.used["mongo-1"], x.used["app"] = sample{}, sample{}
	x.snap()
	if _, err := x.protect("keep", true); err != nil {
		t.Fatal(err)
	}
	x.host.MemoryUsed = 7 << 30
	x.run(4*time.Hour, time.Minute)
	x.wrote() // off until it is turned on
	x.host.MemoryUsed = 1 << 30
	x.edit("tests", RuleChange{On: on(true)})
	x.run(110*time.Minute, time.Minute)
	x.wrote()
	x.run(15*time.Minute, time.Minute)
	x.wrote("stop mongo-1")
	x.host.MemoryUsed = 7 << 30
	x.run(5*time.Minute, time.Minute)
	x.wrote("stop mongo-2") // it is busy, but there is no memory left
	x.logged("tests", "did: Stopped mongo-2: memory was low\ndid: Stopped mongo-1: no activity for 2 h")
	x.hand(x.g.docker.find("mongo-2"), "running")
	x.run(20*time.Minute, time.Minute)
	x.wrote() // whoever started it again gets some time
	x.edit("tests", RuleChange{Settings: &RuleSettings{Hours: 72}})
	x.run(time.Hour, time.Minute)
	x.wrote()
}

func TestProtected(t *testing.T) {
	for image, want := range map[string]bool{
		"postgres": true, "postgres:17-alpine": true, "docker.io/library/postgres@sha256:abc": true, "localhost:5000/mysql:8": true, "bitnami/postgresql:16": true,
		"clickhouse/clickhouse-server:25.8": true, "minio/minio": true, "mongodb/mongodb-community-server:8": true, "docker.elastic.co/elasticsearch/elasticsearch:9": true,
		"mcr.microsoft.com/mssql/server:2022": true, "redis/redis-stack-server": true, "valkey/valkey:8": true, "rabbitmq:4-management": true, "pgvector/pgvector:pg17": true,
		"timescale/timescaledb-ha:pg17": true, "confluentinc/cp-kafka": true, "REDIS": true,
		"minio/mc": false, "mongo-express": false, "prometheuscommunity/postgres-exporter": false, "nginx": false, "shop/web:postgres": false, "redis/redisinsight": false,
		"provectuslabs/kafka-ui": false, "": false, "sha256:0123": false, "dpage/pgadmin4": false, "minecraft/server": false,
	} {
		if got := keepsData(image); got != want {
			t.Errorf("%q: %v", image, got)
		}
	}
	s := &Service{boxes: map[string]*box{"a": {c: Container{ID: "a", Name: "db", Image: "postgres"}}, "b": {c: Container{ID: "b", Name: "test-db", Image: "postgres", Temporary: true}}, "c": {c: Container{ID: "c", Name: "web", Image: "nginx"}}}}
	see := func() (out []string) {
		for _, c := range s.Containers().Containers {
			if c.Protected {
				out = append(out, c.Name)
			}
		}
		return out
	}
	if got := see(); !slices.Equal(got, []string{"db"}) {
		t.Errorf("by itself: %v", got)
	}
	s.protect("db", false)
	s.protect("web", true)
	if got := see(); !slices.Equal(got, []string{"web"}) {
		t.Errorf("as the user said: %v", got)
	}
}

func repairRules(t *testing.T) (x *ruleRig, tries *int, err *error) {
	x = newRuleRig(t)
	tries, err = new(int), new(error)
	*err = errors.New("no way in")
	x.g.Control.Reconnect = func(context.Context) (Reconnected, error) {
		*tries++
		return Reconnected{NewConnection: true, Lost: []string{}}, *err
	}
	return x, tries, err
}

func TestRepairRule(t *testing.T) {
	x, tries, err := repairRules(t)
	x.turn(Unreachable)
	x.run(time.Hour, 10*time.Second)
	if *tries != 0 {
		t.Fatal("it is off")
	}
	x.turn(Healthy)
	x.run(time.Minute, 10*time.Second)
	x.edit("repair", RuleChange{On: on(true)})
	x.turn(Unreachable)
	x.run(30*time.Second, 10*time.Second)
	if *tries != 0 {
		t.Error("too soon")
	}
	x.run(10*time.Second, 10*time.Second)
	if *tries != 1 {
		t.Errorf("%d tries", *tries)
	}
	x.run(100*time.Second, 10*time.Second)
	if *tries != 1 {
		t.Errorf("no pause: %d tries", *tries)
	}
	x.run(time.Minute, 10*time.Second)
	if *tries != 2 {
		t.Errorf("%d tries, want 2", *tries)
	}
	x.restart() // the tries are not forgotten
	x.run(9*time.Minute, 10*time.Second)
	if *tries != 2 {
		t.Errorf("%d tries, want 2", *tries)
	}
	x.run(5*time.Hour, 10*time.Second)
	if *tries != 3 {
		t.Errorf("%d tries: it does not stop", *tries)
	}
	const no = "The connection could not be repaired: no way in"
	x.logged("repair", "failed: ferrybox tried 3 times to repair the connection to Docker, and could not. It stops trying\nfailed: Try 3 of 3 did not help: "+no+
		"\nfailed: Try 2 of 3 did not help: "+no+"\nfailed: Try 1 of 3 did not help: "+no)
	if len(x.told) != 1 || x.told[0].Severity != notify.Error || x.told[0].Link != "/docker/colima" {
		t.Errorf("told %+v", x.told)
	}

	// Another outage has tries of its own, once Docker was well for a while.
	x.turn(Healthy)
	x.run(12*time.Minute, 10*time.Second)
	*err = nil
	x.turn(Unreachable)
	x.run(time.Minute, 10*time.Second)
	if *tries != 4 {
		t.Errorf("%d tries, want 4", *tries)
	}
	if got, _, _ := strings.Cut(x.logOf("repair"), "\n"); got != "did: Repaired the connection. No container was restarted" {
		t.Errorf("got %q", got)
	}
	if e := x.told[len(x.told)-1]; e.Title != "Docker works again" || e.NoAlert {
		t.Errorf("told %+v", e)
	}
	lines := x.g.history.Take()
	if got := lines[len(lines)-1]; got != `docker ok Docker: Repaired the connection by the rule "Repair the connection to Docker when it breaks" (no container was restarted)` {
		t.Errorf("timeline: %s", got)
	}
	x.wrote() // no container is ever touched
}

// Whoever an alert told that Docker is away hears from it that it is back: the
// repair is only in the list then, unless something did not come back.
func TestRepairRuleAfterAlert(t *testing.T) {
	x, _, err := repairRules(t)
	*err = nil
	x.Alerted = func() bool { return true }
	x.edit("repair", RuleChange{On: on(true)})
	x.turn(Unreachable)
	x.run(time.Minute, 10*time.Second)
	if len(x.told) != 1 || !x.told[0].NoAlert {
		t.Errorf("told %+v", x.told)
	}
	x.wrote()
}

// One that keeps breaking right after each repair does not go on for ever.
func TestRepairRuleGivesUpOnWhatKeepsBreaking(t *testing.T) {
	x, tries, err := repairRules(t)
	*err = nil
	x.edit("repair", RuleChange{On: on(true)})
	for range 20 {
		x.turn(Unreachable)
		x.run(2*time.Minute, 10*time.Second)
		x.turn(Healthy)
		x.run(2*time.Minute, 10*time.Second)
	}
	if *tries != 3 {
		t.Errorf("%d tries", *tries)
	}
	if got, _, _ := strings.Cut(x.logOf("repair"), "\n"); got != "failed: The connection to Docker keeps breaking. It stops trying" {
		t.Errorf("got %q", got)
	}
}

func TestRepairRuleOnlyWhenItMay(t *testing.T) {
	x, tries, err := repairRules(t)
	x.edit("repair", RuleChange{On: on(true), Settings: &RuleSettings{From: "09:00", To: "18:00"}})
	clockAt(x, 3, 20, 0)
	x.turn(Unreachable)
	x.run(time.Hour, 10*time.Second)
	if *tries != 0 {
		t.Error("outside of its hours")
	}
	x.logged("repair", "skipped: Did not repair the connection: it is outside of the hours you set")
	clockAt(x, 4, 8, 59)
	x.run(5*time.Minute, 10*time.Second)
	if *tries == 0 {
		t.Error("nothing at 9")
	}
	// Nothing but a broken connection is repaired.
	x.edit("repair", RuleChange{Settings: &RuleSettings{}})
	*tries = 0
	for _, h := range []Health{Stopped, Fault, Absent, Checking} {
		x.turn(h)
		x.run(10*time.Minute, 10*time.Second)
	}
	if *tries != 0 {
		t.Errorf("repaired %d times what is no broken connection", *tries)
	}
	// Somebody else was faster: that is no try.
	*err = errNotNeeded
	x.turn(Unreachable)
	x.run(time.Minute, 10*time.Second)
	if x.rules["repair"].state.Tries != 0 || *tries == 0 {
		t.Errorf("%+v after %d", x.rules["repair"].state, *tries)
	}
	// After a sleep the 30 seconds begin again: Docker may answer in a moment.
	*tries = 0
	x.sleep(time.Hour)
	x.run(20*time.Second, 10*time.Second)
	if *tries != 0 {
		t.Error("it did not wait after the sleep")
	}
}

// The dry run goes through the history, and says what the rule then does.
func TestPreviewIsWhatHappens(t *testing.T) {
	x := newRuleRig(t)
	x.keep = true
	x.box("web", "shop", "i")
	x.box("api", "shop", "i")
	x.box("db", "shop", "postgres")
	begin := x.at
	id := x.rule(RuleThreshold, RuleSettings{Project: "shop", Of: "cpu", Percent: 80, Minutes: 3, Do: "tell", Cooldown: 20})
	x.used["api"] = sample{}
	x.used["db"] = sample{}
	x.run(10*time.Minute, 10*time.Second)
	x.used["web"] = sample{cpu: 380}
	x.run(30*time.Minute, 10*time.Second)
	x.used["web"] = sample{}
	x.used["db"] = sample{cpu: 340}
	x.run(5*time.Minute, 10*time.Second)
	x.used["db"] = sample{}
	x.run(100*time.Minute, 10*time.Second)
	r := x.rules[id]
	p, err := x.preview(context.Background(), RuleThreshold, r.set)
	if err != nil {
		t.Fatal(err)
	}
	did, _ := x.db.log(id)
	if len(did) != 3 || p.Total != len(did) {
		t.Fatalf("live %+v\ndry %+v", did, p)
	}
	for i := range did {
		if d := did[i].At.Sub(p.Runs[i].At); d < 0 || d > 20*time.Second {
			t.Errorf("live at %s, dry at %s", did[i].At, p.Runs[i].At)
		}
		_, live, _ := strings.Cut(did[i].Text, " used ")
		if _, dry, _ := strings.Cut(p.Runs[i].Text, ": "); live != dry {
			t.Errorf("live %q, dry %q", live, dry)
		}
	}
	if !p.Measured || p.From.Before(begin) || len(p.Spared) != 0 {
		t.Errorf("%+v", p)
	}

	// Idle: web and api from the 40th minute on; db is spared.
	p, err = x.preview(context.Background(), RuleIdle, RuleSettings{Project: "shop", Hours: 1, Cooldown: 30})
	if err != nil {
		t.Fatal(err)
	}
	if p.Total != 2 || p.Runs[0].Text != "Stop web: no activity for 1 h" || p.Runs[1].Text != "Stop api: no activity for 1 h" || !slices.Equal(p.Spared, []string{"db"}) {
		t.Errorf("%+v", p)
	}

	// A schedule goes by what ran.
	x.hand(x.g.docker.find("api"), "exited")
	x.run(20*time.Minute, 10*time.Second)
	at := x.at.Add(-5 * time.Minute).Format("15:04")
	p, err = x.preview(context.Background(), RuleSchedule, RuleSettings{Project: "shop", Days: "daily", StopAt: at, StartAt: "06:00"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Total != 1 || p.Runs[0].Text != "Stop web until 6 am" || p.Runs[0].At.Format("15:04") != at {
		t.Errorf("%+v", p)
	}
	x.wrote() // and nothing was done for any of it
}

func TestPreviewDays(t *testing.T) {
	x := newRuleRig(t)
	x.keep = true
	x.box("web", "shop", "i")
	x.temp["web"] = true
	clockAt(x, 3, 12, 0)
	x.run(36*time.Hour, time.Minute) // to Thursday midnight, awake
	clockAt(x, 5, 23, 0)             // slept through Friday's stop: it would come late
	x.run(time.Hour, time.Minute)
	clockAt(x, 7, 9, 0) // Saturday's was missed
	x.host.MemoryUsed = 7 << 30
	x.run(time.Hour, time.Minute)
	p, err := x.preview(context.Background(), RuleSchedule, nights)
	if err != nil {
		t.Fatal(err)
	}
	var at []string
	for _, r := range p.Runs {
		at = append(at, r.At.Format("2 15:04"))
	}
	if !slices.Equal(at, []string{"5 23:02", "4 22:00", "3 22:00"}) {
		t.Errorf("at %v", at)
	}
	p, err = x.preview(context.Background(), RuleTests, RuleSettings{Hours: 72, LowMemory: true, Cooldown: 30})
	if err != nil || p.Total != 1 || p.Runs[0].Text != "Stop web: memory was low" {
		t.Errorf("%+v, %v", p, err)
	}
	if p, err = x.preview(context.Background(), RuleRepair, RuleSettings{}); err != nil || p.Total != 0 {
		t.Errorf("%+v, %v", p, err)
	}
	x.turn(Unreachable)
	x.run(18*time.Minute, 10*time.Second)
	x.turn(Healthy)
	x.run(time.Minute, 10*time.Second)
	if p, err = x.preview(context.Background(), RuleRepair, RuleSettings{}); err != nil || p.Total != 1 || p.Runs[0].Text != "Repair the connection. It was gone for 18 min" {
		t.Errorf("%+v, %v", p, err)
	}
	if p, _ = x.preview(context.Background(), RuleRepair, RuleSettings{From: "20:00", To: "08:00"}); p.Total != 0 {
		t.Errorf("outside of the hours: %+v", p)
	}
}

func TestRuleRoutes(t *testing.T) {
	x := newRuleRig(t)
	x.box("web", "shop", "i")
	x.box("db", "", "postgres")
	x.snap()
	page := api.NewHTTPHandler(ctlBackend{}, x.Routes()...)
	const at = "/v1/docker/rules"
	var list RuleList
	x.g.ask(page, "GET", at, "", 200, &list)
	if len(list.Rules) != 2 || list.Rules[0].ID != "tests" || list.Rules[1].ID != "repair" || list.Rules[0].On || list.Rules[1].On || list.Health != Healthy {
		t.Errorf("at first: %+v", list)
	}
	var d RuleDetail
	x.g.ask(page, "POST", at, `{"kind":"schedule","settings":{"project":"shop","days":"weekdays","stop_at":"22:30","start_at":"06:00"}}`, 201, &d)
	if !d.On || d.Text != "Stop shop at 10:30 pm on weekdays, start it at 6 am" || d.BuiltIn || d.Log == nil || d.Stopped == nil {
		t.Errorf("added %+v", d)
	}
	x.g.ask(page, "PATCH", at+"/"+d.ID, `{"on":false}`, 200, &d)
	if d.On || d.Settings.StopAt != "22:30" {
		t.Errorf("off: %+v", d)
	}
	x.g.ask(page, "PATCH", at+"/"+d.ID, `{"settings":{"container":"web","stop_at":"00:00"}}`, 200, &d)
	if d.On || d.Text != "Stop web at 12 am every day" {
		t.Errorf("changed: %+v", d)
	}
	var p Preview
	got := x.g.ask(page, "POST", at+"/preview", `{"kind":"threshold","settings":{"all":true,"of":"cpu","percent":80,"minutes":5,"do":"stop"}}`, 200, &p)
	if p.Measured || p.Total != 0 || p.Text != "When any container uses 80% of its CPU for 5 min, stop it" || !slices.Equal(p.Spared, []string{"db"}) || !strings.Contains(got, `"runs": []`) {
		t.Errorf("preview: %s", got)
	}
	for _, c := range []struct {
		method, path, body string
		status             int
		code               string
	}{
		{"POST", at, `{"kind":"schedule","settings":{"stop_at":"22:00"}}`, 400, "bad_request"}, // about nothing
		{"POST", at, `{"kind":"schedule","settings":{"all":true,"project":"shop","stop_at":"22:00"}}`, 400, "bad_request"},
		{"POST", at, `{"kind":"schedule","settings":{"all":true,"stop_at":"9:00"}}`, 400, "bad_request"},
		{"POST", at, `{"kind":"schedule","settings":{"all":true,"stop_at":"25:00"}}`, 400, "bad_request"},
		{"POST", at, `{"kind":"schedule","settings":{"all":true,"stop_at":"22:00","start_at":"22:00"}}`, 400, "bad_request"},
		{"POST", at, `{"kind":"schedule","settings":{"all":true,"stop_at":"22:00","percent":80}}`, 400, "bad_request"}, // not its own
		{"POST", at, `{"kind":"schedule","settings":{"all":true,"stop_at":"22:00","until":"x"}}`, 400, "bad_request"},
		{"POST", at, `{"kind":"schedule","settings":{"all":true,"stop_at":"22:00","days":"mondays"}}`, 400, "bad_request"},
		{"POST", at, `{"kind":"threshold","settings":{"all":true,"of":"memory","percent":80,"minutes":5,"do":"limit","cores":1}}`, 400, "bad_request"},
		{"POST", at, `{"kind":"threshold","settings":{"all":true,"of":"cpu","percent":80,"minutes":5,"do":"limit"}}`, 400, "bad_request"},
		{"POST", at, `{"kind":"threshold","settings":{"all":true,"of":"cpu","percent":80,"minutes":5,"do":"limit","cores":4}}`, 400, "bad_request"},
		{"POST", at, `{"kind":"threshold","settings":{"all":true,"of":"cpu","percent":9,"minutes":5,"do":"tell"}}`, 400, "bad_request"},
		{"POST", at, `{"kind":"threshold","settings":{"all":true,"of":"disk","percent":90,"minutes":5,"do":"tell"}}`, 400, "bad_request"},
		{"POST", at, `{"kind":"idle","settings":{"all":true}}`, 400, "bad_request"},
		{"POST", at, `{"kind":"idle","settings":{"all":true,"hours":2,"low_memory":true}}`, 400, "bad_request"},
		{"POST", at, `{"kind":"idle","settings":{"container":"../x","hours":2}}`, 400, "bad_request"},
		{"POST", at, `{"kind":"idle","settings":{"container":"db","hours":2}}`, 409, "protected"},
		{"POST", at, `{"kind":"tests","settings":{"hours":2}}`, 400, "bad_request"},
		{"POST", at, `{"kind":"party","settings":{}}`, 400, "bad_request"},
		{"PATCH", at + "/" + d.ID, `{}`, 400, "bad_request"},
		{"PATCH", at + "/" + d.ID, `{"kind":"idle"}`, 400, "bad_request"},
		{"PATCH", at + "/repair", `{"settings":{"from":"09:00"}}`, 400, "bad_request"},
		{"PATCH", at + "/nope", `{"on":true}`, 404, "not_found"},
		{"GET", at + "/nope", ``, 404, "not_found"},
		{"DELETE", at + "/nope", ``, 404, "not_found"},
		{"DELETE", at + "/tests", ``, 409, "built_in"},
		{"PUT", "/v1/docker/containers/web/protected", `{}`, 400, "bad_request"},
		{"PUT", "/v1/docker/containers/nope/protected", `{"protected":true}`, 404, "not_found"},
	} {
		x.g.refused(page, c.method, c.path, c.body, c.status, c.code)
	}
	x.g.ask(page, "DELETE", at+"/"+d.ID, "", 204, nil)
	x.g.ask(page, "PATCH", at+"/repair", `{"on":true,"settings":{"from":"22:00","to":"06:00"}}`, 200, &d)

	if got := x.g.ask(page, "PUT", "/v1/docker/containers/web/protected", `{"protected":true}`, 200, nil); strings.Join(strings.Fields(got), "") != `{"name":"web","protected":true}` {
		t.Errorf("protected: %s", got)
	}
	x.restart()
	x.snap()
	if c, err := x.Engine.find("web"); err != nil || !c.Protected {
		t.Errorf("after a restart: %+v, %v", c.Protected, err)
	}
	x.g.refused(page, "POST", at+"x", "{}", 404, "") // no such route
}

type rulesHost struct {
	ctlHost
	conn *db.DB
}

func (h rulesHost) DB() *db.DB { return h.conn }

// The service as the daemon has it: from the collector's round to Docker.
func TestRulesService(t *testing.T) {
	x := newRuleRig(t)
	x.box("web", "shop", "i")
	id := x.rule(RuleSchedule, nights)
	s := x.snap()
	y := &Rules{Engine: x.Engine, Control: x.g.Control, Now: func() time.Time { return x.at }, Zone: func() *time.Location { return time.UTC }}
	stop, err := y.Start(context.Background(), rulesHost{ctlHost{log: io.Discard}, x.conn})
	if err != nil {
		t.Fatal(err)
	}
	clockAt(x, 3, 22, 1)
	s.At = x.at
	for range 20 { // more than it has room for: it never waits
		for _, do := range x.Engine.rounds {
			do(s)
		}
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if d, err := y.detail(id); err != nil || len(d.Log) > 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("nothing was done")
		}
	}
	if err := stop(context.Background()); err != nil {
		t.Error(err)
	}
	x.wrote("stop web")
	if _, err := (&Rules{Engine: x.Engine}).Start(context.Background(), ctlHost{log: io.Discard}); err == nil {
		t.Error("without a database")
	}
	var _ daemon.Router = y
}

// A rule that cannot be read is as if it were off.
func TestBrokenRule(t *testing.T) {
	x := newRuleRig(t)
	for i, set := range []string{"nope", `{"all":true}`} {
		if _, err := x.conn.Exec(`INSERT INTO docker_rules (id, kind, is_on, settings, state, made_at) VALUES (?, 'idle', 1, ?, '{}', 0)`, fmt.Sprint(i), set); err != nil {
			t.Fatal(err)
		}
	}
	x.restart()
	if len(x.rules) != 2 {
		t.Errorf("%d rules", len(x.rules))
	}
}

func TestRuleLogIsKeptShort(t *testing.T) {
	x := newRuleRig(t)
	r := x.rules["tests"]
	for i := range keepRuleLog + 20 {
		x.note(r, ruleDid, "line %d", i)
	}
	x.note(r, ruleSkipped, "no")
	x.at = x.at.Add(time.Hour)
	x.note(r, ruleSkipped, "no")
	l, err := x.db.log("tests")
	if err != nil || len(l) != keepRuleLog || l[0].Text != "no" || l[1].Text == "no" || !l[0].At.Equal(x.at.Truncate(time.Millisecond)) {
		t.Errorf("%d lines, %v, %+v", len(l), err, l[:2])
	}
	var n sql.NullInt64
	if err := x.conn.QueryRow(`SELECT COUNT(*) FROM docker_rule_log`).Scan(&n); err != nil || n.Int64 != keepRuleLog {
		t.Errorf("%d rows, %v", n.Int64, err)
	}
	b, _ := json.Marshal(x.rules["tests"].view())
	if !strings.Contains(string(b), `"last":{"at"`) || !strings.Contains(string(b), `"stopped":[]`) {
		t.Errorf("%s", b)
	}
}

// A round has to cost next to nothing: there is one every 10 seconds.
func BenchmarkRuleRound(b *testing.B) {
	x := &Rules{Engine: &Service{listAt: ruleStart}, Zone: func() *time.Location { return time.UTC }, log: slog.New(slog.DiscardHandler), ctx: context.Background(), rules: map[string]*rule{}, acted: map[actedKey]time.Time{}}
	x.watch.forget()
	for i := range 20 {
		kind, set := RuleThreshold, RuleSettings{All: true, Of: "cpu", Percent: 90, Minutes: 5, Do: doTell, Cooldown: 30}
		if i%4 == 0 {
			kind, set = RuleIdle, RuleSettings{All: true, Hours: 72, Cooldown: 30}
		} else if i%4 == 1 {
			kind, set = RuleSchedule, RuleSettings{All: true, Days: "daily", StopAt: "22:00", StartAt: "06:00"}
		}
		x.rules[fmt.Sprint(i)] = &rule{id: fmt.Sprint(i), kind: kind, set: set, on: true, state: ruleState{Handled: ruleStart.AddDate(10, 0, 0)}}
	}
	x.rules[repairRule] = &rule{id: repairRule, kind: RuleRepair, on: true}
	m := &Machine{CPUs: 4, Memory: 8 << 30}
	s := Snapshot{Status: Status{Health: Healthy, Machine: m}}
	for i := range 61 {
		s.Containers = append(s.Containers, Container{ID: id64(i), Name: fmt.Sprintf("c%d", i), State: StateRunning, Since: ruleStart, Usage: &Usage{CPU: 5, Memory: 1 << 20}})
	}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		s.At = ruleStart.Add(time.Duration(i) * 10 * time.Second)
		s.Status.At = s.At
		for k := range s.Containers {
			s.Containers[k].Usage = &Usage{At: s.At, CPU: 5, Memory: 1 << 20}
		}
		x.look(s)
	}
}

func BenchmarkPreview(b *testing.B) {
	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	st := testStore(b, func() time.Time { return now })
	e := &Service{Now: st.now, store: st, boxes: map[string]*box{}}
	e.about = Machine{CPUs: 4, Memory: 8 << 30}
	e.status = Status{Health: Healthy, Machine: &e.about}
	for i := range 61 {
		name := fmt.Sprintf("c%d", i)
		e.boxes[name] = &box{c: Container{ID: id64(i), Name: name, State: StateRunning}}
	}
	end := now
	for now = now.AddDate(0, 0, -7); now.Before(end); now = now.Add(time.Minute) {
		st.add(machineName, now, sample{cpu: 5, memory: 1 << 30})
		for name := range e.boxes {
			st.add(name, now, sample{cpu: 1, memory: 1 << 20})
		}
		if now.Minute() == 0 {
			if err := st.flush(context.Background(), false); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := st.flush(context.Background(), true); err != nil {
		b.Fatal(err)
	}
	x := &Rules{Engine: e, Now: st.now, Zone: func() *time.Location { return time.UTC }}
	b.ReportAllocs()
	for b.Loop() {
		for kind, set := range map[RuleKind]RuleSettings{RuleIdle: {All: true, Hours: 4, Cooldown: 30}} {
			if p, err := x.preview(context.Background(), kind, set); err != nil || p.Total == 0 {
				b.Fatal(p, err)
			}
		}
	}
}
