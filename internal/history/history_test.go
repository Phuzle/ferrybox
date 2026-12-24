package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/notify"
)

type testHost struct{ d *db.DB }

func (h testHost) Workspace() daemon.Workspace { return daemon.Workspace{} }
func (h testHost) DB() *db.DB                  { return h.d }
func (h testHost) Logger() *slog.Logger        { return slog.New(slog.DiscardHandler) }

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
	return c.t
}

func openDB(t *testing.T) *db.DB {
	t.Helper()
	r := db.NewRegistry()
	RegisterMigrations(r)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "meta.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// start runs a service on d whose ticks the test makes. The clock begins at
// a full hour.
func start(t *testing.T, d *db.DB, c *clock) (*Service, func()) {
	t.Helper()
	s := &Service{Now: c.now, manual: true, Disk: func() (int64, int64, error) { return 50e9, 500e9, nil }}
	return s, run(t, s, d)
}

func run(t *testing.T, s *Service, d *db.DB) func() {
	t.Helper()
	stop, err := s.Start(context.Background(), testHost{d})
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	end := func() {
		once.Do(func() {
			if err := stop(context.Background()); err != nil {
				t.Error(err)
			}
		})
	}
	t.Cleanup(end)
	return end
}

// A database from before the history gets its tables, and keeps its rows.
func TestMigratesAnExistingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "meta.db")
	r := db.NewRegistry()
	notify.RegisterMigrations(r)
	old, err := db.OpenFile(context.Background(), path, r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO notify_prefs (kind, mode) VALUES ('x', 'off')`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	RegisterMigrations(r)
	d, err := db.OpenFile(context.Background(), path, r)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var n int
	if err := d.QueryRow(`SELECT (SELECT COUNT(*) FROM notify_prefs) + (SELECT COUNT(*) FROM history_events)`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d rows, %v", n, err)
	}
}

func newClock() *clock { return &clock{t: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)} }

// settled waits until everything handed over is written.
func settled(t *testing.T, s *Service) {
	t.Helper()
	done := make(chan struct{})
	s.add("", func(context.Context, *sql.Tx) error { close(done); return nil })
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the queue was not written")
	}
	s.writeMu.Lock() // the batch with it is committed
	s.writeMu.Unlock()
}

func lines(t *testing.T, s *Service, f Filter) Timeline {
	t.Helper()
	settled(t, s)
	if f.Limit == 0 {
		f.Limit = 50
	}
	tl, err := s.Timeline(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	return tl
}

func texts(tl Timeline) string {
	var out []string
	for _, e := range tl.Events {
		out = append(out, fmt.Sprintf("%s %s ×%d", e.Object, e.Text, e.Count))
	}
	return strings.Join(out, "; ")
}

func TestTimelineFoldsRepeats(t *testing.T) {
	c := newClock()
	s, _ := start(t, openDB(t), c)
	if tl := lines(t, s, Filter{}); len(tl.Events) != 0 || tl.Since == nil || !tl.Since.Equal(c.now()) || tl.Next != "" {
		t.Fatalf("first day: %+v", tl)
	}
	first := c.now()
	for range 3 {
		s.Record(Event{Kind: Tunnel, Object: "db", Result: Failed, Text: "Tunnel dropped"})
		s.Record(Event{Kind: Tunnel, Object: "db", Result: OK, Text: "Tunnel is back"})
		c.add(10 * time.Minute)
	}
	s.Record(Event{Kind: Tunnel, Object: "other", Result: Failed, Text: "Tunnel dropped"})
	tl := lines(t, s, Filter{})
	if got := texts(tl); got != "other Tunnel dropped ×1; db Tunnel is back ×3; db Tunnel dropped ×3" {
		t.Fatal(got)
	}
	if e := tl.Events[1]; !e.First.Equal(first) || !e.At.Equal(first.Add(20*time.Minute)) {
		t.Fatalf("first and last: %+v", e)
	}
	c.add(2 * time.Hour)
	s.Record(Event{Kind: Tunnel, Object: "db", Result: Failed, Text: "Tunnel dropped"})
	if got := texts(lines(t, s, Filter{Object: "db", Problems: true})); got != "db Tunnel dropped ×1; db Tunnel dropped ×3" {
		t.Fatal(got)
	}
	// A line never covers more than a day.
	for range 30 {
		c.add(50 * time.Minute)
		s.Record(Event{Kind: Tunnel, Object: "db", Result: Failed, Text: "Tunnel dropped"})
	}
	if got := texts(lines(t, s, Filter{Object: "db", Problems: true})); got != "db Tunnel dropped ×2; db Tunnel dropped ×29; db Tunnel dropped ×3" {
		t.Fatal(got)
	}
}

func TestTimelineRefIsKeptOnce(t *testing.T) {
	c := newClock()
	s, _ := start(t, openDB(t), c)
	for range 2 {
		for _, ref := range []string{"a", "b"} {
			s.Record(Event{Kind: Change, Object: "~/.aws/config", Result: Info, Text: "Changed", Ref: ref})
		}
	}
	if got := texts(lines(t, s, Filter{})); got != "~/.aws/config Changed ×1; ~/.aws/config Changed ×1" {
		t.Fatal(got)
	}
}

func TestTimelinePagesAndFilters(t *testing.T) {
	c := newClock()
	s, _ := start(t, openDB(t), c)
	for i := range 7 {
		// Several at one time: the page must not lose or repeat any.
		if i%3 == 0 {
			c.add(time.Second)
		}
		s.Record(Event{Kind: Backup, Object: fmt.Sprintf("app%d", i), Result: OK, Text: "Backed up", Detail: "100% of it"})
	}
	s.Record(Event{Kind: Key, Object: "k", Result: Failed, Text: "Key\nnot \x1b[31minstalled"})
	seen := map[int64]bool{}
	f := Filter{Limit: 3}
	for pages := 0; ; pages++ {
		tl := lines(t, s, f)
		for _, e := range tl.Events {
			if seen[e.ID] {
				t.Fatalf("%d is on two pages", e.ID)
			}
			seen[e.ID] = true
		}
		if tl.Next == "" {
			break
		}
		if pages > 5 {
			t.Fatal("no last page")
		}
		f.Before = tl.Next
	}
	if len(seen) != 8 {
		t.Fatalf("saw %d lines", len(seen))
	}
	if got := texts(lines(t, s, Filter{Kinds: []Kind{Key, Host}})); got != "k Key not [31minstalled ×1" {
		t.Fatal(got)
	}
	for word, n := range map[string]int{"100%": 7, "1%f": 0, "APP3": 1, "_": 0} {
		if got := len(lines(t, s, Filter{Words: []string{word}}).Events); got != n {
			t.Errorf("%q: %d lines, want %d", word, got, n)
		}
	}
}

func hostHistory(t *testing.T, s *Service, p span, name string) HostHistory {
	t.Helper()
	settled(t, s)
	h, err := s.Hosts(context.Background(), p, name)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Hosts) != 1 || len(h.Hosts[0].Buckets) != p.buckets {
		t.Fatalf("%+v", h)
	}
	return h.Hosts[0]
}

func TestHostHistory(t *testing.T) {
	c := newClock()
	d := openDB(t)
	s, _ := start(t, d, c)
	if h := hostHistory(t, s, spans[0], "web"); h.UpPercent != nil || h.Since != nil || h.Buckets[0].State != HostUnknown {
		t.Fatalf("a host without checks: %+v", h)
	}
	check := func(state string, ms int64) {
		s.HostChecks(c.now(), []HostCheck{{Host: "web", State: state, LatencyMS: ms, Reason: "timed out"}})
		c.add(5 * time.Minute)
	}
	for range 6 {
		check(HostUp, 20)
	}
	check(HostSlow, 80)
	check(HostDown, 0)
	for range 4 {
		check(HostUnknown, 0)
	}
	c.add(-time.Minute) // still in the last bucket
	h := hostHistory(t, s, spans[0], "web")
	b := h.Buckets[len(h.Buckets)-2:]
	if b[0].State != HostUp || b[0].Up != 6 || *b[0].LatencyMS != 20 {
		t.Fatalf("up: %+v", b[0])
	}
	if b[1].State != HostDown || b[1].Slow != 1 || b[1].Down != 1 || b[1].Unknown != 4 || *b[1].LatencyMS != 80 || *b[1].MaxLatencyMS != 80 {
		t.Fatalf("worst of the bucket: %+v", b[1])
	}
	if *h.UpPercent != 87.5 { // 7 of 8: the unknown ones do not count
		t.Fatalf("up %v", *h.UpPercent)
	}
	for _, p := range spans[1:] {
		h := hostHistory(t, s, p, "web")
		if b := h.Buckets[p.buckets-1]; b.Up != 6 || b.Down != 1 || *h.UpPercent != 87.5 {
			t.Fatalf("%s: %+v", p.name, h)
		}
	}
	// After a week the single checks are gone and the hours are left.
	c.add(8 * 24 * time.Hour)
	s.tick(context.Background())
	var checks int
	if err := d.QueryRow(`SELECT COUNT(*) FROM history_host_checks`).Scan(&checks); err != nil || checks != 0 {
		t.Fatalf("%d checks left, %v", checks, err)
	}
	if h := hostHistory(t, s, spans[2], "web"); h.UpPercent == nil || *h.UpPercent != 87.5 {
		t.Fatalf("after a week: %+v", h)
	}
	c.add(30 * 24 * time.Hour)
	s.tick(context.Background())
	if h := hostHistory(t, s, spans[2], "web"); h.UpPercent != nil || h.Since != nil {
		t.Fatalf("after a month: %+v", h)
	}
}

func TestHostLines(t *testing.T) {
	c := newClock()
	d := openDB(t)
	s, stop := start(t, d, c)
	check := func(states ...string) {
		for _, st := range states {
			s.HostChecks(c.now(), []HostCheck{{Host: "web", State: st, Reason: "timed out"}})
			c.add(5 * time.Minute)
		}
	}
	last := func() string {
		tl := lines(t, s, Filter{Kinds: []Kind{Host}})
		if len(tl.Events) == 0 {
			return ""
		}
		return tl.Events[0].Text + "|" + tl.Events[0].Detail
	}
	check(HostDown) // the first result is no news
	check(HostUnknown, HostDown)
	if got := last(); got != "" {
		t.Fatal(got)
	}
	check(HostUp)
	if got := last(); got != "Host is back up|" { // since when is not known
		t.Fatal(got)
	}
	c.add(2 * time.Hour)
	check(HostUp, HostSlow, HostUnknown, HostUp, HostDown)
	if got := last(); got != "Host went down|timed out" {
		t.Fatal(got)
	}
	check(HostDown, HostUp)
	if got := last(); got != "Host is back up|It was down for 10 minutes" {
		t.Fatal(got)
	}
	// It goes down while ferrybox is not running.
	stop()
	c.add(3 * time.Hour)
	s, _ = start(t, d, c)
	check(HostDown)
	if got := last(); got != "Host went down|timed out" {
		t.Fatal(got)
	}
	// Nobody knows for how long when the machine slept in between.
	c.add(8 * time.Hour)
	check(HostUp)
	if got := last(); got != "Host is back up|" {
		t.Fatal(got)
	}
}

// A round in which nothing answered.
func TestSilentRounds(t *testing.T) {
	c := newClock()
	d := openDB(t)
	s, stop := start(t, d, c)
	// round checks hosts "a" to "d", each at its own address, "a2" at a's.
	round := func(states string) {
		silent := !strings.ContainsAny(states, "ur")
		var checks []HostCheck
		for i, st := range states {
			name := string(rune('a' + i))
			state := HostDown
			if st == 'u' {
				state = HostUp
			}
			checks = append(checks, HostCheck{Host: name, Addr: name, State: state, Silent: silent})
			if i == 0 {
				checks = append(checks, HostCheck{Host: "a2", Addr: "a", State: state, Silent: silent})
			}
		}
		s.HostChecks(c.now(), checks)
		c.add(5 * time.Minute)
	}
	states := func(want string) {
		t.Helper()
		settled(t, s)
		rows, err := d.Query(`SELECT state FROM history_host_checks WHERE at = (SELECT MAX(at) FROM history_host_checks) AND host != 'a2' ORDER BY host`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got []string
		for rows.Next() {
			var st string
			if err := rows.Scan(&st); err != nil {
				t.Fatal(err)
			}
			got = append(got, st)
		}
		if g := strings.Join(got, " "); g != want {
			t.Errorf("%q, want %q", g, want)
		}
	}
	round("ud") // b never answers; nothing it does hides a's outage
	states("up down")
	round("dd") // a and a2 are one address
	states("down down")
	round("uu")
	round("dd") // two that answered went silent together: this machine's network
	states("unknown unknown")
	round("dd") // and it stays so, however long
	states("unknown unknown")
	round("rd") // a refusal is an answer: the network is there, both are down
	states("down down")

	round("uu")
	stop()
	s, stop = start(t, d, c) // the last known check is read back
	round("dd")
	states("unknown unknown")
	round("dd")
	states("unknown unknown")
	round("ud")
	states("up down")
	stop()
	s, _ = start(t, d, c)
	round("dd") // one of them answered before the restart: wait one round
	states("unknown unknown")
	round("dd")
	states("down down")
	round("ddd") // a new host that says nothing: the same
	states("down down unknown")
	round("ddd")
	states("down down down")
}

func TestHostLinesTellTheTimeline(t *testing.T) {
	ch := &changes{seen: map[string]int{}}
	s := &Service{Changes: ch, manual: true}
	run(t, s, openDB(t))
	at := time.Now()
	for i, state := range []string{HostUp, HostUp, HostDown, HostDown, HostUp} {
		s.HostChecks(at.Add(time.Duration(i)*time.Minute), []HostCheck{{Host: "web", State: state}})
		settled(t, s)
		time.Sleep(20 * time.Millisecond) // it is told right after the write
		ch.mu.Lock()
		if want := []int{0, 0, 1, 1, 2}[i]; ch.seen[ChangeTimeline] != want || ch.seen[ChangeHosts] != i+1 {
			t.Errorf("after %d rounds: %v", i+1, ch.seen)
		}
		ch.mu.Unlock()
	}
}

// Since is when the history began, whatever its lines say.
func TestTimelineSince(t *testing.T) {
	c := newClock()
	began := c.now()
	d := openDB(t)
	s, stop := start(t, d, c)
	s.Record(Event{At: began.Add(-80 * 24 * time.Hour), Kind: Change, Object: "x", Result: Info, Text: "imported", Ref: "r"})
	c.add(24 * time.Hour)
	stop()
	s, _ = start(t, d, c)
	if tl := lines(t, s, Filter{}); !tl.Since.Equal(began) {
		t.Errorf("since %v", tl.Since)
	}
	if tl := lines(t, s, Filter{Problems: true}); !tl.Since.Equal(began) {
		t.Errorf("filtered: since %v", tl.Since)
	}
	c.add(200 * 24 * time.Hour) // no line is older than what is kept
	if tl := lines(t, s, Filter{}); !tl.Since.Equal(c.now().Add(-keepEvents)) {
		t.Errorf("much later: since %v", tl.Since)
	}
}

func tunnels(t *testing.T, s *Service) TunnelsHistory {
	t.Helper()
	settled(t, s)
	h, err := s.Tunnels(context.Background(), spans[0])
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// opens is the newest n buckets' open counts, "-" for not known.
func opens(h TunnelsHistory, n int) string {
	var out []string
	for _, b := range h.Buckets[len(h.Buckets)-n:] {
		if b.Open == nil {
			out = append(out, "-")
		} else {
			out = append(out, fmt.Sprint(*b.Open))
		}
	}
	return strings.Join(out, " ")
}

func TestTunnelHistory(t *testing.T) {
	c := newClock()
	d := openDB(t)
	s, stop := start(t, d, c)
	ctx := context.Background()
	awake := func(d time.Duration) {
		for ; d > 0; d -= time.Minute {
			c.add(time.Minute)
			s.tick(ctx)
		}
	}
	if h := tunnels(t, s); len(h.Tunnels) != 0 || opens(h, 2) != "- 0" || h.Since == nil {
		t.Fatalf("first minute: %+v", h)
	}
	s.TunnelOpened(1, "db")
	awake(31 * time.Minute) // 12:31
	s.TunnelOpened(2, "web")
	awake(5 * time.Minute)
	s.TunnelClosed(1, TunnelDropped)
	s.TunnelClosed(1, TunnelStopped) // it is closed already
	awake(time.Minute)
	s.TunnelOpened(1, "db")
	awake(23 * time.Minute) // 13:00
	h := tunnels(t, s)
	if got := opens(h, 4); got != "- 1 2 2" {
		t.Fatal(got)
	}
	if h.Drops != 1 || h.Tunnels[0].Name != "db" || h.Tunnels[0].Drops != 1 || h.Tunnels[0].LastDrop == nil || len(h.Tunnels[0].Spans) != 2 ||
		h.Tunnels[0].Spans[0].To != nil || h.Tunnels[0].Spans[1].Ended != TunnelDropped {
		t.Fatalf("%+v", h.Tunnels)
	}
	// Asleep for two hours: not known.
	settled(t, s)
	c.add(2 * time.Hour) // 15:00
	s.tick(ctx)
	if got := opens(tunnels(t, s), 6); got != "2 2 - - - 2" {
		t.Fatal(got)
	}
	// Killed: what was open ended when ferrybox was last seen.
	awake(10 * time.Minute)
	s.mu.Lock()
	s.conn = nil // no goodbye
	s.mu.Unlock()
	stop()
	c.add(time.Hour)
	s, _ = start(t, d, c)
	h = tunnels(t, s)
	if sp := h.Tunnels[1].Spans[0]; sp.Ended != tunnelLost || !sp.To.Equal(time.Date(2026, 12, 23, 15, 10, 0, 0, time.UTC)) {
		t.Fatalf("%+v", sp)
	}
	if got := opens(h, 3); got != "2 - 0" {
		t.Fatal(got)
	}
}

func storage(t *testing.T, s *Service, days int) Storage {
	t.Helper()
	st, err := s.Storage(context.Background(), days)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestStorage(t *testing.T) {
	c := newClock()
	sizes, err := []AppSize(nil), errors.New("not started")
	s := &Service{Now: c.now, manual: true, Floor: 5e9, Disk: func() (int64, int64, error) { return 50e9, 500e9, nil },
		Usage: func(context.Context) ([]AppSize, error) { return sizes, err }}
	run(t, s, openDB(t))
	if _, err := s.Storage(context.Background(), 90); err == nil {
		t.Fatal("sizes that cannot be read must be an error")
	}
	err = nil
	if st := storage(t, s, 90); st.Forecast.State != ForecastUnknown || len(st.Points) != 0 || st.Since != nil {
		t.Fatalf("first day: %+v", st)
	}
	day := func(shop, notes int64) {
		sizes = []AppSize{{"notes", notes}, {"shop", shop}}
		s.tick(context.Background())
		s.tick(context.Background()) // once a day only
		c.add(24 * time.Hour)
	}
	for i := range int64(6) {
		day(10e9+i*1e9, 1e6)
	}
	st := storage(t, s, 90)
	if len(st.Points) != 6 || st.Forecast.State != ForecastUnknown || st.Apps[0].App != "shop" || st.Apps[0].PerDay != nil {
		t.Fatalf("six days: %+v", st)
	}
	day(16e9, 1e6)
	st = storage(t, s, 90)
	f := st.Forecast
	if f.State != ForecastFull || *f.PerDay != 1e9 || *f.Days != 45 || !f.At.Equal(c.now().Add(45*24*time.Hour)) {
		t.Fatalf("a week: %+v", f)
	}
	if st.Now.Bytes != 16e9+1e6 || *st.Now.FreeBytes != 50e9 || st.Points[6].Bytes != st.Now.Bytes || *st.Apps[1].PerDay != 0 {
		t.Fatalf("a week: %+v", st)
	}
	// One large backup does not decide the growth.
	for range 23 {
		day(80e9, 1e6)
	}
	st = storage(t, s, 3)
	if st.Forecast.State != ForecastSteady || len(st.Points) != 3 || len(st.Apps[0].Points) != 3 {
		t.Fatalf("steady: %+v", st.Forecast)
	}
	if got := st.Apps[0].Change30; got == nil || *got != 70e9 {
		t.Fatalf("change in 30 days: %v", got)
	}
	// Steady, but not with a big new app that nothing is known of yet.
	old := sizes
	sizes = append(old[:2:2], AppSize{"tiny", 1e6})
	if f := storage(t, s, 90).Forecast; f.State != ForecastSteady {
		t.Fatalf("a small new app: %+v", f)
	}
	sizes = append(old[:2:2], AppSize{"new", 30e9})
	if f := storage(t, s, 90).Forecast; f.State != ForecastUnknown || f.PerDay != nil {
		t.Fatalf("a big new app: %+v", f)
	}
	// A new app is left out until it has its own week, and a removed one is
	// not in the list.
	sizes = []AppSize{{"new", 30e9}}
	s.tick(context.Background())
	st = storage(t, s, 90)
	if st.Forecast.State != ForecastUnknown || len(st.Apps) != 1 || len(st.Points) != 31 {
		t.Fatalf("new app: %+v", st.Forecast)
	}
}

func TestForecastWithoutFreeSpace(t *testing.T) {
	now := newClock().now()
	if f := forecast(1e9, StorageNow{}, now); f.State != ForecastUnknown {
		t.Fatalf("free space not known: %+v", f)
	}
	free := int64(1e9)
	if f := forecast(1e9, StorageNow{FreeBytes: &free, FloorBytes: 5e9}, now); *f.Days != 0 || f.State != ForecastFull {
		t.Fatalf("below the floor: %+v", f)
	}
	free = 1 << 60
	if f := forecast(steadyBelow, StorageNow{FreeBytes: &free}, now); *f.Days != maxForecast {
		t.Fatalf("far away: %+v", f)
	}
}

func TestTrim(t *testing.T) {
	c := newClock()
	d := openDB(t)
	s, _ := start(t, d, c)
	s.Record(Event{Kind: Key, Object: "old", Result: OK, Text: "Installed"})
	settled(t, s)
	c.add(80 * 24 * time.Hour)
	if _, err := d.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO history_events (at, first_at, kind, object, result, text) SELECT ? + i, ? + i, 'key', 'k' || i, 'ok', 'x' FROM n`,
		maxEvents+5, c.now().UnixMilli(), c.now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	s.tick(context.Background())
	var n, oldest int
	if err := d.QueryRow(`SELECT COUNT(*), MIN(CAST(SUBSTR(object, 2) AS INTEGER)) FROM history_events`).Scan(&n, &oldest); err != nil || n != maxEvents || oldest != 6 {
		t.Fatalf("%d lines from %d on, %v", n, oldest, err)
	}
	c.add(91 * 24 * time.Hour)
	s.tick(context.Background())
	if tl := lines(t, s, Filter{}); len(tl.Events) != 0 {
		t.Fatalf("%d lines are too old", len(tl.Events))
	}
}

