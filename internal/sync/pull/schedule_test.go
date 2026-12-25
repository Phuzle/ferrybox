package pull

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/selfupdate"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
)

func zoneOf(t *testing.T, name string) *time.Location {
	t.Helper()
	z, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

func TestTimingNext(t *testing.T) {
	const layout = "2006-01-02 15:04 -0700"
	for _, c := range []struct {
		name, zone string
		t          Timing
		now        string
		want       []string
	}{
		{"daily, before and after its time", "Asia/Kolkata", Timing{Kind: Daily, At: "03:00"}, "2026-12-23 02:59 +0530",
			[]string{"2026-12-23 03:00 +0530", "2026-12-24 03:00 +0530"}},
		{"weekly over the year's end", "UTC", Timing{Kind: Weekly, At: "23:30", Weekday: "sun"}, "2026-12-27 23:30 +0000",
			[]string{"2027-01-03 23:30 +0000", "2027-01-10 23:30 +0000"}},
		{"02:30 is skipped on 8 March", "America/New_York", Timing{Kind: Daily, At: "02:30"}, "2026-03-07 03:00 -0500",
			[]string{"2026-03-08 03:30 -0400", "2026-03-09 02:30 -0400"}},
		{"01:30 comes twice on 1 November", "America/New_York", Timing{Kind: Daily, At: "01:30"}, "2026-10-31 12:00 -0400",
			[]string{"2026-11-01 01:30 -0400", "2026-11-02 01:30 -0500"}},
		{"between the two 01:30s", "America/New_York", Timing{Kind: Daily, At: "01:30"}, "2026-11-01 01:10 -0500",
			[]string{"2026-11-02 01:30 -0500"}},
		{"weekly on the day that skips it", "Europe/Berlin", Timing{Kind: Weekly, At: "02:00", Weekday: "sun"}, "2026-03-28 12:00 +0100",
			[]string{"2026-03-29 03:00 +0200", "2026-04-05 02:00 +0200"}},
		{"midnight is skipped", "America/Havana", Timing{Kind: Daily, At: "00:00"}, "2026-03-07 12:00 -0500",
			[]string{"2026-03-08 01:00 -0400", "2026-03-09 00:00 -0400"}},
		{"half an hour of daylight saving", "Australia/Lord_Howe", Timing{Kind: Daily, At: "02:15"}, "2026-10-03 12:00 +1030",
			[]string{"2026-10-04 02:45 +1100", "2026-10-05 02:15 +1100"}},
		{"every 6 hours, over a change", "America/New_York", Timing{Kind: EveryHours, Hours: 6}, "2026-03-07 22:00 -0500",
			[]string{"2026-03-08 05:00 -0400", "2026-03-08 11:00 -0400"}},
	} {
		z := zoneOf(t, c.zone)
		now, err := time.Parse(layout, c.now)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range c.want {
			now = c.t.next(now, now, z)
			if got := now.In(z).Format(layout); got != want {
				t.Errorf("%s: %s, want %s", c.name, got, want)
			}
		}
	}
	// A little late keeps the slots; very late does not run twice in a row.
	slot := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	six := Timing{Kind: EveryHours, Hours: 6}
	if got := six.next(slot, slot.Add(20*time.Second), time.UTC); !got.Equal(slot.Add(6 * time.Hour)) {
		t.Errorf("drifted to %s", got)
	}
	if got := six.next(slot, slot.Add(5*time.Hour), time.UTC); !got.Equal(slot.Add(11 * time.Hour)) {
		t.Errorf("after a late start: %s", got)
	}
}

func TestTimingCheck(t *testing.T) {
	const h = 3600
	for _, good := range []Timing{
		{Kind: EveryHours, Hours: 1}, {Kind: EveryHours, Hours: 168, AlertAfter: 169 * h}, {Kind: Daily, At: "00:00", AlertAfter: -1},
		{Kind: Daily, At: "23:59", AlertAfter: 25 * h}, {Kind: Weekly, At: "03:00", Weekday: "sat"}, {Kind: NoTimes, AlertAfter: h},
	} {
		if err := good.check(); err != nil {
			t.Errorf("%+v: %v", good, err)
		}
	}
	for _, bad := range []Timing{
		{}, {Kind: "monthly"}, {Kind: EveryHours}, {Kind: EveryHours, Hours: 169}, {Kind: EveryHours, Hours: 1, At: "03:00"},
		{Kind: Daily}, {Kind: Daily, At: "3:00"}, {Kind: Daily, At: "24:00"}, {Kind: Daily, At: "03:00", Weekday: "sun"},
		{Kind: Daily, At: "03:00", AlertAfter: 24 * h}, {Kind: Daily, At: "03:00", AlertAfter: -2}, {Kind: Daily, At: "03:00", AlertAfter: 1 << 62},
		{Kind: Weekly, At: "03:00"}, {Kind: Weekly, At: "03:00", Weekday: "Sunday"}, {Kind: Weekly, At: "03:00", Weekday: "sun", AlertAfter: 48 * h},
		{Kind: NoTimes}, {Kind: NoTimes, AlertAfter: -1},
	} {
		if err := bad.check(); err == nil {
			t.Errorf("%+v was taken", bad)
		}
	}
}

// clockRig is a rig on a fake clock, whose runs do as the test says.
type clockRig struct {
	*rig
	mu     sync.Mutex
	at     time.Time
	fail   map[string]error         // by job; nil works
	hold   map[string]chan struct{} // a run of the job waits for it
	events []notify.Event
}

func (c *clockRig) Post(_ context.Context, e notify.Event) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, e)
	return nil
}

