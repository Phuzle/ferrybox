package apps

import (
	"strings"
	"testing"
	"time"
)

// The lead's: a launch that comes late on a real host, after a newer
// deployment went back (current is still the late one's From).
func TestLeadRealLate(t *testing.T) {
	s := newRealServer(t)
	a := &testApp{s: s, name: randomName("apt-")}
	a.images = map[string]ImagePin{"web": s.pin("web", "busybox:1.37"), "cache": s.pin("cache", "busybox:1.37")}
	t.Cleanup(a.cleanup)
	vars := []EnvEntry{{Name: "SECRET", Value: "x"}}
	c, v, d := a.version(1, webCompose("one", 1), vars)
	l, _ := a.launch(1, c, v, d, 60)
	if o := a.follow(l, 3*time.Minute); o.State != StateLive {
		t.Fatal(o)
	}
	a.current = 1
	// Deployment 3 (version 3) never gets healthy: it goes back.
	a.id = 2
	c, v, d = a.version(3, webCompose("three", -1), vars)
	l, _ = a.launch(3, c, v, d, 8)
	if o := a.follow(l, 3*time.Minute); o.State != StateWentBack {
		t.Fatalf("newer one: %+v", o)
	}
	// Deployment 2's launch arrives now.
	a.id = 1
	c, v, d = a.version(2, webCompose("two", 1), vars)
	l, res := a.launch(2, c, v, d, 60)
	t.Logf("late launch: %+v", res)
	o := a.follow(l, 2*time.Minute)
	if o.State != StateStopped || o.Code != CodeReplaced {
		t.Errorf("late one ended %s %s %s", o.State, o.Code, o.Error)
	}
	a.waitServing("one")
	if ps := s.exec("docker ps -a --format '{{.Names}}'"); strings.Contains(ps, "_v2") {
		t.Errorf("the late one's containers are there: %s", ps)
	}
	// And a normal one afterwards still works.
	a.id = 3
	c, v, d = a.version(4, webCompose("four", 1), vars)
	l, _ = a.launch(4, c, v, d, 60)
	if o := a.follow(l, 3*time.Minute); o.State != StateLive {
		t.Errorf("the next one: %+v", o)
	}
	a.waitServing("four")
}
