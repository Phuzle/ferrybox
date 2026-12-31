package selfupdate

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
)

type fakeSource []activity.Item

func (f fakeSource) Activity() []activity.Item                 { return f }
func (f fakeSource) Act(context.Context, string, string) error { return nil }

func TestActivityBusy(t *testing.T) {
	src := fakeSource{
		{Kind: activity.KindSSOLogin, Title: "Sign in to lyzr", State: activity.Waiting},
		{Kind: activity.KindHostCheck, Title: "Check vps", State: activity.Running},
		{Kind: activity.KindAWSCheck, Title: "Check AWS profile dev", State: activity.Done},
		{Kind: activity.KindDrop, Title: "Drop a on vps", State: activity.Running},
		{Kind: activity.KindDrop, Title: "Drop b on vps", State: activity.Waiting},
		{Kind: activity.KindForward, Title: "Tunnel dev → db", State: activity.Up},
		{Kind: activity.KindForward, Title: "Tunnel dev → cache", State: activity.Retrying},
		{Kind: activity.KindForward, Title: "Tunnel dev → orders", State: activity.Running},
		{Kind: activity.KindUpgrade, Title: "Restart into ferrybox v1.1.0", State: activity.Waiting},
	}
	got := ActivityBusy(src).Busy()
	if !slices.Equal(got, []string{"Sign in to lyzr", "Check vps", "Drop a on vps"}) {
		t.Errorf("Busy = %q", got)
	}
}

func TestUpdaterActivity(t *testing.T) {
	var r *rig
	release := make(chan struct{})
	busy := &busyList{}
	r = newRig(t, func(u *Updater) {
		u.Busy = []Busy{busy}
		u.FindBrew = func(string) string { return "/fake/brew" }
		u.RunBrew = func(_ context.Context, _ string, args, _ []string, out io.Writer) error {
			if strings.HasPrefix(args[0], "--") {
				return errors.New("no such folder")
			}
			io.WriteString(out, "==> "+args[0]+"\n")
			if args[0] == "upgrade" {
				<-release
				moveOpt(t, r.dir, "1.1.0")
			}
			return nil
		}
	})
	if len(r.u.Activity()) != 0 {
		t.Fatal("items with nothing going on")
	}
	busy.set("Sign in to lyzr")
	if err := r.u.Upgrade(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		items := r.u.Activity()
		return len(items) == 1 && items[0].State == activity.Running && items[0].Detail == "Connecting to GitHub"
	})
	close(release)
	waitFor(t, func() bool {
		items := r.u.Activity()
		if len(items) != 2 {
			return false
		}
		brew, restart := items[0], items[1]
		return brew.State == activity.Done && brew.Detail == "Installed v1.1.0" && brew.Link == "/settings/updates" &&
			restart.Kind == activity.KindUpgrade && restart.State == activity.Waiting &&
			strings.Contains(restart.Detail, "Waiting for: Sign in to lyzr")
	})
	if err := r.u.Act(context.Background(), "upgrade:brew", activity.Cancel); !errors.Is(err, activity.ErrAction) {
		t.Errorf("Act = %v", err)
	}
	if err := r.u.Act(context.Background(), "forward:1", activity.Stop); !errors.Is(err, activity.ErrUnknown) {
		t.Errorf("Act other = %v", err)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
