package judge

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/send"
)

const (
	gb = 1 << 30
	mb = 1 << 20
)

func cid(n int) string { return fmt.Sprintf("%012x", 0xabc000000000+n) }

// world is a server on a fake clock, with a channel that can be out of order.
type world struct {
	t      *testing.T
	j      *Judge
	now    time.Time
	in     Input
	fail   map[string]error
	sent   []string // "channel tone: title / body"
	msgs   []Message
	events []probe.Event
	last   map[string]probe.Alert
	inode  uint64
}

func newWorld(t *testing.T, rules ...probe.Rule) *world {
	w := &world{t: t, now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), fail: map[string]error{}, last: map[string]probe.Alert{}, inode: 100}
	for i := range rules {
		if rules[i].ID == "" {
			rules[i].ID = rules[i].Kind
		}
		if rules[i].Channels == nil {
			rules[i].Channels = []string{"slack"}
		}
	}
	c := &probe.Config{ID: "1", Host: "web-prod", Rules: rules, Made: w.now, Names: map[string]string{},
		Channels: []send.Channel{{ID: "slack", Kind: send.Slack}, {ID: "relay", Kind: send.Relay}}}
	w.j = New(State{}, c)
	w.in = Input{
		Memory: 8 * gb, Sample: probe.Sample{CPU: 5, Memory: 2 * gb},
		Disks:      []probe.Disk{{Mount: "/", Size: 100 * gb, Used: 50 * gb}},
		Pace:       map[string]Pace{},
		Containers: map[string]Seen{},
		Started:    map[string]int{},
	}
	return w
}

// tick is 15 seconds. The state goes through JSON every time, as if the probe
// was started again.
func (w *world) tick() {
	w.t.Helper()
	w.now = w.now.Add(15 * time.Second)
	w.in.Now = w.now
	b, err := json.Marshal(w.j.State)
	if err != nil {
		w.t.Fatal(err)
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		w.t.Fatal(err)
	}
	names := w.j.names
	w.j = New(s, w.j.Config)
	w.j.names = names
	w.j.Tick(w.in)
	w.in.Started, w.in.Killed, w.in.Rebooted = map[string]int{}, 0, false
	w.send()
	w.take()
}

func (w *world) take() {
	for _, a := range w.j.Changed() {
		w.last[a.ID] = a
	}
	w.events = append(w.events, w.j.Events()...)
}

func (w *world) send() {
	for _, m := range w.j.Due(w.now) {
		err := w.fail[m.Channel.ID]
		if err == nil {
			w.sent = append(w.sent, fmt.Sprintf("%s %s: %s / %s", m.Channel.ID, m.Tone, m.Title, m.Body))
			w.msgs = append(w.msgs, m)
		}
		w.j.Done(w.now, m, err, 0)
	}
}

func (w *world) run(d time.Duration) {
	w.t.Helper()
	for end := w.now.Add(d); w.now.Before(end); {
		w.tick()
	}
}

// told checks what was sent since the last time, exactly.
func (w *world) told(want ...string) {
	w.t.Helper()
	if !slices.Equal(w.sent, want) {
		w.t.Errorf("sent:\n  %s\nwant:\n  %s", strings.Join(w.sent, "\n  "), strings.Join(want, "\n  "))
	}
	w.sent = nil
}

func (w *world) start(n int, name string) string {
	w.inode++
	id := cid(n)
	w.in.Containers[id] = Seen{Use: probe.Use{CPU: 1, Memory: 100 * mb}, Inode: w.inode}
	w.in.Started[id]++
	if name != "" {
		w.j.Config.Names[id] = name
	}
	return id
}

func (w *world) stop(n int) { delete(w.in.Containers, cid(n)) }

func (w *world) kinds() string {
	var out []string
	for _, e := range w.events {
		out = append(out, e.Kind)
	}
	w.events = nil
	return strings.Join(out, " ")
}

func (w *world) only() probe.Alert {
	w.t.Helper()
	if len(w.last) != 1 {
		w.t.Fatalf("%d alerts: %+v", len(w.last), w.last)
	}
	for _, a := range w.last {
		return a
	}
	panic("")
}

