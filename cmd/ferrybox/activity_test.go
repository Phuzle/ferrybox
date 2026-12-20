package main

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

// cliSource is a fake activity source for the CLI's tests.
type cliSource struct {
	mu    sync.Mutex
	items []activity.Item
	acted []string
}

func (s *cliSource) Activity() []activity.Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]activity.Item(nil), s.items...)
}

func (s *cliSource) Act(_ context.Context, id, action string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acted = append(s.acted, action+" "+id)
	return nil
}

func TestActivityCLI(t *testing.T) {
	now := time.Now()
	src := &cliSource{items: []activity.Item{
		{ID: "sso-login:corp", Kind: activity.KindSSOLogin, Title: "Sign in to corp", Detail: "Waiting for you to approve in the browser",
			State: activity.Waiting, Started: now.Add(-90 * time.Second), Updated: now, Actions: []string{activity.Cancel}},
		{ID: "host-check:web", Kind: activity.KindHostCheck, Title: "Test login to web", Detail: "Permission denied (publickey).",
			State: activity.Failed, Started: now.Add(-3 * time.Minute), Updated: now.Add(-2 * time.Minute)},
	}}
	ws := shortTempDir(t)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0",
		Services: []daemon.Service{&activity.Registry{Sources: []activity.Source{src}}}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	cli := func(args ...string) (int, string, string) {
		return runCLI(append([]string{"activity", "-workspace", ws}, args...)...)
	}

	code, out, errOut := cli()
	if code != exitOK {
		t.Fatalf("ls: %d %q", code, errOut)
	}
	for _, want := range []string{"ID", "sso-login:corp", "waiting", "1m", "Sign in to corp", "cancel", "host-check:web", "failed", "2m ago", "dismiss"} {
		if !strings.Contains(out, want) {
			t.Errorf("ls lacks %q:\n%s", want, out)
		}
	}
	if code, out, _ := cli("ls", "-json"); code != exitOK || !strings.Contains(out, `"running": 1`) {
		t.Errorf("ls -json: %d %s", code, out)
	}
	if code, out, errOut := cli("cancel", "sso-login:corp"); code != exitOK || !strings.Contains(out, "cancelled") {
		t.Errorf("cancel: %d %q %q", code, out, errOut)
	}
	if code, _, errOut := cli("retry", "sso-login:corp"); code != exitError || !strings.Contains(errOut, "cannot be retried") {
		t.Errorf("retry not offered: %d %q", code, errOut)
	}
	if code, _, errOut := cli("cancel", "nope"); code != exitError || !strings.Contains(errOut, "no such activity") {
		t.Errorf("unknown id: %d %q", code, errOut)
	}
	if code, _, _ := cli("cancel"); code != exitUsage {
		t.Errorf("no id: %d", code)
	}
	if code, out, _ := cli("dismiss", "host-check:web"); code != exitOK || !strings.Contains(out, "dismissed") {
		t.Errorf("dismiss: %d %q", code, out)
	}
	if _, out, _ := cli(); strings.Contains(out, "host-check:web") {
		t.Errorf("dismissed item still listed:\n%s", out)
	}
	src.mu.Lock()
	acted := strings.Join(src.acted, ";")
	src.mu.Unlock()
	if acted != "cancel sso-login:corp" {
		t.Errorf("acted: %q", acted)
	}
}

func TestWriteActivityEmpty(t *testing.T) {
	var b bytes.Buffer
	writeActivity(&b, activity.Response{Items: []activity.Item{}}, time.Now())
	if !strings.Contains(b.String(), "Nothing is running") {
		t.Errorf("empty: %q", b.String())
	}
}
