package sshm

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/notify"
)

type recAlerter struct {
	mu  sync.Mutex
	got []string
}

func (a *recAlerter) Alert(_ context.Context, title, body string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.got = append(a.got, title+" | "+body)
	return nil
}

func (a *recAlerter) all() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.got)
}

type dbHost struct{ d *db.DB }

func (h dbHost) Workspace() daemon.Workspace { return daemon.Workspace{} }
func (h dbHost) DB() *db.DB                  { return h.d }
func (h dbHost) Logger() *slog.Logger        { return slog.New(slog.DiscardHandler) }

// notifyEnv is a HealthChecker posting to the real notify.Service.
type notifyEnv struct {
	t   *testing.T
	hc  *HealthChecker
	s   *notify.Service
	a   *recAlerter
	now time.Time
	// step is the time between rounds (default 2 minutes).
	step time.Duration
}

func newNotifyEnv(t *testing.T) *notifyEnv {
	t.Helper()
	r := db.NewRegistry()
	notify.RegisterMigrations(r)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "meta.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	e := &notifyEnv{t: t, a: &recAlerter{}, now: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)}
	e.s = &notify.Service{Alerter: e.a, Now: func() time.Time { return e.now }}
	stop, err := e.s.Start(context.Background(), dbHost{d})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(context.Background()) })
	e.hc = &HealthChecker{Notify: e.s, log: slog.New(slog.DiscardHandler)}
	return e
}

func ch(name string, state State) hostChange {
	return hostChange{addr: name + ".example:22", names: []string{name}, h: Health{State: state, Error: "timed out"}}
}

// round posts one round, step after the last (by default 2 minutes, inside
// the per-key alert wait, so a summary must not depend on it).
func (e *notifyEnv) round(changes []hostChange, stillDown ...hostChange) {
	step := e.step
	if step == 0 {
		step = 2 * time.Minute
	}
	e.now = e.now.Add(step)
	e.hc.notifyChanges(context.Background(), changes, stillDown)
}

// open lists the open rows as "kind title".
func (e *notifyEnv) open() []string {
	e.t.Helper()
	l, _, err := e.s.List(context.Background(), false, 100)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, n := range l {
		out = append(out, string(n.Kind)+" "+strings.TrimPrefix(n.Title, "ferrybox: "))
	}
	slices.Sort(out)
	return out
}

// alerts waits for the background alerts (they run in goroutines).
func (e *notifyEnv) alerts(want int) []string {
	e.t.Helper()
	eventually(e.t, "alerts", func() bool { return len(e.a.all()) >= want })
	time.Sleep(20 * time.Millisecond)
	return e.a.all()
}

func TestHostAlertsThreeDownThenTwoMore(t *testing.T) {
	e := newNotifyEnv(t)
	a, b, c, d, f := ch("a", Down), ch("b", Down), ch("c", Down), ch("d", Down), ch("f", Down)
	e.round([]hostChange{c, a, b})
	if got := e.open(); !slices.Equal(got, []string{"host.down a is down", "host.down b is down", "host.down c is down"}) {
		t.Errorf("after 3 down: %q", got)
	}
	if got := e.alerts(1); len(got) != 1 || !strings.HasPrefix(got[0], "ferrybox: 3 hosts down | a; b; c did not answer.") {
		t.Errorf("alerts %q", got)
	}
	e.round([]hostChange{d, f}, a, b, c)
	if got := e.open(); len(got) != 5 || !slices.Contains(got, "host.down a is down") || !slices.Contains(got, "host.down f is down") {
		t.Errorf("after 2 more: the first 3 must stay open: %q", got)
	}
	got := e.alerts(2)
	if len(got) != 2 || got[1] != "ferrybox: 2 hosts down | d; f did not answer. Still down: a; b; c." {
		t.Errorf("second round's alert %q", got)
	}
}

func TestHostAlertsMixedRound(t *testing.T) {
	e := newNotifyEnv(t)
	e.round([]hostChange{ch("b", Down)})
	if got := e.alerts(1); len(got) != 1 || !strings.HasPrefix(got[0], "ferrybox: b is down |") {
		t.Errorf("alerts %q", got)
	}
	// a goes down while b comes back: two rows, not one folded row.
	e.round([]hostChange{ch("a", Down), ch("b", Up)})
	if got := e.open(); !slices.Equal(got, []string{"host.down a is down", "host.up b is back up"}) {
		t.Errorf("after the mixed round: %q", got)
	}
	got := e.alerts(2)
	if len(got) != 2 || got[1] != "ferrybox: a is down | a.example:22 did not answer: timed out." {
		t.Errorf("alerts %q (the up is in-app only by default)", got)
	}
}