func TestDisk(t *testing.T) {
	w := newWorld(t, probe.Rule{Kind: probe.RuleDisk, Value: 85, Minutes: 10, Channels: []string{"slack", "relay"}})
	w.run(time.Hour)
	w.in.Disks[0].Used = 93 * gb
	w.in.Pace["/"] = Pace{PerDay: 5.2 * gb, Known: true}
	w.run(9 * time.Minute)
	w.told()
	w.run(2 * time.Minute)
	w.told("slack bad: Disk 93% full / 7 GB left, and it gains 5.2 GB a day. Full in about a day.",
		"relay bad: Disk 93% full / 7 GB left, and it gains 5.2 GB a day. Full in about a day.")
	w.in.Disks[0].Used = 97 * gb
	w.run(5 * time.Hour)
	w.told()
	a := w.only()
	if a.Mount != "/" || a.Worst != 97 || a.Title != "Disk 97% full" || len(a.Told) != 2 || a.Told[0].At == nil || a.Ended != nil {
		t.Errorf("%+v", a)
	}
	// Not over by a hair.
	w.in.Disks[0].Used = 84 * gb
	w.run(time.Hour)
	w.told()
	w.in.Disks[0].Used = 60 * gb
	w.run(9 * time.Minute)
	w.told()
	w.run(2 * time.Minute)
	w.told("slack ok: Disk has room again / 60% full, 40 GB left. It was up to 97%.", "relay ok: Disk has room again / 60% full, 40 GB left. It was up to 97%.")
	if a := w.only(); a.Ended == nil || a.Title != "Disk 97% full" {
		t.Errorf("%+v", a)
	}
	if len(w.j.Alerts) != 0 {
		t.Errorf("not forgotten: %+v", w.j.Alerts[0])
	}
	if w.msgs[0].Key != w.msgs[2].Key || w.msgs[0].ID == w.msgs[2].ID || w.msgs[0].Host != "web-prod" {
		t.Errorf("%+v", w.msgs)
	}
}

func TestUpAndDown(t *testing.T) {
	w := newWorld(t, probe.Rule{Kind: probe.RuleCPU, Value: 90, Minutes: 5})
	for range 48 { // a day of 15 minutes busy, 15 minutes not
		w.in.Sample.CPU = 95
		w.run(15 * time.Minute)
		w.in.Sample.CPU = 10
		w.run(15 * time.Minute)
	}
	if n := len(w.sent); n < 2 || n > 8 {
		t.Errorf("%d messages in a day", n)
	}
	w.sent = nil
	w.run(3 * time.Hour)
	w.run(8 * time.Hour)
	w.sent = nil
	// Later it is as at first.
	w.in.Sample.CPU = 95
	w.run(6 * time.Minute)
	w.in.Sample.CPU = 10
	w.run(6 * time.Minute)
	w.told("slack warn: CPU busy for 5 min / Over 90%, now 95%.", "slack ok: CPU is not busy any more / 10% now. It was over 90% for 6 min.")
}

func TestShortPeaksAreNoAlert(t *testing.T) {
	w := newWorld(t, probe.Rule{Kind: probe.RuleCPU, Value: 90, Minutes: 30}, probe.Rule{Kind: probe.RuleMemory, Value: 92, Minutes: 10})
	for range 20 {
		w.in.Sample.CPU, w.in.Sample.Memory = 100, 8*gb
		w.run(9 * time.Minute)
		w.in.Sample.CPU, w.in.Sample.Memory = 20, 2*gb
		w.tick()
	}
	w.told()
}

func TestMemoryNamesTheBiggest(t *testing.T) {
	w := newWorld(t, probe.Rule{Kind: probe.RuleMemory, Value: 92, Minutes: 10})
	id := w.start(1, "worker")
	c := w.in.Containers[id]
	c.Memory = 31 * gb / 10
	w.in.Containers[id] = c
	w.in.Sample.Memory = 7.5 * gb
	w.run(11 * time.Minute)
	w.told("slack warn: Memory over 92% / 512 MB of 8 GB left. worker uses the most, 3.1 GB.")
}