// Recording must not wait or fail, whatever state the history is in.
func TestRecordNeverWaits(t *testing.T) {
	d := openDB(t)
	c := newClock()
	s := &Service{Now: c.now, manual: true}
	done := make(chan struct{})
	record := func() {
		for i := range queueSize * 2 {
			s.Record(Event{Kind: Key, Object: fmt.Sprint(i), Result: OK, Text: "x"})
		}
	}
	go func() {
		defer close(done)
		record() // before it starts: the queue fills up
		stop := run(t, s, d)
		tx, err := d.Begin() // another writer holds the database
		if err != nil {
			t.Error(err)
			return
		}
		record()
		tx.Rollback()
		stop()
		record() // after it stopped
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("Record waited")
	}
	if _, err := s.Timeline(context.Background(), Filter{Limit: 1}); !errors.Is(err, errOff) {
		t.Fatalf("after the stop: %v", err)
	}
}

type changes struct {
	mu   sync.Mutex
	seen map[string]int
}

func (c *changes) Changed(n notify.Change) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seen[n.Kind]++
}

// The loop writes by itself, and tells the dashboard.
func TestLoopWritesAndTells(t *testing.T) {
	ch := &changes{seen: map[string]int{}}
	d := openDB(t)
	s := &Service{Changes: ch}
	stop := run(t, s, d)
	s.Record(Event{Kind: Key, Object: "k", Result: OK, Text: "x"})
	s.TunnelOpened(1, "db")
	stop() // what waits is written before it ends
	var n int
	if err := d.QueryRow(`SELECT (SELECT COUNT(*) FROM history_events) + (SELECT COUNT(*) FROM history_tunnels)`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("%d written, %v", n, err)
	}
	if ch.seen[ChangeTimeline] != 1 || ch.seen[ChangeTunnels] != 1 || ch.seen[ChangeHosts] != 0 {
		t.Fatalf("%v", ch.seen)
	}
}

