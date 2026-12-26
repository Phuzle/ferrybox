package notify

import (
	"context"
	"testing"
)

func TestHook(t *testing.T) {
	e := newEnv(t)
	post, kept, seen := true, 0, []Kind{}
	e.s.Hook = func(_ context.Context, ev Event) (bool, func()) {
		seen = append(seen, ev.Kind)
		return post, func() { kept++ }
	}
	// It hears of what is switched off too.
	if err := e.s.SetPrefs(t.Context(), map[Kind]Mode{HostDown: Off}); err != nil {
		t.Fatal(err)
	}
	_ = e.s.Post(t.Context(), Event{Kind: HostDown, Title: "a"})
	_ = e.s.Post(t.Context(), Event{Kind: ServerAlert, Title: "b"})
	post = false
	_ = e.s.Post(t.Context(), Event{Kind: ServerAlert, Title: "c"})
	if l, _ := e.list(t, false); len(l) != 1 || l[0].Title != "b" {
		t.Errorf("%+v", l)
	}
	if a := e.alerts(); len(a) != 1 {
		t.Errorf("%q", a)
	}
	if len(seen) != 3 || kept != 3 {
		t.Errorf("heard of %v, %d kept", seen, kept)
	}
}
