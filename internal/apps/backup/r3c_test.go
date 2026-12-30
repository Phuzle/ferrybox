package backup

import (
	"context"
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