func (c *clockRig) change(p *Puller) {
	p.Client, p.NoSchedules, p.Notify, p.Zone = []byte("x"), true, c, time.UTC
	p.Now = func() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.at }
	p.pull = func(ctx context.Context, a *active) error {
		c.mu.Lock()
		err, wait := c.fail[a.run.Job], c.hold[a.run.Job]
		c.mu.Unlock()
		if wait != nil {
			select {
			case <-wait:
			case <-ctx.Done():
				return context.Cause(ctx)
			}
		}
		if err == nil {
			a.mu.Lock()
			a.run.Tag = "t"
			a.mu.Unlock()
		}
		return err
	}
}

// newClockRig starts on 1 June 2026, a Monday, at midnight UTC.
func newClockRig(t *testing.T) *clockRig {
	c := &clockRig{at: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), fail: map[string]error{}, hold: map[string]chan struct{}{}}
	c.rig = newRig(t, c.change)
	return c
}

func (c *clockRig) job(tenant, host string, t Timing) Schedule {
	c.t.Helper()
	c.app(host, App{Tenant: tenant, Runtime: RuntimeHost}, tenant, Source{Kind: "folder", Name: "f", Path: "/srv"})
	return c.set(tenant, t)
}

func (c *clockRig) set(tenant string, t Timing) Schedule {
	c.t.Helper()
	s, err := c.SetSchedule(c.ctx, tenant, tenant, t)
	if err != nil {
		c.t.Fatal(err)
	}
	return s
}

// pushed makes a snapshot of pushed/db now, as if its app had sent it.
func (c *clockRig) pushed(tag string) {
	c.t.Helper()
	for _, q := range []string{
		`INSERT INTO sync_jobs (tenant, name, created_at) VALUES ('pushed', 'db', '') ON CONFLICT DO NOTHING`,
		`INSERT INTO sync_snapshots (tenant, job, tag, tag_fold, manifest, committed, committed_ns, files, bytes, blobs, receipt) VALUES ('pushed', 'db', ?1, ?1, '', '', ?2, 0, 0, 0, '')`,
	} {
		args := []any{tag, c.now().UnixNano()}
		if !strings.Contains(q, "?") {
			args = nil
		}
		if _, err := c.st.db.ExecContext(c.ctx, q, args...); err != nil {
			c.t.Fatal(err)
		}
	}
}

// health is what the lists of apps and jobs say of tenant.
func (c *clockRig) health(tenant string) string {
	c.t.Helper()
	c.Sync.Late = c.LateJobs
	mux := http.NewServeMux()
	for _, r := range c.Sync.Routes() {
		mux.Handle(r.Pattern, r.Handler)
	}
	var out string
	for _, path := range []string{"tenants", "jobs"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/v1/sync/"+path, nil))
		type row struct{ Name, Tenant, Health string }
		var list struct{ Tenants, Jobs []row }
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
			c.t.Fatalf("%v: %s", err, w.Body)
		}
		for _, e := range append(list.Tenants, list.Jobs...) {
			if e.Name == tenant || e.Tenant == tenant {
				out += path + ":" + e.Health + " "
			}
		}
	}
	return out
}

func (c *clockRig) with(f func()) { c.mu.Lock(); defer c.mu.Unlock(); f() }

// tick is one look at the schedules; the runs it starts end, but for those
// that are held.
func (c *clockRig) tick() {
	c.t.Helper()
	if err := c.step(c.ctx); err != nil {
		c.t.Fatal(err)
	}
	eventually(c.t, "the runs end", func() bool {
		c.Puller.mu.Lock()
		defer c.Puller.mu.Unlock()
		n := 0
		c.with(func() {
			for _, a := range c.active {
				if c.hold[a.run.Job] == nil {
					n++
				}
			}
		})
		return n == 0
	})
}

// ended waits until job has no run that counts: a little after its row says
// that it ended. (The daemon's loop is woken then.)
func (c *clockRig) ended(job string) {
	c.t.Helper()
	eventually(c.t, "the run of "+job+" ends", func() bool {
		c.Puller.mu.Lock()
		defer c.Puller.mu.Unlock()
		for _, a := range c.active {
			if a.job == job+"/"+job {
				return false
			}
		}
		return true
	})
}

