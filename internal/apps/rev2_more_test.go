package apps

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

// Tests of the second look's ways out that the lead's tests do not reach.

type bell struct {
	mu    sync.Mutex
	rings []Deployment
}

func (b *bell) Changed(string, int64) {}
func (b *bell) Ended(d Deployment) {
	b.mu.Lock()
	b.rings = append(b.rings, d)
	b.mu.Unlock()
}
func (b *bell) count() int { b.mu.Lock(); defer b.mu.Unlock(); return len(b.rings) }

// A broken deployment no longer refuses a plan: it warns.
func TestRev2BrokenWarns(t *testing.T) {
	e, st, _, ctx := reviewEngine(t)
	withShop(st)
	st.nextDep = 5
	st.deps[5] = dep(5, 1, 1, StateBroken, CodeBackFailed)
	e.Start(ctx, nil)
	p, err := e.PlanUpdate(ctx, "shop", "production")
	if err != nil || p.Refused != "" || len(p.Warnings) == 0 || !strings.Contains(p.Warnings[0], "broken") {
		t.Fatalf("%v %q %q", err, p.Refused, p.Warnings)
	}
	if _, err := e.Deploy(ctx, p.Confirm); err != nil {
		t.Fatal(err)
	}
	// Unknown still refuses, and names the ways out.
	st.deps[5] = dep(5, 1, 1, StateUnknown, CodeOtherWriter)
	if p, _ := e.PlanUpdate(ctx, "shop", "production"); !strings.Contains(p.Refused, "take it as it is") {
		t.Fatalf("unknown: %q", p.Refused)
	}
}

// Take it as it is: the record takes the host's current version.
func TestRev2Take(t *testing.T) {
	e, st, h, ctx := reviewEngine(t)
	withShop(st)
	st.versions = append(st.versions, Version{ID: 2, Number: 2})
	st.nextDep = 5
	st.deps[5] = dep(5, 1, 2, StateUnknown, CodeOtherWriter)
	h.taken = 2
	e.Start(ctx, nil)
	d, err := e.Take(ctx, 5)
	if err != nil || d.State != StateStopped || st.current != 2 {
		t.Fatalf("%v %s %q current %d", err, d.State, d.Error, st.current)
	}
	// Not for a deployment that is not unknown, nor a version not recorded.
	if _, err := e.Take(ctx, 5); err == nil {
		t.Fatal("taken twice")
	}
	st.deps[6] = dep(6, 2, 2, StateUnknown, CodeHelperGone)
	h.taken = 9
	if _, err := e.Take(ctx, 6); err == nil || !strings.Contains(err.Error(), "version 9") {
		t.Fatalf("unknown version: %v", err)
	}
}

// Each start of ferrybox does not ring again for a deployment still unknown.
func TestRev2BellOnce(t *testing.T) {
	e, st, h, ctx := reviewEngine(t)
	withShop(st)
	b := &bell{}
	e.Events = b
	st.nextDep = 5
	st.deps[5] = dep(5, 1, 1, StateUnknown, CodeHelperGone)
	h.state = func(int64, string) (bool, *HostState) { return false, hostState(dep(5, 1, 1, "", ""), StateSwitching) }
	e.Start(ctx, []Deployment{st.deps[5]})
	waitFor(t, "read", func() bool { x, _ := st.Deployment(ctx, 5); return x.Heard != nil })
	if b.count() != 0 {
		t.Fatalf("rang %d times for what it rang before", b.count())
	}
}

// Stop on a launch that never got an answer: no launch follows, and as it
// may have run it stays unknown, to be taken as it is (T-122 second a5).
func TestRev2StopLostLaunch(t *testing.T) {
	e, st, h, ctx := reviewEngine(t)
	withShop(st)
	st.nextDep = 6
	st.deps[6] = dep(6, 1, 1, StateUnknown, CodeNoAnswer)
	h.down = true
	e.Start(ctx, []Deployment{st.deps[6]})
	d, err := e.Stop(ctx, 6)
	if err != nil || !stoppedLost(d) || !strings.Contains(d.Error, "take it as it is") {
		t.Fatalf("%v %s %q", err, d.State, d.Error)
	}
	if _, err := e.Take(ctx, 6); !errors.Is(err, ErrDeploying) {
		t.Fatal("taken while a launch may still come:", err)
	}
	if u, err := e.unresolved(ctx, "shop", "production", 0); err != nil || u != nil {
		t.Fatal("it holds plans back:", u, err)
	}
}

func TestHider(t *testing.T) {
	h := NewHider([]string{"pw", "s3cret", "s3cret-longer"})
	if got := h.Hide("a s3cret-longer and s3cret, pw"); got != "a [hidden] and [hidden], pw" {
		t.Fatal(got)
	}
	if (Hider{}).Hide("x") != "x" {
		t.Fatal("zero")
	}
}

type statusOnly struct{}

func (statusOnly) Status(context.Context) (api.Status, error) { return api.Status{}, nil }

// From the dashboard, routes that take secret values need an unlocked page.
func TestRev2Locked(t *testing.T) {
	dm := &Daemon{}
	h := api.NewHTTPHandler(statusOnly{}, dm.Routes()...)
	for _, p := range []string{"/v1/apps/check", "/v1/apps"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", p, strings.NewReader("{}")))
		if w.Code != http.StatusLocked {
			t.Fatalf("%s: %d %s", p, w.Code, w.Body)
		}
	}
}

// A newer deployment that goes live ends the older unknown ones (a stopped
// lost launch among them): nothing stays blocked (T-122 third, late launch).
func TestRev2LiveEndsOlderUnknown(t *testing.T) {
	e, st, h, ctx := reviewEngine(t)
	withShop(st)
	st.versions = append(st.versions, Version{ID: 2, Number: 2})
	now := time.Now()
	st.deps[4] = dep(4, 1, 2, StateUnknown, CodeHelperGone)
	lost := dep(5, 1, 2, StateUnknown, CodeNoAnswer)
	lost.Known, lost.Ended = StateStopped, &now
	st.deps[5] = lost
	st.nextDep = 5
	h.state = func(id int64, run string) (bool, *HostState) {
		return false, hostState(Deployment{ID: id, Run: run}, StateLive)
	}
	e.Start(ctx, nil)
	d := dep(6, 1, 2, StateSwitching, "")
	st.deps[6] = d
	e.end(ctx, d, StateLive, "", "")
	for _, id := range []int64{4, 5} {
		if x, _ := st.Deployment(ctx, id); x.State != StateStopped || x.Code != CodeReplaced {
			t.Errorf("%d: %s %s %q", id, x.State, x.Code, x.Error)
		}
	}
}