func TestDiskSoon(t *testing.T) {
	w := newWorld(t, probe.Rule{Kind: probe.RuleDiskSoon, Days: 14}, probe.Rule{Kind: probe.RuleDisk, Value: 85, Minutes: 10})
	w.in.Disks[0].Used = 73 * gb
	w.run(3 * time.Hour)
	w.told() // nothing is known yet
	w.in.Pace["/"] = Pace{PerDay: 2.25 * gb, Known: true}
	w.run(50 * time.Minute)
	w.told()
	w.run(20 * time.Minute)
	w.told("slack warn: Disk full in about 12 days / 73% now, and it gains 2.2 GB a day.")
	w.in.Disks[0].Used = 40 * gb
	w.in.Pace["/"] = Pace{Known: true}
	w.run(5 * time.Hour)
	w.told()
	w.run(2 * time.Hour)
	w.told("slack ok: Disk will not be full soon / 40% now, and it does not grow.")
	// When it is nearly full already, that is said once.
	w.in.Disks[0].Used = 90 * gb
	w.in.Pace["/"] = Pace{PerDay: 2.25 * gb, Known: true}
	w.run(3 * time.Hour)
	w.told("slack bad: Disk 90% full / 10 GB left, and it gains 2.2 GB a day. Full in about 4 days.")
}

var gone = probe.Rule{Kind: probe.RuleContainer, Value: 3, Minutes: 10}

func TestReleaseIsNoAlarm(t *testing.T) {
	for name, release := range map[string]func(w *world){
		"new first": func(w *world) { w.start(2, ""); w.run(time.Minute); w.stop(1) },
		"old first": func(w *world) { w.stop(1); w.run(40 * time.Second); w.start(2, "") },
		"at once":   func(w *world) { w.stop(1); w.start(2, "") },
		"slow":      func(w *world) { w.start(2, ""); w.run(8 * time.Minute); w.stop(1) },
		"known name": func(w *world) {
			w.stop(1)
			w.tick()
			w.start(3, "other")
			w.start(2, "web-2")
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, gone)
			w.start(1, "web-1")
			w.run(time.Hour)
			release(w)
			w.run(2 * time.Hour)
			w.told()
			if len(w.last) != 0 {
				t.Errorf("%+v", w.last)
			}
			// The new one is as much missed as the old one.
			w.stop(2)
			w.run(11 * time.Minute)
			who := "web-1"
			if name == "known name" {
				who = "web-2"
			}
			w.told("slack bad: " + who + " is gone / It ended 10 min ago, and nothing took its place.")
		})
	}
}

func TestGone(t *testing.T) {
	w := newWorld(t, gone)
	w.start(1, "worker")
	w.start(2, "shop-db-1")
	w.run(time.Hour)
	if k := w.kinds(); k != "" {
		t.Errorf("events of what was there: %s", k)
	}
	w.stop(1)
	w.run(9 * time.Minute)
	w.told()
	// Another one does not take its place.
	w.start(5, "shop-web-1")
	w.run(2 * time.Minute)
	w.told("slack bad: worker is gone / It ended 10 min ago, and nothing took its place.")
	if a := w.only(); a.Container != cid(1) {
		t.Errorf("%+v", a)
	}
	w.run(3 * time.Hour)
	w.start(1, "worker")
	w.run(3 * time.Minute)
	w.told("slack ok: worker runs again / It was gone for 3 hours.")
	if a := w.only(); a.Title != "worker was gone for 3 hours" || a.Ended == nil {
		t.Errorf("%+v", a)
	}
	if k := w.kinds(); k != "gone new new" {
		t.Errorf("events: %s", k)
	}

	// One that is never coming back ends without a word, and is not told
	// again.
	w.stop(2)
	w.run(11 * time.Minute)
	w.told("slack bad: shop-db-1 is gone / It ended 10 min ago, and nothing took its place.")
	w.run(30 * time.Hour)
	w.told()
	for _, a := range w.last {
		if a.Ended == nil {
			t.Errorf("still open: %+v", a)
		}
	}
	if len(w.j.Lines) != 2 {
		t.Errorf("%d lines", len(w.j.Lines))
	}
}

func TestRemovedOnPurpose(t *testing.T) {
	w := newWorld(t, gone)
	w.start(1, "worker")
	w.start(2, "web")
	w.run(time.Hour)
	w.stop(1)
	w.run(11 * time.Minute)
	w.sent = nil
	c := *w.j.Config
	c.Made, c.Names = w.now, map[string]string{cid(2): "web"}
	w.j.SetConfig(&c, w.now)
	w.run(2 * time.Hour)
	w.told()
	if a := w.only(); a.Ended == nil {
		t.Errorf("%+v", a)
	}
	w.run(24 * time.Hour)
	w.told()
}

