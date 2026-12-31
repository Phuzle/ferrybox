package docker

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"
)

func TestPack(t *testing.T) {
	in := []point{{}, newPoint(sample{cpu: 12.345, memory: 5 << 20, in: 100, out: 3}), {}, newPoint(sample{memory: 1 << 20}), newPoint(sample{cpu: 800, memory: 9 << 30, in: 1e9}), {}}
	in[4].cpuMax += 7
	in[4].memMax += 9
	got := unpack(pack(in, true), len(in), true)
	for i := range in {
		if got[i] != in[i] {
			t.Errorf("%d: %+v, want %+v", i, got[i], in[i])
		}
	}
	b := pack(in, false)
	for n := range b { // cut short: no panic, and nothing made up
		for i, p := range unpack(b[:n], len(in), false) {
			if p.ok && (p.cpu != in[i].cpu || p.mem != in[i].mem) {
				t.Errorf("cut at %d: point %d = %+v", n, i, p)
			}
		}
	}
	m := merge([]point{{ok: true, cpu: 10, cpuMax: 50, mem: 100, memMax: 100}, {}, {ok: true, cpu: 20, cpuMax: 20, mem: 200, memMax: 900}})
	if m != (point{ok: true, cpu: 15, cpuMax: 50, mem: 150, memMax: 900}) {
		t.Errorf("merge = %+v", m)
	}
}