func TestHostAlertsSingleDownThenGroupedUp(t *testing.T) {
	e := newNotifyEnv(t)
	a, b := ch("a", Down), ch("b", Down)
	e.round([]hostChange{a})
	e.alerts(1) // alerts run in goroutines: keep their order
	e.round([]hostChange{b}, a)
	if got := e.alerts(2); len(got) != 2 || !strings.HasSuffix(got[1], "Still down: a.") {
		t.Errorf("alerts %q", got)
	}
	e.round([]hostChange{ch("a", Up), ch("b", Up)})
	if got := e.open(); !slices.Equal(got, []string{"host.up 2 hosts back up"}) {
		t.Errorf("after the grouped up, no stale down rows: %q", got)
	}
	// Down again later: a new row, not the old dismissed one.
	e.round([]hostChange{ch("a", Down)})
	if got := e.open(); !slices.Equal(got, []string{"host.down a is down", "host.up 2 hosts back up"}) {
		t.Errorf("down again: %q", got)
	}
}

// slowPoster holds Posts until released, so a prompt can be answered (and
// its row dismissed) before its notification is in.
type slowPoster struct {
	*notify.Service
	release chan struct{}
}

func (p slowPoster) Post(ctx context.Context, e notify.Event) error {
	<-p.release
	return p.Service.Post(ctx, e)
}

func TestAskpassPromptAnsweredBeforeItsNotification(t *testing.T) {
	ne := newNotifyEnv(t)
	e := startAskpass(t, time.Hour)
	sp := slowPoster{Service: ne.s, release: make(chan struct{})}
	e.a.mu.Lock()
	e.a.Notify = sp
	e.a.mu.Unlock()
	pid, _ := e.register("web", "j")
	r, err := e.a.Ask(pid, true, AskRequest{Prompt: "me@web.example.net's password: "})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.a.Answer(r.ID, []byte("pw"), false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond) // finish's dismiss: nothing to dismiss yet
	close(sp.release)
	eventually(t, "the prompt row posted", func() bool {
		l, _, _ := ne.s.List(context.Background(), true, 10)
		return len(l) == 1
	})
	eventually(t, "the late row dismissed", func() bool { return len(ne.open()) == 0 })
}

// A flapping host waits between alerts (its row's key); so does the same
// group going down together again, while another group still alerts. A
// prompt waiting alerts even when the host alerts spent the minute's budget.
func TestHostAlertsFlapping(t *testing.T) {
	e := newNotifyEnv(t)
	e.step = 20 * time.Second // CheckNow, or the configuration being edited
	flap := func(cs ...hostChange) {
		for range 3 {
			var down, up []hostChange
			for _, c := range cs {
				down, up = append(down, c), append(up, hostChange{c.addr, c.names, Health{State: Up}})
			}
			e.round(down)
			e.round(up)
		}
	}
	flap(ch("a", Down))
	if got := e.alerts(1); len(got) != 1 || !strings.HasPrefix(got[0], "ferrybox: a is down") {
		t.Errorf("a flapping host: %q", got)
	}
	flap(ch("b", Down), ch("c", Down))
	if got := e.alerts(2); len(got) != 2 || !strings.HasPrefix(got[1], "ferrybox: 2 hosts down") {
		t.Errorf("a flapping group: %q", got)
	}
	e.round([]hostChange{ch("b", Down), ch("d", Down)})
	if got := e.alerts(3); len(got) != 3 || !strings.HasPrefix(got[2], "ferrybox: 2 hosts down | b; d") {
		t.Errorf("another group: %q", got)
	}
	if got := e.open(); !slices.Equal(got, []string{"host.down b is down", "host.down d is down", "host.up 2 hosts back up", "host.up a is back up"}) {
		t.Errorf("open %q", got)
	}

	// Spend the minute's budget with groups, then a prompt still alerts.
	e.now = e.now.Add(time.Hour)
	for i := range notify.DefaultAlertsPerMinute + 2 {
		n := string(rune('p' + i))
		e.hc.notifyChanges(context.Background(), []hostChange{ch(n+"1", Down), ch(n+"2", Down)}, nil)
	}
	want := 3 + notify.DefaultAlertsPerMinute
	if got := e.alerts(want); len(got) != want {
		t.Errorf("%d alerts, want %d", len(got), want)
	}
	if err := e.s.Post(context.Background(), notify.Event{Kind: notify.PromptWaiting, Title: "prompt", Key: "prompt:x"}); err != nil {
		t.Fatal(err)
	}
	if got := e.alerts(want + 1); len(got) != want+1 || !strings.HasPrefix(got[want], "prompt") {
		t.Errorf("the prompt's alert: %q", got[min(want, len(got)-1):])
	}
}

