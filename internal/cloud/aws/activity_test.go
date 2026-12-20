package aws

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
)

// loginItem is the activity item of session's sign-in, once until holds.
func loginItem(t *testing.T, w *Watcher, session string, until func(activity.Item) bool) activity.Item {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		for _, it := range w.Activity() {
			if it.ID == "sso-login:"+session && until(it) {
				return it
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no such sign-in item: %+v", w.Activity())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSSOLoginActivity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes")
	}
	p := fakeHome(t)
	good, _ := fakeAWS(t, p)
	// An aws that opens the portal and then waits for the user forever.
	slow := filepath.Join(t.TempDir(), "aws")
	script := "#!/bin/sh\necho 'Open https://device.sso.eu-west-1.amazonaws.com/ and enter ABCD-EFGH'\nexec sleep 30\n"
	if err := os.WriteFile(slow, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{Paths: p, AWSPath: slow}
	w.load(fakeHost{}.Logger())
	ctx := context.Background()

	if len(w.Activity()) != 0 {
		t.Fatalf("activity before any sign-in: %+v", w.Activity())
	}
	if _, err := w.startLogin("corp"); err != nil {
		t.Fatal(err)
	}
	it := loginItem(t, w, "corp", func(it activity.Item) bool { return it.State == activity.Waiting })
	if it.Kind != activity.KindSSOLogin || it.Ref != "corp" || it.Link != "/aws/sso/corp" || !slices.Equal(it.Actions, []string{activity.Cancel}) {
		t.Errorf("waiting item: %+v", it)
	}
	if err := w.Act(ctx, "sso-login:corp", activity.Retry); err == nil {
		t.Error("retry while running: no error")
	}
	if err := w.Act(ctx, "sso-login:corp", activity.Cancel); err != nil {
		t.Fatal(err)
	}
	it = loginItem(t, w, "corp", func(it activity.Item) bool { return it.State.Finished() })
	if it.State != activity.Stopped || !slices.Equal(it.Actions, []string{activity.Retry}) || it.Updated.Before(it.Started) {
		t.Errorf("cancelled item: %+v", it)
	}
	w.mu.Lock()
	l := *w.logins["corp"]
	w.mu.Unlock()
	if l.Running || l.Error != ErrLoginCancelled.Error() || l.Ended.IsZero() {
		t.Errorf("cancelled state: %+v", l)
	}
	if _, err := w.CancelLogin("corp"); err == nil {
		t.Error("cancel after the end: no error")
	}

	// Retry runs aws sso login again; this one signs in.
	w.AWSPath = good.Path
	if err := w.Act(ctx, "sso-login:corp", activity.Retry); err != nil {
		t.Fatal(err)
	}
	it = loginItem(t, w, "corp", func(it activity.Item) bool { return it.State.Finished() })
	if it.State != activity.Done || len(it.Actions) != 0 {
		t.Errorf("signed-in item: %+v", it)
	}

	if err := w.Act(ctx, "forward:1", activity.Cancel); !errors.Is(err, activity.ErrUnknown) {
		t.Errorf("another source's id: %v", err)
	}
	if err := w.Act(ctx, "sso-login:nope", activity.Retry); err == nil {
		t.Error("retry of an unknown session: no error")
	}
}

func TestAWSCheckActivity(t *testing.T) {
	s := &Sessions{}
	if len(s.Activity()) != 0 {
		t.Fatal("activity with nothing running")
	}
	at := time.Now()
	s.flights = map[string]*flight{"dev": {done: make(chan struct{}), started: at}}
	items := s.Activity()
	if len(items) != 1 || items[0].ID != "aws-check:dev" || items[0].State != activity.Running || !items[0].Started.Equal(at) ||
		items[0].Link != "/aws/sessions/dev" || len(items[0].Actions) != 0 {
		t.Errorf("items: %+v", items)
	}
	if err := s.Act(context.Background(), "aws-check:dev", activity.Cancel); !errors.Is(err, activity.ErrAction) {
		t.Errorf("cancel: %v", err)
	}
}