func TestJobsAreNotMissed(t *testing.T) {
	w := newWorld(t, gone)
	w.start(1, "web")
	w.run(time.Hour)
	for i := range 30 {
		w.start(10+i, "")
		w.run(20 * time.Minute)
		w.stop(10 + i)
		w.run(5 * time.Minute)
	}
	w.told()
	if n := len(w.j.Lines); n > 5 {
		t.Errorf("%d lines are kept", n)
	}
}

func TestManyGoneAreOneAlert(t *testing.T) {
	w := newWorld(t, gone)
	for i, n := range []string{"web", "db", "cache", "worker"} {
		w.start(i, n)
	}
	w.run(time.Hour)
	for i := range 4 {
		w.stop(i)
	}
	w.run(12 * time.Minute)
	w.told("slack bad: 4 containers are gone / cache, db, web and worker ended, and nothing took their place.")
	for i := range 3 {
		w.start(i, "")
	}
	w.run(5 * time.Minute)
	w.told()
	w.start(3, "")
	w.run(5 * time.Minute)
	w.told("slack ok: 4 containers run again / cache, db, web and worker were gone for 17 min.")
}

func TestKeepsRestarting(t *testing.T) {
	w := newWorld(t, gone)
	w.start(1, "worker")
	w.run(time.Hour)
	w.kinds()
	// It ends at once, and Docker starts it again every minute: no look ever
	// sees it.
	w.stop(1)
	for range 30 {
		w.in.Started[cid(1)] = 1
		w.run(time.Minute)
	}
	w.told("slack bad: worker keeps restarting / 3 times in 10 min.")
	if n := len(w.events); n < 2 || n > 6 {
		t.Errorf("%d events", n)
	}
	w.start(1, "")
	w.run(15 * time.Minute)
	w.told("slack ok: worker runs again / It was restarted 31 times in 30 min.")
	if a := w.only(); a.Title != "worker kept restarting" || a.Body != "31 times in 30 min." {
		t.Errorf("%+v", a)
	}
}

func TestRestartedOnceIsNoAlarm(t *testing.T) {
	w := newWorld(t, gone)
	w.start(1, "worker")
	w.run(time.Hour)
	w.start(1, "") // docker restart: another cgroup
	w.run(time.Hour)
	w.told()
	if k := w.kinds(); k != "new" {
		t.Errorf("events: %s", k)
	}
	// What was seen is not counted again when its start is reported late.
	w.in.Started[cid(1)] = 1
	w.tick()
	if k := w.kinds(); k != "" {
		t.Errorf("events: %s", k)
	}
}

// Swarm and Kubernetes start a new container each time.
func TestNewOnesThatKeepEnding(t *testing.T) {
	w := newWorld(t, gone)
	w.start(1, "svc.1.aaaa1")
	w.run(time.Hour)
	for i := range 5 {
		w.stop(1 + i)
		w.start(2+i, "")
		w.run(3 * time.Minute)
	}
	w.told("slack bad: svc.1.aaaa1 keeps restarting / 3 times in 10 min.")
}

func TestReboot(t *testing.T) {
	w := newWorld(t, gone, probe.Rule{Kind: probe.RuleRestart})
	w.start(1, "web")
	w.start(2, "db")
	w.run(time.Hour)
	w.kinds()
	seen := w.now
	w.now = w.now.Add(time.Minute)
	w.in.Rebooted = true
	w.j.Booted(w.now, seen.Add(48*time.Second), seen, true)
	w.take()
	had := w.in.Containers
	w.in.Containers = map[string]Seen{}
	w.tick()
	w.told("slack warn: The server restarted / Off for about 48 seconds.")
	w.run(time.Minute)
	w.in.Containers = had
	w.start(1, "")
	w.start(2, "")
	w.run(time.Hour)
	w.told()
	if k := w.kinds(); k != "boot" {
		t.Errorf("events: %s", k)
	}
	if a := w.only(); a.Ended == nil || !a.Ended.Equal(a.At) {
		t.Errorf("%+v", a)
	}
	if len(w.j.Alerts) != 0 {
		t.Error("not forgotten")
	}
	// One that does not come back after a restart is missed.
	seen = w.now
	w.now = w.now.Add(time.Minute)
	w.in.Rebooted = true
	w.j.Booted(w.now, seen.Add(5*time.Second), seen, false)
	w.stop(2)
	w.run(12 * time.Minute)
	w.told("slack warn: The server restarted / Off for about 5 seconds. It was not shut down properly: a crash, or no power.",
		"slack bad: db is gone / It ended 10 min ago, and nothing took its place.")
}

