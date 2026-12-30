package backup

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// The host never comes back after a cut swap: does the restore hold the
// self-updater (Busy) for ever, also after a restart and a delete of the app?
func TestR3CBusyForEver(t *testing.T) {
	old := SettleQuick
	SettleQuick = 100 * time.Millisecond
	defer func() { SettleQuick = old }()
	ctx := context.Background()
	f := &downPG{fakePG: &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30}}
	m := mgrFor(t, f)
	a := beginPG(t, m, "a", pgDump)
	f.cut = true
	_, err := yes(t, ctx, m.Swap, a.ID)
	t.Logf("swap: %v", err)
	clock := time.Now().Add(30 * 24 * time.Hour)
	m.Stop()
	m2 := &Manager{DB: m.DB, Engine: m.Engine, Tokens: m.Tokens, Now: func() time.Time { return clock }}
	if err := m2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer m2.Stop()
	time.Sleep(500 * time.Millisecond)
	r, _ := m2.Get(ctx, a.ID)
	t.Logf("a month later, after a restart: state=%s busy=%q", r.State, m2.Busy())
	if len(m2.Busy()) > 0 {
		t.Errorf("the self-updater is held back by a host that is gone: %q", m2.Busy())
	}
}

// b7: a swap whose host is gone ends when the user says how it ended, or
// when its app is forgotten.
func TestR3CDecideAndGone(t *testing.T) {
	old := SettleQuick
	SettleQuick = 100 * time.Millisecond
	defer func() { SettleQuick = old }()
	ctx := context.Background()
	for _, how := range []string{"took", "not", "gone"} {
		f := &downPG{fakePG: &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30}}
		m := mgrFor(t, f)
		var gone atomic.Bool
		m.Gone = func(context.Context, Target) bool { return gone.Load() }
		a := beginPG(t, m, "a", pgDump)
		f.cut = true
		if r, err := yes(t, ctx, m.Swap, a.ID); err != nil || r.State != StateUnknown {
			t.Fatalf("%s: the cut swap answers %v, %s; want no error and unknown", how, err, r.State)
		}
		var r Restore
		var err error
		switch how {
		case "took", "not":
			if _, err = m.Decide(ctx, a.ID, how == "took", ""); err == nil {
				t.Fatalf("%s: no question first", how)
			}
			r, err = yes(t, ctx, func(ctx context.Context, id int64, tok string) (Restore, error) {
				return m.Decide(ctx, id, how == "took", tok)
			}, a.ID)
		case "gone":
			gone.Store(true)
			r = waitFor(t, m, a.ID, func(r Restore) bool { return r.State != StateUnknown })
		}
		want := map[string]string{"took": StateSwapped, "not": StateReady, "gone": StateFailed}[how]
		if err != nil || r.State != want {
			t.Errorf("%s: %v, state %s %q; want %s", how, err, r.State, r.Error, want)
		}
		if b := m.Busy(); len(b) > 0 {
			t.Errorf("%s: still busy: %q", how, b)
		}
		m.Stop()
	}
}
