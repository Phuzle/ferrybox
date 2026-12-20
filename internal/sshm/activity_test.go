package sshm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
)

// forwardItem waits for forward id's activity item to satisfy cond.
func forwardItem(t *testing.T, svc *Forwards, id int64, what string, cond func(activity.Item) bool) activity.Item {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var last []activity.Item
	for time.Now().Before(deadline) {
		last = svc.Activity()
		for _, it := range last {
			if it.ID == "forward:"+strconv.FormatInt(id, 10) && cond(it) {
				return it
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("forward %d never got %s; items %+v", id, what, last)
	return activity.Item{}
}

func TestForwardsActivity(t *testing.T) {
	t.Setenv("FB_FAKE_SSH", "1")
	t.Setenv("FB_FAKE_SSH_LOG", filepath.Join(t.TempDir(), "ssh.log"))
	t.Setenv("FB_FAKE_SSH_MODE", "fail")
	svc := &Forwards{SSH: os.Args[0], MinBackoff: 5 * time.Second, MaxBackoff: 5 * time.Second}
	c := forwardsDaemon(t, svc)
	ctx := context.Background()
	if items := svc.Activity(); len(items) != 0 {
		t.Fatalf("activity with no forwards: %+v", items)
	}
	var added AddForwardResponse
	if err := c.Do(ctx, http.MethodPost, "/v1/forwards", AddForwardRequest{Host: "web", Kind: "R", Spec: "9000:localhost:80"}, &added); err != nil {
		t.Fatal(err)
	}
	id := added.Forward.ID
	it := forwardItem(t, svc, id, "retrying", func(it activity.Item) bool { return it.State == activity.Retrying })
	if it.Kind != activity.KindForward || it.Ref != strconv.FormatInt(id, 10) || it.Link != "/ssh/forwards/"+strconv.FormatInt(id, 10) ||
		!strings.Contains(it.Title, "-R 9000:localhost:80") || !strings.Contains(it.Detail, "Host key verification failed") ||
		!slices.Equal(it.Actions, []string{activity.Retry, activity.Stop}) || it.Started.IsZero() || it.Updated.Before(it.Started) {
		t.Errorf("retrying item: %+v", it)
	}

	// Retry starts it again now, not after the 5 s backoff.
	before := waitFor(t, svc, id, "a retry", func(f ForwardStatus) bool { return f.Retries >= 1 }).Retries
	if err := svc.Act(ctx, it.ID, activity.Retry); err != nil {
		t.Fatal(err)
	}
	waitFor(t, svc, id, "the retry to run", func(f ForwardStatus) bool { return f.Retries > before || f.State == StateStarting })

	// Stop switches it off: it leaves the list, and stays off.
	if err := svc.Act(ctx, it.ID, activity.Stop); err != nil {
		t.Fatal(err)
	}
	if items := svc.Activity(); len(items) != 0 {
		t.Errorf("activity after stop: %+v", items)
	}
	st := waitFor(t, svc, id, "off", func(f ForwardStatus) bool { return f.State == StateOff })
	if st.Enabled {
		t.Error("stopped forward is still enabled")
	}
	if err := svc.Act(ctx, it.ID, activity.Stop); !errors.Is(err, activity.ErrUnknown) {
		t.Errorf("stop of a forward that is off: %v", err)
	}
	if err := svc.Act(ctx, "host-check:web", activity.Stop); !errors.Is(err, activity.ErrUnknown) {
		t.Errorf("another source's id: %v", err)
	}
}

func TestForwardsActivityUp(t *testing.T) {
	t.Setenv("FB_FAKE_SSH", "1")
	t.Setenv("FB_FAKE_SSH_LOG", filepath.Join(t.TempDir(), "ssh.log"))
	t.Setenv("FB_FAKE_SSH_MODE", "ok")
	svc := &Forwards{SSH: os.Args[0]}
	c := forwardsDaemon(t, svc)
	port := freePort(t)
	var added AddForwardResponse
	if err := c.Do(context.Background(), http.MethodPost, "/v1/forwards", AddForwardRequest{Host: "db", Kind: "L", Spec: fmt.Sprintf("%d:localhost:5432", port)}, &added); err != nil {
		t.Fatal(err)
	}
	it := forwardItem(t, svc, added.Forward.ID, "up", func(it activity.Item) bool { return it.State == activity.Up })
	if !strings.Contains(it.Detail, strconv.Itoa(port)) || !slices.Equal(it.Actions, []string{activity.Stop}) {
		t.Errorf("up item: %+v", it)
	}
}

// Each forward state shows as an activity state, with the actions that fit.
func TestForwardActivityStates(t *testing.T) {
	ssm := Forward{ID: 7, Host: "dev", Kind: "L", BindPort: 5432, TargetHost: "orders.abc.eu-west-1.rds.amazonaws.com", TargetPort: 5432,
		Via: ViaSSM, Instance: "i-0123456789abcdef0", Enabled: true}
	for _, tc := range []struct {
		state   string
		want    activity.State
		actions []string
		detail  string
	}{
		{StateStarting, activity.Running, []string{activity.Stop}, "Starting"},
		{StateConnected, activity.Up, []string{activity.Stop}, "listening on localhost:5432"},
		{StateRetrying, activity.Retrying, []string{activity.Retry, activity.Stop}, "Could not connect"},
		{StatePortInUse, activity.Retrying, []string{activity.Retry, activity.Stop}, "Could not connect"},
		{StateWaiting, activity.Waiting, []string{activity.Stop}, "fbx prompts"},
		{StateNeedsAWSSignIn, activity.Waiting, []string{activity.Retry, activity.Stop}, "AWS sign-in for profile dev"},
		{StateNotAllowed, activity.Failed, []string{activity.Retry, activity.Stop}, "AccessDenied"},
		{"needs-tool", activity.Failed, []string{activity.Retry, activity.Stop}, "AccessDenied"},
		{"something-new", activity.Retrying, []string{activity.Retry, activity.Stop}, "Could not connect"},
	} {
		r := newRunner(ssm)
		r.st.State, r.st.LastError, r.st.LastErrorAt = tc.state, "AccessDenied", time.Now().UTC().Format(time.RFC3339)
		r.last = "Could not connect: x. Trying again in 2s."
		if tc.state == StateStarting {
			r.last = "Starting again (try 3)"
		}
		svc := &Forwards{runners: map[int64]*runner{7: r}}
		items := svc.Activity()
		if len(items) != 1 {
			t.Fatalf("%s: %+v", tc.state, items)
		}
		it := items[0]
		if it.State != tc.want || !slices.Equal(it.Actions, tc.actions) || !strings.Contains(it.Detail, tc.detail) {
			t.Errorf("%s: %+v", tc.state, it)
		}
		if it.Title != "Tunnel to orders via dev" || it.Link != "/aws/databases/orders?profile=dev" {
			t.Errorf("%s: title %q link %q", tc.state, it.Title, it.Link)
		}
	}
}

func TestHostCheckActivity(t *testing.T) {
	hc := &HealthChecker{}
	ctx := context.Background()
	if !hc.startLogin("web") {
		t.Fatal("check refused")
	}
	if err := hc.Act(ctx, "host-check:web", activity.Cancel); !errors.Is(err, activity.ErrAction) {
		t.Errorf("cancel before the check has a context: %v", err)
	}
	cctx, release := hc.loginContext(ctx, "web")
	defer release()
	items := hc.Activity()
	if len(items) != 1 || items[0].ID != "host-check:web" || items[0].State != activity.Running || items[0].Link != "/ssh/hosts/web" ||
		!slices.Equal(items[0].Actions, []string{activity.Cancel}) {
		t.Fatalf("running: %+v", items)
	}
	if err := hc.Act(ctx, "host-check:web", activity.Cancel); err != nil {
		t.Fatal(err)
	}
	select {
	case <-cctx.Done():
	case <-time.After(time.Second):
		t.Fatal("cancel did not end the check's context")
	}
	lc := hc.endLogin("web", HandshakeResult{Result: "unreachable", Message: "context canceled", DurationMS: 12})
	if lc.Result != "error" || lc.Message != checkCancelled {
		t.Errorf("cancelled check recorded as %+v", lc)
	}
	if err := hc.Act(ctx, "host-check:web", activity.Cancel); !errors.Is(err, activity.ErrAction) {
		t.Errorf("cancel after the end: %v", err)
	}

	hc.startLogin("db")
	hc.endLogin("db", HandshakeResult{Result: "ok", DurationMS: 420})
	hc.startLogin("jump")
	hc.endLogin("jump", HandshakeResult{Result: "auth_failed", Message: "Permission denied (publickey).", DurationMS: 600})
	got := map[string]activity.Item{}
	for _, it := range hc.Activity() {
		got[it.Ref] = it
	}
	if it := got["web"]; it.State != activity.Stopped {
		t.Errorf("web: %+v", it)
	}
	if it := got["db"]; it.State != activity.Done || !strings.Contains(it.Detail, "420 ms") || !it.Started.Before(it.Updated) {
		t.Errorf("db: %+v", it)
	}
	if it := got["jump"]; it.State != activity.Failed || it.Detail != "Permission denied (publickey)." {
		t.Errorf("jump: %+v", it)
	}
	if err := hc.Act(ctx, "forward:1", activity.Cancel); !errors.Is(err, activity.ErrUnknown) {
		t.Errorf("another source's id: %v", err)
	}
}