func TestOOM(t *testing.T) {
	w := newWorld(t, probe.Rule{Kind: probe.RuleOOM})
	id := w.start(1, "worker")
	w.start(2, "web")
	limit := func(mem int64, kills uint64) {
		c := w.in.Containers[id]
		c.Limit, c.Memory, c.Kills = 256*mb, mem, kills
		w.in.Containers[id] = c
	}
	limit(250*mb, 0)
	w.run(time.Hour)
	w.told()
	// A process in it is ended, and it goes on.
	limit(100*mb, 1)
	w.in.Killed = 1
	w.tick()
	w.told("slack bad: worker was ended for lack of memory / At its own limit of 256 MB. The server itself has room left.")
	// Its main process is: the container starts again, and its count is gone.
	limit(250*mb, 1)
	w.run(time.Hour)
	w.start(1, "")
	limit(10*mb, 0)
	w.in.Killed = 1
	w.tick()
	w.told()
	a := w.only()
	if a.Title != "worker was ended twice for lack of memory" || a.Container != id {
		t.Errorf("%+v", a)
	}
	var oom []probe.Event
	for _, e := range w.events {
		if e.Kind == probe.EventOOM {
			oom = append(oom, e)
		}
	}
	if len(oom) != 2 || oom[1].Container != id || oom[1].Limit != 256*mb || oom[0].ID >= oom[1].ID {
		t.Errorf("%+v", oom)
	}
	// It ends after a day, without a word; another one then is told again.
	w.run(25 * time.Hour)
	w.told()
	if a := w.only(); a.Ended == nil {
		t.Error("open for ever")
	}
	w.in.Killed = 2
	w.tick()
	w.told("slack bad: Something was ended for lack of memory / It was not in a container, or in one that is gone. The server has 6 GB of 8 GB left now.")
}

func TestQuietHoursAndSnoozes(t *testing.T) {
	disk := probe.Rule{Kind: probe.RuleDisk, Value: 85, Minutes: 10}
	cpu := probe.Rule{Kind: probe.RuleCPU, Value: 90, Minutes: 10, Urgent: true}
	mem := probe.Rule{Kind: probe.RuleMemory, Value: 90, Minutes: 10}
	w := newWorld(t, disk, cpu, mem)
	// 22:00 to 07:30 two hours east, and one hour from the 2nd on.
	w.j.Config.Quiet = &probe.Quiet{From: "22:00", To: "07:30", Offsets: []probe.Offset{
		{At: w.now.Add(-time.Hour), Seconds: 7200}, {At: time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC), Seconds: 3600}}}
	w.run(8*time.Hour + 10*time.Minute) // 20:10 UTC, 22:10 there
	w.in.Disks[0].Used = 90 * gb
	w.in.Sample.CPU = 99
	w.in.Sample.Memory = 8 * gb
	w.run(20 * time.Minute)
	w.told("slack warn: CPU busy for 10 min / Over 90%, now 99%.")
	for _, a := range w.last {
		if a.Quiet == (a.Kind == probe.RuleCPU) {
			t.Errorf("%+v", a)
		}
	}
	w.in.Sample.Memory = 2 * gb
	w.in.Sample.CPU = 5
	w.run(30 * time.Minute)
	w.told("slack ok: CPU is not busy any more / 5% now. It was over 90% for 20 min.")
	w.run(time.Date(2026, 12, 2, 6, 29, 0, 0, time.UTC).Sub(w.now))
	w.told()
	w.run(2 * time.Minute)
	// The disk is still full; the memory was over in the night.
	w.told("slack bad: Disk 90% full / 10 GB left.")
	for _, a := range w.last {
		if a.Quiet != (a.Kind == probe.RuleMemory) {
			t.Errorf("%+v", a)
		}
	}

	// Snoozed for two hours.
	until := w.now.Add(2 * time.Hour)
	w.j.Config.Snoozes = []probe.Snooze{{Rule: probe.RuleMemory, Until: &until}, {Rule: probe.RuleDisk, About: "/data"}}
	w.in.Sample.Memory = 8 * gb
	w.run(110 * time.Minute)
	w.told()
	w.run(20 * time.Minute)
	w.told("slack warn: Memory over 90% / 0 bytes of 8 GB left.")
}

