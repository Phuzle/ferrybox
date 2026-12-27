package docker

import (
	"net/http"
	"slices"
	"sync"
	"time"
)

// turns keeps what stops all of Docker apart from what needs it. Actions on
// containers go side by side; a job of Colima's virtual machine goes alone.
type turns struct {
	mu    sync.Mutex
	with  []*string // what goes on, side by side
	alone string    // the one that goes alone, "" for none
	since time.Time // when the last one of these began, and when it ended
	until time.Time
}

// join has what go on side by side with others. Call leave when it is over.
func (t *turns) join(what string) (leave func(), err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.alone != "" {
		return nil, ctlRefuse(http.StatusConflict, "busy", "ferrybox is busy: %s. Wait until that is done.", t.alone)
	}
	me := &what
	t.with = append(t.with, me)
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.with = slices.DeleteFunc(t.with, func(w *string) bool { return w == me })
		})
	}, nil
}

// goAlone has what go on with nothing beside it. now is the clock of the
// rounds (see quiet).
func (t *turns) goAlone(what string, now func() time.Time) (leave func(), err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.alone != "":
		return nil, ctlRefuse(http.StatusConflict, "busy", "ferrybox is busy: %s. Wait until that is done.", t.alone)
	case len(t.with) > 0:
		return nil, ctlRefuse(http.StatusConflict, "busy", "ferrybox is busy: %s. Nothing was stopped. Wait until that is done.", *t.with[0])
	}
	t.alone, t.since, t.until = what, now(), time.Time{}
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.alone, t.until = "", now()
		})
	}, nil
}

// quiet says whether what was seen at that time says nothing about the
// containers: ferrybox itself was stopping and starting all of them.
func (t *turns) quiet(at time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.alone != "" || !at.Before(t.since) && !at.After(t.until)
}
