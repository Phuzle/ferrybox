package sshm

import (
	"context"
	"log/slog"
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

// round posts one round, 2 minutes after the last (inside the per-key
// alert wait, so a summary must not depend on it).
func (e *notifyEnv) round(changes []hostChange, stillDown ...hostChange) {
	e.now = e.now.Add(2 * time.Minute)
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