// Rows of a host that keeps going down and coming back do not pile up:
// one open, the dismissed ones pruned after a while.
func TestHostRowsPruned(t *testing.T) {
	e := newNotifyEnv(t)
	for range 50 {
		e.round([]hostChange{ch("a", Down)})
		e.round([]hostChange{{"a.example:22", []string{"a"}, Health{State: Up}}})
	}
	e.round([]hostChange{ch("a", Down)})
	if got := e.open(); !slices.Equal(got, []string{"host.down a is down", "host.up a is back up"}) {
		t.Errorf("open %q", got)
	}
	e.now = e.now.Add(31 * 24 * time.Hour)
	e.round([]hostChange{ch("b", Down)})
	l, _, err := e.s.List(context.Background(), true, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 3 {
		t.Errorf("%d rows kept, want 3 (a down, a up, b down)", len(l))
	}
}

// A down row left from before a restart goes when the host's first result
// is up (no change will ever dismiss it), and a host removed from the
// configuration takes its down row with it.
func TestHostStaleDownRowsDismissed(t *testing.T) {
	e := newNotifyEnv(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			io.WriteString(c, "SSH-2.0-fake\r\n")
			c.Close()
		}
	}()
	up := ln.Addr().String()
	dead := "127.0.0.1:1"
	ctx := context.Background()
	for _, addr := range []string{up, dead} {
		if err := e.s.Post(ctx, notify.Event{Kind: notify.HostDown, Title: addr + " is down", Key: "host:" + addr}); err != nil {
			t.Fatal(err)
		}
	}
	p := tempHome(t)
	_, port, _ := net.SplitHostPort(up)
	write(t, p.UserConfig(), "Host vps\n  HostName 127.0.0.1\n  Port "+port+"\nHost dead\n  HostName 127.0.0.1\n  Port 1\n")
	var d net.Dialer
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == dead {
			return nil, errors.New("connection refused")
		}
		return d.DialContext(ctx, network, addr)
	}
	host := fakeHost{slog.New(slog.DiscardHandler)}
	w := &Watcher{Paths: p, Interval: 10 * time.Millisecond}
	stopW, err := w.Start(ctx, host)
	if err != nil {
		t.Fatal(err)
	}
	hc := &HealthChecker{Watcher: w, Interval: time.Hour, Dial: dial, Notify: e.s}
	stopH, err := hc.Start(ctx, host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopH(context.Background()); stopW(context.Background()) })
	waitHealth(t, hc, "dead", func(h Health) bool { return h.State == Down })
	eventually(t, "the up host's stale row dismissed", func() bool {
		return slices.Equal(e.open(), []string{"host.down " + dead + " is down"})
	})
	writeAtomicT(t, p.UserConfig(), "Host vps\n  HostName 127.0.0.1\n  Port "+port+"\n")
	eventually(t, "the removed host's row dismissed", func() bool { return len(e.open()) == 0 })
}

// A host's row opens its own page; a row for an address several hosts
// share opens the list (T-68).
func TestHostRowsLinkToTheHostPage(t *testing.T) {
	e := newNotifyEnv(t)
	shared := hostChange{addr: "192.0.2.9:22", names: []string{"x", "y"}, h: Health{State: Down}}
	e.round([]hostChange{ch("web", Down), shared})
	l, _, err := e.s.List(context.Background(), false, 100)
	if err != nil {
		t.Fatal(err)
	}
	links := map[string]string{}
	for _, n := range l {
		links[strings.TrimPrefix(n.Title, "ferrybox: ")] = n.Link
	}
	if links["web is down"] != "/ssh/hosts/web" || links["x, y is down"] != "/ssh/hosts" {
		t.Errorf("links %v", links)
	}
	if got := hostsLink([]string{"a b"}); got != "/ssh/hosts/a%20b" {
		t.Errorf("hostsLink escapes: %q", got)
	}
}