func TestLastReading(t *testing.T) {
	c := &clock{time.Date(2026, 6, 1, 6, 0, 25, 0, time.UTC)}
	st := testStore(t, c.now)
	is := func(want time.Time) {
		t.Helper()
		if got, err := lastReading(context.Background(), st.conn); err != nil || !got.Equal(want) {
			t.Errorf("%s %v, want %s", got, err, want)
		}
	}
	is(time.Time{})
	st.add("web", c.at, sample{memory: 1})
	st.add("db", c.at.Add(12*time.Second), sample{memory: 1})
	if err := st.flush(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	is(c.at.Add(5 * time.Second))
	if _, err := st.conn.Exec(`DELETE FROM docker_detail`); err != nil {
		t.Fatal(err)
	}
	is(c.at.Truncate(time.Hour))
}

type clock struct{ at time.Time }

func (c *clock) now() time.Time { return c.at }

func values(v []*float64) (n int, sum float64) {
	for _, p := range v {
		if p != nil {
			n++
			sum += *p
		}
	}
	return n, sum
}

// Five hours at 10 percent with a hole of 30 minutes: every span has the
// hole, or the right average, and none a value that was not measured.
func TestHistoryKeepsHoles(t *testing.T) {
	c := &clock{time.Date(2026, 6, 1, 6, 0, 5, 0, time.UTC)}
	start := c.at
	st := testStore(t, c.now)
	ctx := context.Background()
	hole := func(at time.Time) bool { m := at.Sub(start); return m >= 100*time.Minute && m < 130*time.Minute }
	for ; c.at.Sub(start) < 5*time.Hour; c.at = c.at.Add(slotLength) {
		if !hole(c.at) {
			st.add("web", c.at, sample{cpu: 10, memory: 100 << 20, in: 50, out: 5})
			if c.at.Second() == 5 {
				st.add(machineName, c.at, sample{cpu: 20, memory: 1 << 30})
			}
		}
		if c.at.Second() == 55 {
			if err := st.flush(ctx, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, x := range []struct {
		span   string
		filled int // steps with a value
	}{{"1h", 360}, {"24h", 54}, {"7d", 9}, {"30d", 3}, {"1y", 1}} {
		p, _ := spanNamed(x.span)
		s, err := st.series(ctx, "web", p)
		if err != nil {
			t.Fatal(err)
		}
		n, sum := values(s.CPU)
		if len(s.CPU) != p.n || n < x.filled-1 || n > x.filled+1 || sum/float64(n) != 10 {
			t.Errorf("%s: %d of %d, average %v; want %d", x.span, n, len(s.CPU), sum/float64(n), x.filled)
		}
		for i, v := range s.CPU {
			from := s.From.Add(time.Duration(i) * p.step)
			if v != nil && hole(from) && hole(from.Add(p.step-time.Second)) {
				t.Errorf("%s: a value in the hole, at %s", x.span, from)
			}
		}
		if _, sum := values(s.Memory); sum/float64(n) != 100<<20 {
			t.Errorf("%s: memory %v", x.span, sum/float64(n))
		}
		if _, sum := values(s.NetIn); sum/float64(n) != 50 {
			t.Errorf("%s: network %v", x.span, sum/float64(n))
		}
	}
	p, _ := spanNamed("1h")
	s, err := st.series(ctx, machineName, p)
	if n, _ := values(s.CPU); err != nil || s.Step != 60 || n < 59 || s.NetIn != nil {
		t.Errorf("machine: %d of %d s, %v", n, s.Step, err)
	}
	if _, err := st.series(ctx, "nope", p); err != errNoSeries {
		t.Errorf("err = %v", err)
	}
}

// A minute that is written twice, as when ferrybox starts again in it, keeps
// both halves; so does an hour that was over while it was off.
func TestHistoryOverRestart(t *testing.T) {
	c := &clock{time.Date(2026, 6, 1, 6, 10, 5, 0, time.UTC)}
	first := testStore(t, c.now)
	ctx := context.Background()
	first.add("web", c.at, sample{cpu: 10, memory: 900 << 20})
	if err := first.flush(ctx, true); err != nil {
		t.Fatal(err)
	}
	c.at = c.at.Add(30 * time.Second)
	second := newStore(first.conn, c.now)
	second.add("web", c.at, sample{cpu: 30, memory: 100 << 20})
	p, _ := spanNamed("1h")
	for _, when := range []string{"waiting", "written"} {
		s, err := second.series(ctx, "web", p)
		if n, sum := values(s.CPU); err != nil || n != 2 || sum != 40 {
			t.Errorf("%s: %d, %v, %v", when, n, sum, err)
		}
		if err := second.flush(ctx, true); err != nil {
			t.Fatal(err)
		}
	}
	c.at = c.at.Add(5 * time.Hour)
	third := newStore(first.conn, c.now)
	if err := third.flush(ctx, false); err != nil {
		t.Fatal(err)
	}
	var cpu, most int64
	if err := third.conn.QueryRow(`SELECT cpu, mem_max FROM docker_hours`).Scan(&cpu, &most); err != nil || cpu != 2000 || most != 900<<10 {
		t.Errorf("hour = %d, %d, %v", cpu, most, err)
	}
	if peaks, err := third.peaks(ctx); err != nil || peaks["web"] != 900<<20 {
		t.Errorf("peaks = %v, %v", peaks, err)
	}
	p, _ = spanNamed("30d")
	if s, err := third.series(ctx, "web", p); err != nil {
		t.Error(err)
	} else if n, sum := values(s.CPU); n != 1 || sum != 20 {
		t.Errorf("30d: %d, %v", n, sum)
	}
}

// Old rows go, and none before it is in the coarser tables.
func TestHistoryPrunes(t *testing.T) {
	c := &clock{time.Date(2026, 6, 1, 6, 0, 5, 0, time.UTC)}
	st := testStore(t, c.now)
	ctx := context.Background()
	rows := func(table string) (n int) {
		t.Helper()
		if err := st.conn.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for range 90 {
		st.add("web", c.at, sample{cpu: 1})
		c.at = c.at.Add(time.Minute)
	}
	if err := st.flush(ctx, false); err != nil {
		t.Fatal(err)
	}
	flush := func() {
		for range 5 {
			if err := st.flush(ctx, false); err != nil {
				t.Fatal(err)
			}
			c.at = c.at.Add(time.Minute)
		}
	}
	for _, x := range []struct {
		later                  time.Duration
		detail, minutes, hours int
	}{{25 * time.Hour, 0, 2, 2}, {31 * 24 * time.Hour, 0, 0, 2}, {370 * 24 * time.Hour, 0, 0, 0}} {
		c.at = c.at.Add(x.later)
		flush()
		if d, m, h := rows("docker_detail"), rows("docker_minutes"), rows("docker_hours"); d > 90-60 && d != x.detail || m != x.minutes || h != x.hours {
			t.Errorf("after %s: %d, %d, %d rows; want %d, %d, %d", x.later, d, m, h, x.detail, x.minutes, x.hours)
		}
	}
	// The name goes with the last of it.
	c.at = c.at.Truncate(time.Hour).Add(time.Hour)
	flush()
	if n := rows("docker_series"); n != 0 {
		t.Errorf("%d names left", n)
	}
}

// What cannot be written waits, but not for ever.
func TestHistoryWithoutDatabase(t *testing.T) {
	c := &clock{time.Date(2026, 6, 1, 6, 0, 5, 0, time.UTC)}
	st := testStore(t, c.now)
	st.conn.Close()
	for range 60 {
		st.add("web", c.at, sample{cpu: 1})
		c.at = c.at.Add(time.Minute)
		if err := st.flush(context.Background(), false); err == nil {
			t.Fatal("no error")
		}
	}
	if n := len(st.pending); n > 32 {
		t.Errorf("%d minutes wait", n)
	}
}

// A year of containers that are busy all the time, written as roll and write
// do, and what the file takes for it: 40 of them may take 200 MB.
func TestHistorySize(t *testing.T) {
	if testing.Short() {
		t.Skip("writes a year of history")
	}
	const containers = 4
	c := &clock{time.Date(2026, 6, 1, 6, 0, 5, 0, time.UTC)}
	st := testStore(t, c.now)
	ctx := context.Background()
	rnd := rand.New(rand.NewPCG(1, 2))
	busy := func() point {
		p := newPoint(sample{cpu: rnd.Float64() * 200, memory: 1<<30 + rnd.Int64N(200<<20), in: rnd.Float64() * 5e6, out: rnd.Float64() * 5e6})
		p.cpuMax += rnd.Int64N(10000)
		p.memMax += rnd.Int64N(100 << 10)
		return p
	}
	some := func(n int) []point {
		out := make([]point, n)
		for i := range out {
			out[i] = busy()
		}
		return out
	}
	tx, err := st.conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(q string, args ...any) {
		if _, err := tx.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	hour := c.at.Unix() / 3600
	for i := range containers {
		exec(`INSERT INTO docker_series (name, seen) VALUES (?, ?)`, fmt.Sprintf("project-service-%d", i), hour)
	}
	for m := range int64(keepDetail) {
		for i := range containers {
			exec(`INSERT INTO docker_detail VALUES (?, ?, ?)`, hour*60-keepDetail+m, i, pack(some(slotsPerMinute), false))
		}
	}
	for h := range int64(keepMinutes) {
		for i := range containers {
			exec(`INSERT INTO docker_minutes (series, hour, points) VALUES (?, ?, ?)`, i, hour-keepMinutes+h, pack(some(60), true))
		}
	}
	for h := range int64(keepHours) {
		for i := range containers {
			p := busy()
			exec(`INSERT INTO docker_hours VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, i, hour-keepHours+h, p.cpu, p.cpuMax, p.mem, p.memMax, p.netIn, p.netOut)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	size, err := st.size(ctx)
	if err != nil || size/containers*40 > 100<<20 {
		t.Errorf("the history of 40 containers would take %d MB, %v", size/containers*40>>20, err)
	}
	t.Logf("40 containers: %d MB", size/containers*40>>20)
	for _, p := range spans {
		start := time.Now()
		s, err := st.series(ctx, "project-service-2", p)
		if n, _ := values(s.CPU); err != nil || p.name != "1h" && n < p.n-2 {
			t.Errorf("%s: %d points, %v", p.name, n, err)
		}
		t.Logf("%s in %s", p.name, time.Since(start).Round(time.Microsecond))
	}
	start := time.Now()
	st.peaks(ctx)
	t.Logf("peaks in %s", time.Since(start).Round(time.Microsecond))
	start = time.Now()
	st.size(ctx)
	t.Logf("size in %s", time.Since(start).Round(time.Microsecond))
}
