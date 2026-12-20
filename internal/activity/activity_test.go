package activity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSource reports items and records the actions it is asked for.
type fakeSource struct {
	mu    sync.Mutex
	items []Item
	acted []string
	err   error
}

func (f *fakeSource) Activity() []Item {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.items)
}

func (f *fakeSource) Act(_ context.Context, id, action string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acted = append(f.acted, action+" "+id)
	return f.err
}

var t0 = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

func item(id string, st State, started, updated time.Duration, actions ...string) Item {
	return Item{ID: id, Kind: "test", Title: "job " + id, State: st, Started: t0.Add(started), Updated: t0.Add(updated), Actions: actions}
}

func ids(items []Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

func TestList(t *testing.T) {
	now := t0.Add(time.Hour)
	a := &fakeSource{items: []Item{
		item("up", Up, 0, 0, Stop),
		item("run-old", Running, time.Minute, time.Minute, Cancel),
		item("run-new", Running, 2*time.Minute, 2*time.Minute),
		item("done-recent", Done, 50*time.Minute, 58*time.Minute),
		item("failed-old", Failed, 0, 49*time.Minute, Retry), // 11 min ago: dropped
	}}
	b := &fakeSource{items: []Item{
		item("wait", Waiting, 0, 0, Cancel),
		item("retry", Retrying, 0, 0, Retry, Stop),
		item("failed-recent", Failed, 50*time.Minute, 59*time.Minute, Retry),
		item("stopped", Stopped, 50*time.Minute, 55*time.Minute),
	}}
	r := &Registry{Sources: []Source{a, b}, Now: func() time.Time { return now }}
	got := r.List()
	want := []string{"wait", "run-new", "run-old", "retry", "up", "failed-recent", "done-recent", "stopped"}
	if !slices.Equal(ids(got.Items), want) {
		t.Errorf("order: %v, want %v", ids(got.Items), want)
	}
	if got.Running != 4 {
		t.Errorf("running %d, want 4 (waiting, 2 running, retrying)", got.Running)
	}
	for _, it := range got.Items {
		if it.Actions == nil {
			t.Errorf("%s: nil actions (JSON null)", it.ID)
		}
		if it.State.Finished() != slices.Contains(it.Actions, Dismiss) {
			t.Errorf("%s: actions %v", it.ID, it.Actions)
		}
	}
	if fr := got.Items[5]; !slices.Equal(fr.Actions, []string{Retry, Dismiss}) {
		t.Errorf("failed actions: %v", fr.Actions)
	}
	// The source's own slice is not changed by adding Dismiss.
	if !slices.Equal(b.items[2].Actions, []string{Retry}) {
		t.Errorf("source item changed: %v", b.items[2].Actions)
	}

	// Max caps the finished ones, newest first; live ones always show.
	r.Max = 2
	if got := ids(r.List().Items); !slices.Equal(got, []string{"wait", "run-new", "run-old", "retry", "up", "failed-recent", "done-recent"}) {
		t.Errorf("max 2: %v", got)
	}
}

func TestDismiss(t *testing.T) {
	now := t0.Add(time.Hour)
	src := &fakeSource{items: []Item{item("x", Failed, 55*time.Minute, 58*time.Minute, Retry), item("y", Running, 0, 0, Cancel)}}
	r := &Registry{Sources: []Source{src}, Now: func() time.Time { return now }}
	ctx := context.Background()
	if err := r.Act(ctx, "y", Dismiss); !errors.Is(err, ErrAction) {
		t.Errorf("dismiss running: %v", err)
	}
	if err := r.Act(ctx, "x", Dismiss); err != nil {
		t.Fatal(err)
	}
	if got := ids(r.List().Items); !slices.Equal(got, []string{"y"}) {
		t.Errorf("after dismiss: %v", got)
	}
	if err := r.Act(ctx, "x", Dismiss); !errors.Is(err, ErrUnknown) {
		t.Errorf("dismiss again: %v", err)
	}
	if len(src.acted) != 0 {
		t.Errorf("dismiss reached the source: %v", src.acted)
	}
	// A new job with the same id shows again.
	src.mu.Lock()
	src.items[0] = item("x", Running, 59*time.Minute, 59*time.Minute, Cancel)
	src.mu.Unlock()
	if got := ids(r.List().Items); !slices.Equal(got, []string{"x", "y"}) {
		t.Errorf("new job: %v", got)
	}
}

func TestAct(t *testing.T) {
	now := t0
	a := &fakeSource{items: []Item{item("a", Running, 0, 0, Cancel)}}
	b := &fakeSource{items: []Item{item("b", Retrying, 0, 0, Retry, Stop)}, err: errors.New("boom")}
	r := &Registry{Sources: []Source{a, b}, Now: func() time.Time { return now }}
	ctx := context.Background()
	if err := r.Act(ctx, "a", Cancel); err != nil {
		t.Fatal(err)
	}
	if err := r.Act(ctx, "a", Retry); !errors.Is(err, ErrAction) {
		t.Errorf("action not offered: %v", err)
	}
	if err := r.Act(ctx, "b", Stop); err == nil || err.Error() != "boom" {
		t.Errorf("source error: %v", err)
	}
	if err := r.Act(ctx, "nope", Cancel); !errors.Is(err, ErrUnknown) {
		t.Errorf("unknown: %v", err)
	}
	if !slices.Equal(a.acted, []string{"cancel a"}) || !slices.Equal(b.acted, []string{"stop b"}) {
		t.Errorf("acted: %v %v", a.acted, b.acted)
	}
}

func TestRoutes(t *testing.T) {
	now := t0
	src := &fakeSource{items: []Item{
		item("sso-login:my corp/x", Waiting, 0, 0, Cancel),
		item("forward:3", Failed, 0, 0, Retry, Stop),
	}}
	r := &Registry{Sources: []Source{src}, Now: func() time.Time { return now }}
	mux := http.NewServeMux()
	for _, rt := range r.Routes() {
		if rt.SocketOnly {
			t.Errorf("%s is socket-only; the dashboard needs it", rt.Pattern)
		}
		mux.Handle(rt.Pattern, rt.Handler)
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	call := func(method, path string) (int, map[string]any) {
		req, _ := http.NewRequest(method, srv.URL+path, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	code, out := call("GET", "/v1/activity")
	if items, _ := out["items"].([]any); code != 200 || len(items) != 2 || out["running"] != float64(1) {
		t.Fatalf("GET: %d %v", code, out)
	}
	first := out["items"].([]any)[0].(map[string]any)
	for _, k := range []string{"id", "kind", "ref", "title", "state", "started", "updated", "actions"} {
		if _, ok := first[k]; !ok {
			t.Errorf("item has no %q: %v", k, first)
		}
	}

	esc := "/v1/activity/" + url.PathEscape("sso-login:my corp/x")
	esc = strings.ReplaceAll(esc, "/x", "%2Fx")
	if code, out = call("POST", esc+"/cancel"); code != 200 || out["items"] == nil {
		t.Errorf("cancel: %d %v", code, out)
	}
	if !slices.Contains(src.acted, "cancel sso-login:my corp/x") {
		t.Errorf("acted: %v", src.acted)
	}
	for _, tc := range []struct {
		path string
		code int
	}{
		{esc + "/retry", http.StatusConflict},
		{"/v1/activity/nope/cancel", http.StatusNotFound},
		{"/v1/activity/forward:3/explode", http.StatusBadRequest},
		{"/v1/activity/forward:3/dismiss", http.StatusOK},
	} {
		if code, out := call("POST", tc.path); code != tc.code || out["error"] == nil && code != 200 {
			t.Errorf("POST %s: %d %v, want %d", tc.path, code, out, tc.code)
		}
	}
	if code, out = call("GET", "/v1/activity"); len(out["items"].([]any)) != 1 {
		t.Errorf("after dismiss: %d %v", code, out)
	}
	src.mu.Lock()
	src.err = fmt.Errorf("forwards are not running yet")
	src.mu.Unlock()
	if code, _ := call("POST", esc+"/cancel"); code != http.StatusInternalServerError {
		t.Errorf("source failure: %d", code)
	}
}
