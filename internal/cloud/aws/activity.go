package aws

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/Phuzle/ferrybox/internal/activity"
)

var (
	_ activity.Source = (*Watcher)(nil)
	_ activity.Source = (*Sessions)(nil)
)

// ssoLoginPrefix starts the activity id of an SSO session's sign-in.
const ssoLoginPrefix = activity.KindSSOLogin + ":"

// Activity implements activity.Source: the sign-ins started from the API,
// running or finished (the registry drops old finished ones).
func (w *Watcher) Activity() []activity.Item {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]activity.Item, 0, len(w.logins))
	for name, l := range w.logins {
		it := activity.Item{
			ID: ssoLoginPrefix + name, Kind: activity.KindSSOLogin, Ref: name,
			Title: "Sign in to " + name, Started: l.Started, Updated: l.Started,
			Link: "/aws/sso/" + url.PathEscape(name),
		}
		if !l.Ended.IsZero() {
			it.Updated = l.Ended
		}
		switch {
		case l.Running:
			it.State, it.Actions = activity.Running, []string{activity.Cancel}
			it.Detail = "Starting aws sso login"
			if strings.Contains(l.Output, "https://") {
				// aws opened the portal and waits for the user to approve.
				it.State, it.Detail = activity.Waiting, "Waiting for you to approve in the browser"
			}
		case l.Cancelled:
			it.State, it.Detail, it.Actions = activity.Stopped, "Cancelled", []string{activity.Retry}
		case l.Error != "":
			it.State, it.Detail, it.Actions = activity.Failed, l.Error, []string{activity.Retry}
		default:
			it.State, it.Detail = activity.Done, "Signed in"
		}
		out = append(out, it)
	}
	return out
}

// Act implements activity.Source: cancel a running sign-in, or start a
// finished one again.
func (w *Watcher) Act(_ context.Context, id, action string) error {
	name, ok := strings.CutPrefix(id, ssoLoginPrefix)
	if !ok {
		return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
	}
	switch action {
	case activity.Cancel:
		_, err := w.CancelLogin(name)
		return err
	case activity.Retry:
		_, err := w.startLogin(name)
		return err
	}
	return fmt.Errorf("%w: %s", activity.ErrAction, action)
}

// awsCheckPrefix starts the activity id of a profile's identity check.
const awsCheckPrefix = activity.KindAWSCheck + ":"

// Activity implements activity.Source: the identity checks (aws sts
// get-caller-identity) running now, from a refresh or the background
// expiry check. They cannot be cancelled: others may be waiting on the
// same answer.
func (s *Sessions) Activity() []activity.Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]activity.Item, 0, len(s.flights))
	for profile, f := range s.flights {
		out = append(out, activity.Item{
			ID: awsCheckPrefix + profile, Kind: activity.KindAWSCheck, Ref: profile,
			Title: "Check AWS profile " + profile, Detail: "Asking AWS who this profile is",
			State: activity.Running, Started: f.started, Updated: f.started,
			Link: "/aws/sessions/" + url.PathEscape(profile),
		})
	}
	return out
}

// Act implements activity.Source: checks offer no actions.
func (s *Sessions) Act(_ context.Context, id, action string) error {
	if !strings.HasPrefix(id, awsCheckPrefix) {
		return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
	}
	return fmt.Errorf("%w: %s", activity.ErrAction, action)
}
