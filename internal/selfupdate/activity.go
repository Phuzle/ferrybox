package selfupdate

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/cli"
)

// ActivityBusy is a Busy over activity sources: every job that is running
// or waiting, by its title. Forwards and tunnels are left out (the new
// daemon starts the ones that were on), and so are the upgrade's own items.
func ActivityBusy(sources ...activity.Source) Busy {
	return BusyFunc(func() []string {
		var out []string
		for _, src := range sources {
			for _, it := range src.Activity() {
				if it.Kind == activity.KindForward || it.Kind == activity.KindUpgrade {
					continue
				}
				if it.Kind == activity.KindDrop && it.State == activity.Waiting {
					continue // its prompt is the askpass service's, waited for only so long
				}
				if it.State == activity.Running || it.State == activity.Waiting {
					out = append(out, it.Title)
				}
			}
		}
		return out
	})
}

// Activity ids of the Updater's items.
const (
	activityUpgrade = activity.KindUpgrade + ":brew"
	activityRestart = activity.KindUpgrade + ":restart"
	updatesPage     = "/settings/updates"
)

// Activity implements activity.Source: the brew upgrade (running, or how
// it ended), and an installed version waiting for the restart.
func (u *Updater) Activity() []activity.Item {
	if !u.Enabled {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []activity.Item
	if j := u.job; j != nil {
		it := activity.Item{ID: activityUpgrade, Kind: activity.KindUpgrade, Ref: "brew", Title: "Upgrade ferrybox",
			Started: j.Started, Updated: j.Started, Link: updatesPage, Actions: []string{}}
		switch {
		case j.Running:
			it.State, it.Detail = activity.Running, lastLine(string(u.jobLog))
			if it.Detail == "" {
				it.Detail = "brew update"
			}
		case j.Error != "":
			it.State, it.Detail = activity.Failed, j.Error
		case j.Installed != "":
			it.State, it.Detail = activity.Done, "Installed "+vee(j.Installed)
		default:
			it.State, it.Detail = activity.Done, "Homebrew has no newer ferrybox yet"
		}
		if j.Ended != nil {
			it.Updated = *j.Ended
		}
		out = append(out, it)
	}
	if v := u.st.AvailableVersion; v != "" {
		it := activity.Item{ID: activityRestart, Kind: activity.KindUpgrade, Ref: "restart",
			Title: "Restart into ferrybox " + vee(v), State: activity.Waiting,
			Started: u.since, Updated: u.since, Link: updatesPage, Actions: []string{}}
		switch {
		case !u.st.PendingRestart:
			it.Detail = "Restart ferrybox to use it: " + cli.Command("setup")
		case u.restarting:
			it.State, it.Detail = activity.Running, "Restarting now"
		case len(u.st.BlockedBy) > 0:
			it.Detail = "Waiting for: " + strings.Join(u.st.BlockedBy, ", ")
		default:
			it.Detail = "Restarting when idle"
		}
		if it.Started.IsZero() {
			it.Started, it.Updated = time.Now(), time.Now()
		}
		out = append(out, it)
	}
	return out
}

// Act implements activity.Source: the items offer no actions.
func (u *Updater) Act(_ context.Context, id, action string) error {
	if id != activityUpgrade && id != activityRestart {
		return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
	}
	return fmt.Errorf("%w: %s", activity.ErrAction, action)
}

// lastLine is the last non-empty line of s.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}