func TestSnoozeOutlivesARelease(t *testing.T) {
	w := newWorld(t, gone)
	w.start(1, "worker")
	w.j.Config.Snoozes = []probe.Snooze{{Rule: probe.RuleContainer, About: "worker"}}
	w.run(time.Hour)
	w.stop(1)
	w.start(2, "worker")
	w.run(time.Hour)
	w.stop(2)
	w.run(time.Hour)
	w.told()
	if a := w.only(); !a.Quiet {
		t.Errorf("%+v", a)
	}
}

func TestTriesAgain(t *testing.T) {
	rule := probe.Rule{Kind: probe.RuleCPU, Value: 90, Minutes: 1, Channels: []string{"slack", "relay"}}
	t.Run("for half an hour", func(t *testing.T) {
		w := newWorld(t, rule)
		w.fail["slack"] = errors.New("Slack does not answer")
		w.in.Sample.CPU = 99
		w.run(20 * time.Minute)
		w.told("relay warn: CPU busy for 1 min / Over 90%, now 99%.")
		s := w.j.Channels["slack"]
		if s.Failed == nil || s.Error != "Slack does not answer" || s.Lost != 0 || w.j.Channels["relay"].Sent == nil {
			t.Errorf("%+v", w.j.Channels)
		}
		if a := w.only(); len(a.Told) != 2 || a.Told[1].Error == "" || a.Told[1].At != nil {
			t.Errorf("%+v", a)
		}
		w.fail["slack"] = nil
		w.run(12 * time.Minute)
		if len(w.sent) != 1 || !strings.HasPrefix(w.sent[0], "slack warn: CPU busy") || w.j.Channels["slack"].Failed != nil {
			t.Errorf("%v %+v", w.sent, w.j.Channels)
		}
	})
	t.Run("then never", func(t *testing.T) {
		w := newWorld(t, rule)
		w.fail["slack"] = errors.New("no")
		w.in.Sample.CPU = 99
		w.run(40 * time.Minute)
		if s := w.j.Channels["slack"]; s.Lost != 1 {
			t.Errorf("%+v", s)
		}
		w.fail["slack"] = nil
		w.run(2 * time.Hour)
		w.told("relay warn: CPU busy for 1 min / Over 90%, now 99%.")
		// Its end is told as one message with the beginning.
		w.in.Sample.CPU = 1
		w.run(10 * time.Minute)
		if len(w.sent) != 2 || w.sent[0] != "slack ok: CPU busy for 2 hours / Over 90%, highest 99%. It is over." {
			t.Errorf("%q", w.sent)
		}
	})
	t.Run("over meanwhile", func(t *testing.T) {
		w := newWorld(t, rule)
		w.fail["slack"], w.fail["relay"] = errors.New("no"), fmt.Errorf("gone: %w", send.ErrNever)
		w.in.Sample.CPU = 99
		w.run(2 * time.Minute)
		if s := w.j.Channels["relay"]; s.Lost != 1 {
			t.Errorf("%+v", s)
		}
		w.in.Sample.CPU = 1
		w.run(7 * time.Minute)
		w.fail["slack"] = nil
		w.run(20 * time.Minute)
		w.told("slack ok: CPU busy for 2 min / Over 90%, highest 99%. It is over.")
		if len(w.j.Alerts) != 0 {
			t.Errorf("kept: %+v", w.j.Alerts[0])
		}
	})
}

func TestClockJumps(t *testing.T) {
	w := newWorld(t, probe.Rule{Kind: probe.RuleCPU, Value: 90, Minutes: 30}, gone)
	w.start(1, "web")
	w.run(time.Hour)
	w.in.Sample.CPU = 99
	w.stop(1)
	w.run(5 * time.Minute)
	for _, d := range []time.Duration{-3 * time.Hour, 400 * 24 * time.Hour} {
		w.now = w.now.Add(d)
		w.j.Shift(d)
		w.run(time.Minute)
	}
	w.told()
	w.run(2 * time.Minute)
	w.told()
	w.run(3 * time.Minute)
	if len(w.sent) != 1 || !strings.Contains(w.sent[0], "web is gone / It ended 10 min ago") {
		t.Errorf("%q", w.sent)
	}
	w.sent = nil
	w.run(20 * time.Minute)
	w.told("slack warn: CPU busy for 30 min / Over 90%, now 99%.")
}