// pass lets d go by with the daemon awake. It ticks when something is due,
// a minute after a run, and else every quarter of an hour, as if it had
// ticked all along: a tick a minute takes minutes with -race.
func (c *clockRig) pass(d time.Duration) {
	c.t.Helper()
	ran := -1 // first a minute: something may be due already
	for end := c.now().Add(d); c.now().Before(end); {
		now := c.now()
		at := now.Add(15 * time.Minute)
		list, err := c.st.plans(c.ctx, "", "")
		if err != nil {
			c.t.Fatal(err)
		}
		for _, p := range list {
			if due := p.due(); due.After(now) && due.Before(at) {
				at = due
			}
		}
		if n := len(c.runs("")); n != ran {
			ran, at = n, now.Add(time.Minute)
		}
		if at.After(end) {
			at = end
		}
		c.with(func() { c.at = at })
		c.Puller.schedMu.Lock()
		c.lastTick = at.Add(-tickEvery)
		c.Puller.schedMu.Unlock()
		c.tick()
	}
}

// sleep lets d go by without a tick, then ticks once.
func (c *clockRig) sleep(d time.Duration) {
	c.t.Helper()
	c.with(func() { c.at = c.at.Add(d) })
	c.tick()
}

// runs is what ran, oldest first.
func (c *clockRig) runs(tenant string) []Run {
	c.t.Helper()
	l, err := c.st.Runs(c.ctx, tenant, "", 0, 500)
	if err != nil {
		c.t.Fatal(err)
	}
	slices.Reverse(l)
	return l
}

func (c *clockRig) wantStarts(tenant string, want ...string) {
	c.t.Helper()
	var got []string
	for _, r := range c.runs(tenant) {
		got = append(got, parseStamp(r.Started).Format("2 15:04"))
	}
	if !slices.Equal(got, want) {
		c.t.Fatalf("%s started at %q, want %q", tenant, got, want)
	}
}

func (c *clockRig) wantEvents(want ...notify.Kind) {
	c.t.Helper()
	var got []notify.Kind
	c.with(func() {
		for _, e := range c.events {
			got = append(got, e.Kind)
		}
	})
	if !slices.Equal(got, want) {
		c.t.Fatalf("events %q, want %q", got, want)
	}
}

func (c *clockRig) get(tenant string) Schedule {
	c.t.Helper()
	s, err := c.Schedule(c.ctx, tenant, tenant)
	if err != nil {
		c.t.Fatal(err)
	}
	return s
}

var unreachable = &Error{Code: CodeUnreachable, Message: "no route"}

func TestScheduleSleepAndWake(t *testing.T) {
	c := newClockRig(t)
	if s := c.job("a", "one", Timing{Kind: Daily, At: "03:00"}); s.State != ScheduleWaiting || s.Next != "2026-06-01T03:00:00.000Z" || s.AlertAfterSeconds != 48*3600 {
		t.Fatalf("%+v", s)
	}
	c.job("h", "two", Timing{Kind: EveryHours, Hours: 6}) // no backup yet: starts now
	c.pass(12*time.Hour + time.Minute)
	c.wantStarts("a", "1 03:00")
	c.wantStarts("h", "1 00:01", "1 06:00", "1 12:00")
	// Four nights asleep: one run each, then the usual times.
	c.sleep(4*24*time.Hour - 2*time.Hour) // 10:01 on the 5th
	c.wantStarts("a", "1 03:00", "5 10:01")
	c.wantStarts("h", "1 00:01", "1 06:00", "1 12:00", "5 10:01")
	c.pass(18 * time.Hour)
	c.wantStarts("a", "1 03:00", "5 10:01", "6 03:00")
	c.wantStarts("h", "1 00:01", "1 06:00", "1 12:00", "5 10:01", "5 16:01", "5 22:01", "6 04:01")
	// The nights asleep were over two days, but the backup came first.
	c.wantEvents()
	for _, r := range c.runs("") {
		if r.Trigger != TriggerSchedule || r.Attempt != 1 || r.State != StateDone {
			t.Errorf("%+v", r)
		}
	}
}

// The same while ferrybox was off, and a run it was cut off in.
func TestScheduleRestart(t *testing.T) {
	c := newClockRig(t)
	c.job("a", "one", Timing{Kind: Daily, At: "03:00"})
	c.with(func() { c.hold["a"] = make(chan struct{}) })
	c.pass(3 * time.Hour)
	if s := c.get("a"); s.State != ScheduleRunning {
		t.Fatalf("%+v", s)
	}
	// The daemon dies: the row still says running.
	if err := c.d.Shutdown(c.ctx); err != nil {
		t.Fatal(err)
	}
	c.with(func() { c.hold["a"] = nil; c.at = c.at.Add(time.Minute) })
	c.rig.start(c.change)
	if s := c.get("a"); s.State != ScheduleQueued {
		t.Fatalf("after a restart: %+v", s)
	}
	c.tick()
	c.wantStarts("a", "1 03:00", "1 03:01")
	if r := c.runs("a"); r[0].State != StateInterrupted || r[1].State != StateDone || r[1].Attempt != 2 {
		t.Errorf("%+v", r)
	}
	// A crash leaves a running row, which the next start closes and plans.
	if _, err := c.st.begin(c.ctx, Run{Tenant: "a", Job: "a", Trigger: TriggerSchedule, Attempt: 1, Mode: modeClient}); err != nil {
		t.Fatal(err)
	}
	c.d.Shutdown(c.ctx)
	c.with(func() { c.at = c.at.Add(3 * 24 * time.Hour) })
	c.rig.start(c.change)
	c.tick()
	c.tick()
	c.wantStarts("a", "1 03:00", "1 03:01", "1 03:01", "4 03:01")
	c.wantEvents()
}

