package apps

import (
	"slices"
	"testing"
)

func TestQueue(t *testing.T) {
	var q Queue
	q.Add("app-1", Queued{ID: 1, App: "blog", Environment: "staging"})
	q.Add("app-1", Queued{ID: 2, App: "shop", Environment: "staging"})
	q.Add("app-1", Queued{ID: 3, App: "shop", Environment: "production"})
	if r := q.Add("app-2", Queued{ID: 4, App: "wiki", Environment: "production"}); len(r) != 0 {
		t.Fatal("replaced on another host")
	}
	// A newer one of shop staging replaces the older.
	if r := q.Add("app-1", Queued{ID: 5, App: "shop", Environment: "staging"}); !slices.Equal(r, []int64{2}) {
		t.Fatalf("replaced %v", r)
	}
	d, ok := q.Next("app-1")
	if !ok || d.ID != 3 {
		t.Fatalf("production first: got %+v", d)
	}
	if _, ok := q.Next("app-1"); ok {
		t.Fatal("two at once on one host")
	}
	if d, ok := q.Next("app-2"); !ok || d.ID != 4 {
		t.Fatal("hosts wait for each other")
	}
	// A production deployment that comes while one runs goes first next.
	q.Add("app-1", Queued{ID: 6, App: "blog", Environment: "production"})
	q.Done("app-1", 3)
	if d, _ := q.Next("app-1"); d.ID != 6 {
		t.Fatalf("got %d", d.ID)
	}
	q.Done("app-1", 6)
	if !q.Remove(5) || q.Remove(5) {
		t.Fatal("remove")
	}
	if d, _ := q.Next("app-1"); d.ID != 1 {
		t.Fatalf("got %d", d.ID)
	}
	q.Done("app-1", 99) // not the running one: nothing
	if id, busy := q.Busy("app-1"); !busy || id != 1 {
		t.Fatal("Done of another freed the host")
	}
}
