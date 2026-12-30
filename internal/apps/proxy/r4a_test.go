package proxy

import (
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

type lockRecord struct {
	*fakeRecord
	l apps.EnvLocks
}

func (r *lockRecord) LockEnvironment(app, env string, wait time.Duration) (func(), bool) {
	return r.l.TryLock(app, env, wait)
}

// A recheck passes for the first time while another change of the same
// environment loads for more than 3 s: the domain is said to be ok, is not
// loaded, and nothing says so; later rechecks do not load it either.
func TestR4aRecheckWhileLockHeld(t *testing.T) {
	r := newRouteRig(t)
	rec := &lockRecord{fakeRecord: r.s.Apps.(*fakeRecord)}
	r.s.Apps = rec
	_, E := liveApp(t, r)
	if code, out := r.do("POST", E+"/domains", DomainRequest{Name: "wrong.example.com", Service: "web"}); code != 201 {
		t.Fatal(code, out)
	}
	r.s.Resolver.(*fakeResolver).names["wrong.example.com"] = []string{hostIP}
	loads := func() (n int) {
		for _, s := range r.run.scripts {
			if s == loadScript {
				n++
			}
		}
		return
	}
	before := loads()
	unlock := rec.l.Lock("shop", "production")
	code, out := r.do("POST", E+"/domains/wrong.example.com/check", nil)
	unlock()
	code2, out2 := r.do("POST", E+"/domains/wrong.example.com/check", nil)
	if code == 200 && loads() == before {
		t.Fatalf("recheck: %d %v, not_loaded %v; again: %d %v; no load was sent", code, out["dns"], out["not_loaded"], code2, out2["not_loaded"])
	}
}