func TestScheduleOverDaylightSaving(t *testing.T) {
	c := newClockRig(t)
	c.Zone = zoneOf(t, "America/New_York")
	c.with(func() { c.at = time.Date(2026, 3, 7, 17, 0, 0, 0, time.UTC) })
	c.job("a", "one", Timing{Kind: Daily, At: "02:30"})
	c.pass(48 * time.Hour)
	c.wantStarts("a", "8 07:30", "9 06:30") // 03:30 and 02:30 there
	c.with(func() { c.at = time.Date(2026, 10, 31, 17, 0, 0, 0, time.UTC) })
	c.set("a", Timing{Kind: Daily, At: "01:30"})
	c.pass(48 * time.Hour)
	c.wantStarts("a", "8 07:30", "9 06:30", "1 05:30", "2 06:30") // once on the day with two 01:30
}

// The times follow the user to another time zone. A run that is planned
// sooner than the first one there still goes ahead.
func TestScheduleTravels(t *testing.T) {
	c := newClockRig(t)
	c.Zone = zoneOf(t, "Asia/Kolkata")
	c.job("a", "one", Timing{Kind: Daily, At: "03:00"})
	c.pass(24 * time.Hour)
	c.wantStarts("a", "1 21:30")
	c.Zone = zoneOf(t, "Europe/London")
	c.pass(48 * time.Hour)
	c.wantStarts("a", "1 21:30", "2 02:00", "3 02:00")
	c.Zone = zoneOf(t, "Asia/Kolkata")
	c.pass(48 * time.Hour)
	c.wantStarts("a", "1 21:30", "2 02:00", "3 02:00", "4 02:00", "4 21:30", "5 21:30")
}