func TestRoutes(t *testing.T) {
	c := newClock()
	s, stop := start(t, openDB(t), c)
	s.Usage = func(context.Context) ([]AppSize, error) { return nil, nil }
	mux := http.NewServeMux()
	for _, r := range s.Routes() {
		if r.SocketOnly || !strings.HasPrefix(r.Pattern, "GET ") {
			t.Errorf("%s must be read only and open to the dashboard", r.Pattern)
		}
		mux.Handle(r.Pattern, r.Handler)
	}
	get := func(path string) (int, string) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Code, w.Body.String()
	}
	for path, want := range map[string]int{
		"/v1/timeline": 200, "/v1/timeline?kind=host,key&kind=backup&problems=1&q=a+b&limit=200": 200,
		"/v1/timeline?kind=nope": 400, "/v1/timeline?limit=0": 400, "/v1/timeline?limit=201": 400, "/v1/timeline?before=x": 400,
		"/v1/timeline?problems=maybe": 400, "/v1/timeline?q=1+2+3+4+5+6+7+8+9": 400,
		"/v1/history/hosts": 200, "/v1/history/hosts?range=1y": 400, "/v1/history/hosts/web?range=7d": 200,
		"/v1/history/tunnels?range=30d": 200, "/v1/history/tunnels?range=x": 400,
		"/v1/history/storage?days=400": 200, "/v1/history/storage?days=401": 400,
	} {
		if code, body := get(path); code != want || !json.Valid([]byte(body)) {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	// The first day, as the contract has it.
	_, body := get("/v1/history/storage")
	for _, part := range []string{`"since":null`, `"points":[]`, `"apps":[]`, `"forecast":{"state":"unknown","perDay":null,"days":null,"at":null}`} {
		if !strings.Contains(strings.Join(strings.Fields(body), ""), part) {
			t.Errorf("no %s in %s", part, body)
		}
	}
	if _, body := get("/v1/timeline"); strings.Join(strings.Fields(body), "") != `{"events":[],"next":"","since":"2026-12-23T12:00:00Z"}` {
		t.Error(body)
	}
	stop()
	if code, _ := get("/v1/timeline"); code != http.StatusServiceUnavailable {
		t.Errorf("after the stop: %d", code)
	}
}

func TestWords(t *testing.T) {
	for d, want := range map[time.Duration]string{time.Second: "1 second", 89 * time.Second: "89 seconds", 9 * time.Minute: "9 minutes",
		100 * time.Minute: "2 hours", 50 * time.Hour: "2 days"} {
		if got := words(d); got != want {
			t.Errorf("%v: %q", d, got)
		}
	}
}

// A database that has some history from before its start was stored.
func TestStartIsReadFromOldHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "meta.db")
	r := db.NewRegistry()
	r.Register(Domain, migrations[0])
	old, err := db.OpenFile(context.Background(), path, r)
	if err != nil {
		t.Fatal(err)
	}
	c := newClock()
	began := c.now().Add(-48 * time.Hour)
	if _, err := old.Exec(`INSERT INTO history_running (started, seen) VALUES (?, ?)`, began.UnixMilli(), began.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	old.Close()
	r = db.NewRegistry()
	RegisterMigrations(r)
	d, err := db.OpenFile(context.Background(), path, r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s, _ := start(t, d, c)
	if tl := lines(t, s, Filter{}); !tl.Since.Equal(began) {
		t.Errorf("since %v", tl.Since)
	}
}