func TestPeers(t *testing.T) {
	w := newWorld(t, probe.Rule{Kind: probe.RulePeer, Minutes: 5, Urgent: true})
	w.in.Peers = map[string]bool{"db-prod": true, "backup-1": true}
	w.run(10 * time.Minute)
	w.in.Peers["backup-1"] = false
	w.run(6 * time.Minute)
	w.told("slack bad: backup-1 does not answer / web-prod has not reached it for 5 min.")
	if a := w.only(); a.Peer != "backup-1" || !a.Urgent {
		t.Errorf("%+v", a)
	}
	w.in.Peers["backup-1"] = true
	w.run(3 * time.Minute)
	w.told("slack ok: backup-1 answers again / web-prod could not reach it for 6 min.")
	// None answers: it is this server's network.
	w.in.Peers = map[string]bool{"db-prod": false, "backup-1": false}
	w.run(time.Hour)
	w.told()
}

func TestHealth(t *testing.T) {
	w := newWorld(t, probe.Rule{Kind: probe.RuleHealth})
	id := w.start(1, "")
	w.in.Health = map[string]Health{id: {Name: "web", Healthy: true}}
	w.run(10 * time.Minute)
	w.in.Health[id] = Health{Name: "web"}
	w.run(5 * time.Minute)
	w.told("slack bad: web fails its health check / Docker calls it unhealthy.")
	w.in.Health[id] = Health{Name: "web", Healthy: true}
	w.run(5 * time.Minute)
	w.told("slack ok: web is healthy again / It failed its health check for 5 min.")
	if k := w.kinds(); k != "unhealthy healthy" {
		t.Errorf("events: %s", k)
	}
}

func TestConfigChanges(t *testing.T) {
	w := newWorld(t, probe.Rule{Kind: probe.RuleCPU, Value: 90, Minutes: 1})
	w.in.Sample.CPU = 99
	w.run(5 * time.Minute)
	w.sent = nil
	c := *w.j.Config
	c.Rules = nil
	w.j.SetConfig(&c, w.now)
	w.take()
	w.run(time.Hour)
	w.told()
	if a := w.only(); a.Ended == nil {
		t.Errorf("%+v", a)
	}
	// Without any Config it only takes notes.
	j := New(State{}, nil)
	j.Tick(w.in)
	j.Booted(w.now, w.now, w.now, false)
	if len(j.Due(w.now)) != 0 {
		t.Error("told somebody")
	}
}

func TestNotMoreThanSoMany(t *testing.T) {
	var rules []probe.Rule
	for i := range 60 {
		rules = append(rules, probe.Rule{ID: fmt.Sprint("r", i), Kind: probe.RuleCPU, Value: 90, Minutes: 1})
	}
	w := newWorld(t, rules...)
	w.in.Sample.CPU = 99
	w.run(30 * time.Minute)
	if len(w.sent) != 60 && len(w.sent) != maxAnHour {
		t.Errorf("%d messages", len(w.sent))
	}
}

func TestTexts(t *testing.T) {
	for n, want := range map[int64]string{0: "0 bytes", 999: "999 bytes", 1023: "1 KB", 645 * mb: "645 MB", 52 * gb / 10: "5.2 GB", 17 * gb: "17 GB", 1023 * mb: "1 GB", 256 * mb: "256 MB"} {
		if got := size(n); got != want {
			t.Errorf("%d: %s, want %s", n, got, want)
		}
	}
	for d, want := range map[time.Duration]string{time.Second: "1 second", 48 * time.Second: "48 seconds", 90 * time.Second: "1 min", 35 * time.Minute: "35 min", 3 * time.Hour: "3 hours", 50 * time.Hour: "2 days"} {
		if got := long(d); got != want {
			t.Errorf("%s: %s, want %s", d, got, want)
		}
	}
	if role("shop-web-1") != "shop-web" || role("web-blue") != "web" || role("7") != "7" || role("svc.1.k3j8") != "svc" {
		t.Error("role")
	}
	for _, m := range slices.Collect(maps.Values(map[string]string{"a": listed([]string{"a", "b", "c", "d", "e", "f", "g", "h", "i"})})) {
		if m != "a, b, c, d, e, f and 3 more" {
			t.Error(m)
		}
	}
}