func TestLocalZone(t *testing.T) {
	t.Setenv("TZ", "") // so that it is put back
	os.Unsetenv("TZ")
	file := filepath.Join(t.TempDir(), "localtime")
	offset := func() int {
		_, s := time.Unix(0, 0).In(localZone(file)).Zone()
		return s
	}
	for _, want := range []int{5*3600 + 1800, -4 * 3600} {
		// The smallest zone file: one kind of time, called XXX.
		data := append([]byte("TZif"), make([]byte, 16+4*4)...)
		data = append(data, 0, 0, 0, 1, 0, 0, 0, 4)
		data = binary.BigEndian.AppendUint32(data, uint32(int32(want)))
		data = append(data, 0, 0, 'X', 'X', 'X', 0)
		if err := os.WriteFile(file, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := offset(); got != want {
			t.Errorf("%d seconds from UTC, want %d", got, want)
		}
	}
	t.Setenv("TZ", "UTC") // the user's own choice
	if localZone(file) != time.Local {
		t.Error("TZ was passed over")
	}
	os.Unsetenv("TZ")
	if err := os.WriteFile(file, []byte("no zone"), 0o600); err != nil {
		t.Fatal(err)
	}
	if localZone(file) != time.Local {
		t.Error("a broken file was not passed over")
	}
}

func TestScheduleRetries(t *testing.T) {
	c := newClockRig(t)
	c.with(func() { c.fail["a"], c.fail["b"] = unreachable, &Error{Code: CodeHostKey, Message: "new host key"} })
	c.job("a", "one", Timing{Kind: Daily, At: "03:00"})
	c.job("b", "two", Timing{Kind: Daily, At: "03:00"})
	c.pass(3*time.Hour + time.Minute)
	c.wantStarts("a", "1 03:00", "1 03:01")
	if s := c.get("a"); s.State != ScheduleRetrying || s.Attempt != 3 || s.RetryAt != "2026-06-01T03:06:00.000Z" || s.Failing {
		t.Errorf("%+v", s)
	}
	c.wantEvents(notify.SyncBackupFailed) // b's, which another try cannot help
	c.pass(3 * time.Hour)
	c.wantStarts("a", "1 03:00", "1 03:01", "1 03:06", "1 03:21", "1 04:21")
	c.wantStarts("b", "1 03:00")
	c.wantEvents(notify.SyncBackupFailed, notify.SyncBackupFailed)
	if e := c.events[1]; e.Title != "Backup of a/a failed" || e.Body != "no route (tried 5 times)" || e.Link != "/sync/apps/a" || e.Key != "sync:a/a" {
		t.Errorf("%+v", e)
	}
	if s := c.get("a"); s.State != ScheduleWaiting || !s.Failing || s.Attempt != 0 {
		t.Errorf("%+v", s)
	}
	// The next night starts over, and is not told again. Then it works.
	c.pass(24 * time.Hour)
	if r := c.runs("a"); len(r) != 10 || r[5].Attempt != 1 || r[9].Attempt != 5 {
		t.Fatalf("%d runs", len(r))
	}
	c.wantEvents(notify.SyncBackupFailed, notify.SyncBackupFailed)
	c.with(func() { delete(c.fail, "a") })
	c.pass(24 * time.Hour)
	if s := c.get("a"); s.Failing || s.Late {
		t.Errorf("%+v", s)
	}
	last := c.events[len(c.events)-1]
	if last.Kind != notify.SyncBackupRecovered || last.Severity != notify.Success {
		t.Errorf("%+v", last)
	}
}

func TestScheduleRetryStops(t *testing.T) {
	c := newClockRig(t)
	c.with(func() { c.fail["a"] = unreachable })
	c.job("a", "one", Timing{Kind: EveryHours, Hours: 1})
	c.pass(time.Minute)
	c.wantStarts("a", "1 00:01")
	// By hand, it works: no more tries.
	c.with(func() { delete(c.fail, "a") })
	c.pull("a", "a", TriggerManual)
	c.ended("a")
	c.pass(50 * time.Minute)
	c.wantStarts("a", "1 00:01", "1 00:01")
	// A run by hand that fails is not tried again, and is no news.
	c.with(func() { c.fail["a"] = unreachable })
	c.pull("a", "a", TriggerManual)
	c.ended("a")
	c.pass(5 * time.Minute)
	c.wantStarts("a", "1 00:01", "1 00:01", "1 00:51")
	c.wantEvents()
	// The next slot comes before the long wait is over: a new first try.
	c.pass(2 * time.Hour)
	var attempts []int
	for _, r := range c.runs("a")[3:] {
		attempts = append(attempts, r.Attempt)
	}
	if !slices.Equal(attempts, []int{1, 2, 3, 4, 1, 2, 3, 4}) {
		t.Errorf("attempts %v", attempts)
	}
	// A cancelled run is left until its next time.
	n := len(c.runs("a"))
	c.with(func() { c.hold["a"] = make(chan struct{}) })
	c.pass(10 * time.Minute)
	for c.get("a").State != ScheduleRunning {
		c.pass(time.Minute)
	}
	r := c.runs("a")
	if err := c.Cancel(c.ctx, r[len(r)-1].ID); err != nil {
		t.Fatal(err)
	}
	c.with(func() { c.hold["a"] = nil })
	c.pass(20 * time.Minute)
	if got := len(c.runs("a")); got != n+1 {
		t.Errorf("%d runs after a cancel, want %d", got, n+1)
	}
}

func TestScheduleOverlap(t *testing.T) {
	c := newClockRig(t)
	c.with(func() {
		for _, j := range []string{"a", "b", "c", "d", "e"} {
			c.hold[j] = make(chan struct{})
		}
	})
	three := Timing{Kind: Daily, At: "03:00"}
	c.job("a", "one", three)
	c.job("b", "one", three) // the same host as a
	c.job("c", "two", three)
	c.job("d", "three", three)
	c.job("e", "four", three) // one too many
	started := func() string {
		var s string
		for _, r := range c.runs("") {
			s += r.Tenant
		}
		return s
	}
	c.pass(3*time.Hour + 5*time.Minute)
	if got := started(); got != "acd" {
		t.Fatalf("%q run at once", got)
	}
	if b, e := c.get("b"), c.get("e"); b.State != ScheduleQueued || e.State != ScheduleQueued || b.Next != "2026-06-01T03:00:00.000Z" {
		t.Errorf("%+v %+v", b, e)
	}
	release := func(j string) {
		c.with(func() { close(c.hold[j]); c.hold[j] = nil })
		c.ended(j)
		c.tick()
	}
	release("c")
	if got := started(); got != "acde" {
		t.Fatalf("%q", got)
	}
	release("a")
	if got := started(); got != "acdeb" {
		t.Fatalf("%q", got)
	}
	// Run now is not held up, but one job never runs twice at once.
	c.with(func() { c.hold["c"] = make(chan struct{}) })
	c.begin("c", "c", TriggerManual)
	if _, err := c.StartRun(c.ctx, "c", "c", TriggerManual, 1); err != ErrRunning {
		t.Errorf("%v", err)
	}
	// c is still being backed up by hand when its time comes, a day later.
	c.sleep(24 * time.Hour)
	if s := c.get("c"); s.State != ScheduleRunning {
		t.Errorf("%+v", s)
	}
	n := len(c.runs("c"))
	c.with(func() { close(c.hold["c"]); c.hold["c"] = nil })
	c.ended("c")
	c.tick()
	if got := len(c.runs("c")); got != n {
		t.Errorf("a backup that had just been made was made again")
	}
	if s := c.get("c"); s.Next != "2026-06-03T03:00:00.000Z" {
		t.Errorf("%+v", s)
	}
}

func TestLateAlerts(t *testing.T) {
	c := newClockRig(t)
	c.job("a", "one", Timing{Kind: Daily, At: "03:00"})
	c.pass(4 * time.Hour)
	c.with(func() { c.fail["a"] = &Error{Code: CodeAuth, Message: "Permission denied"} })
	c.pass(47 * time.Hour)
	c.wantEvents(notify.SyncBackupFailed)
	late, err := c.LateJobs(c.ctx)
	if err != nil || len(late) != 0 {
		t.Fatal(late, err)
	}
	c.pass(time.Hour + time.Minute) // the minute is for the run of 03:00 to end
	c.wantEvents(notify.SyncBackupFailed, notify.SyncBackupLate)
	if e := c.events[1]; e.Body != "The last good backup is from 1 June 03:00. The last try failed: Permission denied" || e.Severity != notify.Error {
		t.Errorf("%+v", e)
	}
	if late, _ := c.LateJobs(c.ctx); !late["a/a"] {
		t.Error("not late")
	}
	if h := c.health("a"); h != "tenants:late " { // the job has no snapshot in this test
		t.Error(h)
	}
	if s := c.get("a"); !s.Late || s.LateSince != "2026-06-03T03:01:00.000Z" || s.LastGood != "2026-06-01T03:00:00.000Z" {
		t.Errorf("%+v", s)
	}
	c.pass(30 * time.Hour) // once is enough
	c.with(func() { delete(c.fail, "a") })
	c.pass(24 * time.Hour)
	c.wantEvents(notify.SyncBackupFailed, notify.SyncBackupLate, notify.SyncBackupRecovered)
	if s := c.get("a"); s.Late || s.Failing {
		t.Errorf("%+v", s)
	}
}

// Waking up after a week: not late before a backup was tried, or an hour.
func TestLateAfterSleep(t *testing.T) {
	c := newClockRig(t)
	c.job("a", "one", Timing{Kind: Daily, At: "03:00"})
	c.pass(4 * time.Hour)
	c.with(func() { c.fail["a"] = unreachable })
	c.sleep(7 * 24 * time.Hour)
	c.wantEvents()
	c.pass(2 * time.Minute) // two tries have failed
	c.wantEvents(notify.SyncBackupLate)

	// One its app sends: nothing can be tried, so an hour.
	if err := c.addTenant(c.ctx, "pushed"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetSchedule(c.ctx, "pushed", "db", Timing{Kind: NoTimes, AlertAfter: 3 * 3600}); err == nil {
		t.Error("a job that does not exist was scheduled")
	}
	c.pushed("one")
	if _, err := c.SetSchedule(c.ctx, "pushed", "db", Timing{Kind: Daily, At: "03:00"}); err == nil {
		t.Error("a job its app sends was given times")
	}
	if s, err := c.SetSchedule(c.ctx, "pushed", "db", Timing{Kind: NoTimes, AlertAfter: 3 * 3600}); err != nil || s.State != ScheduleNone || s.Next != "" {
		t.Fatalf("%+v %v", s, err)
	}
	c.with(func() { delete(c.fail, "a"); c.events = nil })
	c.sleep(5 * time.Hour)
	c.pass(59 * time.Minute)
	c.wantEvents(notify.SyncBackupRecovered) // a's
	c.pass(time.Minute)
	c.wantEvents(notify.SyncBackupRecovered, notify.SyncBackupLate)
	if h := c.health("pushed"); h != "tenants:late jobs:late " {
		t.Error(h)
	}
	c.pass(time.Minute)
	c.pushed("two")
	c.pass(time.Minute)
	c.wantEvents(notify.SyncBackupRecovered, notify.SyncBackupLate, notify.SyncBackupRecovered)
	if s, _ := c.Schedule(c.ctx, "pushed", "db"); s.Late || len(c.runs("pushed")) != 0 {
		t.Errorf("%+v", s)
	}
}

func TestSchedulePause(t *testing.T) {
	c := newClockRig(t)
	c.with(func() { c.fail["a"] = unreachable })
	c.job("a", "one", Timing{Kind: Daily, At: "03:00"})
	c.pass(3 * time.Hour)
	s, err := c.Pause(c.ctx, "a", "a", true)
	if err != nil || s.State != SchedulePaused || s.Next != "" || s.RetryAt != "" {
		t.Fatalf("%+v %v", s, err)
	}
	c.pass(72 * time.Hour)
	c.wantStarts("a", "1 03:00")
	c.set("a", Timing{Kind: Daily, At: "05:00"}) // stays paused
	if s := c.get("a"); s.State != SchedulePaused {
		t.Errorf("%+v", s)
	}
	if s, err = c.Pause(c.ctx, "a", "a", false); err != nil || s.State != ScheduleWaiting || s.Next != "2026-06-04T05:00:00.000Z" {
		t.Fatalf("%+v %v", s, err)
	}
	c.with(func() { delete(c.fail, "a") })
	c.pass(3 * time.Hour)
	c.wantStarts("a", "1 03:00", "4 05:00")
	c.wantEvents()
	// A disabled app: the same.
	if err := c.Sync.Store().SetTenantDisabled(c.ctx, "a", true); err != nil {
		t.Fatal(err)
	}
	c.pass(72 * time.Hour)
	if s := c.get("a"); s.State != ScheduleDisabled || len(c.runs("a")) != 2 {
		t.Errorf("%+v", s)
	}
	c.wantEvents()
}

// What gets no backup now is neither failing nor late, and that is no news.
func TestSchedulePausedOrDisabledIsNotFailing(t *testing.T) {
	c := newClockRig(t)
	c.with(func() { c.fail["a"] = &Error{Code: CodeAuth, Message: "denied"} })
	c.job("a", "one", Timing{Kind: Daily, At: "03:00"})
	c.pass(49 * time.Hour)
	want := func(state string, bad bool) {
		t.Helper()
		if s := c.get("a"); s.State != state || s.Failing != bad || s.Late != bad || (s.FailingSince != "") != bad {
			t.Fatalf("%+v, want %s, failing and late %v", s, state, bad)
		}
	}
	want(ScheduleWaiting, true)
	c.with(func() { c.events = nil })
	disable := func(off bool) {
		t.Helper()
		if err := c.Sync.Store().SetTenantDisabled(c.ctx, "a", off); err != nil {
			t.Fatal(err)
		}
		c.pass(time.Minute)
	}
	disable(true)
	want(ScheduleDisabled, false)
	c.wantEvents()

	// Failing alone, for both.
	for _, off := range []struct{ set, state string }{{"paused = 0", ScheduleDisabled}, {"paused = 1", SchedulePaused}} {
		if _, err := c.st.db.ExecContext(c.ctx, `UPDATE sync_schedules SET late_at = '', failing_at = ?, `+off.set, stampOf(c.now())); err != nil {
			t.Fatal(err)
		}
		disable(off.state == ScheduleDisabled)
		want(off.state, false)
	}
	c.wantEvents()
}

// A slot whose run could not start just then stays due, also when the same
// look finds the job late and saves that.
func TestScheduleKeepsASlotItCouldNotStart(t *testing.T) {
	c := newClockRig(t)
	c.job("a", "one", Timing{Kind: Daily, At: "03:00"})
	c.pass(4 * time.Hour)
	c.with(func() { c.fail["a"] = &Error{Code: CodeAuth, Message: "denied"} })
	c.pass(47*time.Hour - time.Minute) // 02:59 on the 3rd; late at 03:00
	c.wantStarts("a", "1 03:00", "2 03:00")
	c.with(func() { delete(c.fail, "a") })
	svc := c.Sync
	c.Sync = &syncapi.Service{} // not started, as while ferrybox stops
	c.pass(time.Minute)
	c.Sync = svc
	c.wantEvents(notify.SyncBackupFailed, notify.SyncBackupLate)
	if s := c.get("a"); !s.Late || s.Next != "2026-06-03T03:00:00.000Z" {
		t.Errorf("%+v", s)
	}
	c.pass(time.Minute)
	c.wantStarts("a", "1 03:00", "2 03:00", "3 03:01")
}

// A run that cannot even start is a failed run, and is told.
func TestScheduleCannotStart(t *testing.T) {
	c := newClockRig(t)
	c.job("a", "one", Timing{Kind: Daily, At: "03:00"})
	c.Client = nil
	c.pass(3*time.Hour + 5*time.Minute)
	r := c.runs("a")
	if len(r) != 1 || r[0].State != StateFailed || r[0].Code != CodeConfig || !strings.Contains(c.logOf(r[0].ID), "without the pull client") {
		t.Errorf("%+v", r)
	}
	c.wantEvents(notify.SyncBackupFailed)
}

// A clock that was years ahead leaves no job waiting for years.
func TestScheduleClockSetBack(t *testing.T) {
	c := newClockRig(t)
	now := c.at
	c.with(func() { c.at = now.AddDate(4, 0, 0) })
	c.job("a", "one", Timing{Kind: Daily, At: "03:00"})
	c.job("h", "two", Timing{Kind: EveryHours, Hours: 6})
	if err := c.addTenant(c.ctx, "pushed"); err != nil {
		t.Fatal(err)
	}
	c.pushed("then")
	if _, err := c.SetSchedule(c.ctx, "pushed", "db", Timing{Kind: NoTimes, AlertAfter: 3600}); err != nil {
		t.Fatal(err)
	}
	c.tick()
	c.with(func() { c.at = now })
	c.pass(7 * time.Hour)
	if a, h := len(c.runs("a")), len(c.runs("h")); a != 1 || h != 2 {
		t.Errorf("%d and %d runs", a, h)
	}
	if s, err := c.Schedule(c.ctx, "pushed", "db"); err != nil || !s.Late || s.LastGood != "" {
		t.Errorf("%+v %v", s, err)
	}
	// Backups "from" then do not hide that there is none now.
	c.with(func() { c.fail["h"] = &Error{Code: CodeAuth, Message: "denied"} })
	c.pass(50 * time.Hour)
	if s := c.get("h"); !s.Late {
		t.Errorf("%+v", s)
	}
	c.with(func() { delete(c.fail, "h") })
	c.pass(7 * time.Hour)
	if s := c.get("h"); s.Late || s.Failing {
		t.Errorf("%+v", s)
	}
}

func TestScheduleGoesWithItsJob(t *testing.T) {
	c := newClockRig(t)
	for _, n := range []string{"a", "b", "d"} {
		c.job(n, "one", Timing{Kind: Daily, At: "03:00"})
	}
	if err := c.st.RemoveJob(c.ctx, "a", "a"); err != nil {
		t.Fatal(err)
	}
	if err := c.st.RemoveApp(c.ctx, "b"); err != nil {
		t.Fatal(err)
	}
	if err := c.st.RemoveSchedule(c.ctx, "d", "d"); err != nil {
		t.Fatal(err)
	}
	if l, err := c.Schedules(c.ctx); err != nil || len(l) != 0 {
		t.Errorf("%+v %v", l, err)
	}
	c.pass(4 * time.Hour)
	if r := c.runs(""); len(r) != 0 {
		t.Errorf("%+v", r)
	}
}

// A restart into a new version waits for a scheduled backup.
func TestSelfUpdateWaitsForAScheduledPull(t *testing.T) {
	c := newClockRig(t)
	busy := selfupdate.ActivityBusy(c.Puller)
	c.with(func() { c.hold["a"] = make(chan struct{}) })
	c.job("a", "one", Timing{Kind: Daily, At: "03:00"})
	c.pass(2 * time.Hour)
	if b := busy.Busy(); len(b) != 0 {
		t.Errorf("waits for %q before anything runs", b)
	}
	c.pass(time.Hour)
	if b := busy.Busy(); !slices.Equal(b, []string{"Back up a/a"}) {
		t.Errorf("waits for %q", b)
	}
	c.with(func() { close(c.hold["a"]); c.hold["a"] = nil })
	eventually(t, "nothing to wait for", func() bool { return len(busy.Busy()) == 0 })
}

// The loop itself, on the real clock.
func TestScheduleLoop(t *testing.T) {
	r := newRig(t, func(p *Puller) {
		p.Client = []byte("x")
		p.pull = func(_ context.Context, a *active) error { a.mu.Lock(); a.run.Tag = "t"; a.mu.Unlock(); return nil }
	})
	r.app("one", App{Tenant: "a", Runtime: RuntimeHost}, "a", Source{Kind: "folder", Name: "f", Path: "/srv"})
	if _, err := r.SetSchedule(r.ctx, "a", "a", Timing{Kind: EveryHours, Hours: 1}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the first run", func() bool {
		s, err := r.Schedule(r.ctx, "a", "a")
		return err == nil && s.LastGood != "" && s.State == ScheduleWaiting
	})
}

func TestScheduleAPI(t *testing.T) {
	c := newClockRig(t)
	c.app("one", App{Tenant: "a", Runtime: RuntimeHost}, "a", Source{Kind: "folder", Name: "f", Path: "/srv"})
	mux := http.NewServeMux()
	for _, r := range c.Routes() {
		if strings.Contains(r.Pattern, "/schedules") && r.SocketOnly {
			t.Errorf("%s is socket-only", r.Pattern)
		}
		mux.Handle(r.Pattern, r.Handler)
	}
	do := func(method, path, body string, want int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		out := map[string]any{}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	const at = "/v1/sync/schedules/a/a"
	s := do("PUT", at, `{"kind":"weekly","at":"03:00","weekday":"sun","alertAfter":0}`, 200)
	if s["next"] != "2026-06-07T03:00:00.000Z" || s["state"] != "waiting" || s["alertAfterSeconds"] != float64(8*24*3600) || s["late"] != false {
		t.Errorf("%v", s)
	}
	do("PUT", at, `{"kind":"daily","at":"03:00","weekday":"sun"}`, 400)
	do("PUT", at, `{"kind":"daily","at":"03:00","paused":true}`, 400)
	do("PUT", "/v1/sync/schedules/a/none", `{"kind":"daily","at":"03:00"}`, 404)
	do("PUT", "/v1/sync/schedules/A/a", `{"kind":"daily","at":"03:00"}`, 400)
	if s := do("POST", at+"/pause", "", 200); s["state"] != "paused" {
		t.Errorf("%v", s)
	}
	do("POST", at+"/resume", "", 200)
	job := do("GET", "/v1/sync/pulls", "", 200)["apps"].([]any)[0].(map[string]any)["jobs"].([]any)[0].(map[string]any)
	if job["schedule"].(map[string]any)["kind"] != "weekly" {
		t.Errorf("%v", job)
	}
	do("DELETE", at, "", 200)
	do("DELETE", at, "", 404)
	do("POST", at+"/pause", "", 404)
	if l := do("GET", "/v1/sync/schedules", "", 200)["schedules"].([]any); len(l) != 0 {
		t.Errorf("%v", l)
	}
}
