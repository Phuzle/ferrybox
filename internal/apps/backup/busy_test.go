package backup

import "testing"

// T-116: a restore that loads holds a restart into a new version back.
func TestManagerBusy(t *testing.T) {
	var none *Manager
	if none.Busy() != nil {
		t.Fatal("a nil manager is busy")
	}
	m := &Manager{}
	if len(m.Busy()) != 0 {
		t.Fatal("busy at the start")
	}
	m.hold(loadKey(7))
	m.hold(dbKey(Target{Host: "app-1", Kind: "postgres", Container: "c", Database: "app"}))
	if got := m.Busy(); len(got) != 2 || got[0] != "a database swap on an app host" || got[1] != "an app restore (7)" {
		t.Fatalf("busy: %q", got)
	}
	m.release(loadKey(7))
	if got := (&Service{m: m}).Busy(); len(got) != 1 {
		t.Fatalf("after the load: %q", got)
	}
}
