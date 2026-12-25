package sshm

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/cli"
)

var (
	_ activity.Source = (*Forwards)(nil)
	_ activity.Source = (*HealthChecker)(nil)
)

const forwardPrefix = activity.KindForward + ":"

// forwardActivity is the activity state of each forward state. A state
// missing here shows as Retrying (it is running, not yet fine).
var forwardActivity = map[string]activity.State{
	StateStarting:       activity.Running,
	StateConnected:      activity.Up,
	StateRetrying:       activity.Retrying,
	StatePortInUse:      activity.Retrying,
	StateWaiting:        activity.Waiting,
	StateNeedsAWSSignIn: activity.Waiting,
	StateNotAllowed:     activity.Failed,
	// A tool it needs (session-manager-plugin) is missing: it waits for
	// the user to install it.
	StateNeedsTool: activity.Failed,
}

// forwardTitle names f for the activity list.
func forwardTitle(f Forward) string {
	if f.Via == ViaKubectl {
		return fmt.Sprintf("Port-forward to %s on %s", f.Resource, shortContext(f.Host))
	}
	if f.Via == ViaSSM {
		target, _, _ := strings.Cut(f.TargetHost, ".")
		if target == "" {
			target = f.Instance
		}
		return fmt.Sprintf("Tunnel to %s via %s", target, f.Host)
	}
	return fmt.Sprintf("Forward %s through %s", f.String(), f.Host)
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

// Activity implements activity.Source: every forward that is switched on,
// as its runner sees it (connected ones are Up).
func (s *Forwards) Activity() []activity.Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]activity.Item, 0, len(s.runners))
	for id, r := range s.runners {
		r.mu.Lock()
		st, last, started := r.st, r.last, r.started
		r.mu.Unlock()
		f := r.f
		it := activity.Item{
			ID: forwardPrefix + strconv.FormatInt(id, 10), Kind: activity.KindForward, Ref: strconv.FormatInt(id, 10),
			Title: forwardTitle(f), Started: started, Updated: started, Link: r.link(),
		}
		state, ok := forwardActivity[st.State]
		if !ok {
			state = activity.Retrying
		}
		it.State = state
		if t := parseTime(st.LastErrorAt); t.After(it.Updated) {
			it.Updated = t
		}
		if t := parseTime(st.Since); t.After(it.Updated) {
			it.Updated = t
		}
		switch st.State {
		case StateConnected:
			it.Detail = "Connected, listening on " + r.local()
		case StateWaiting:
			it.Detail = "ssh asked a question: answer it on Home or with " + cli.Command("prompts")
		case StateNeedsAWSSignIn:
			profile := f.Host
			if f.Via == ViaKubectl {
				profile = st.AWSProfile
			}
			it.Detail = "Needs an AWS sign-in for profile " + profile
			if profile == "" {
				it.Detail = "Needs an AWS sign-in for the profile its kubeconfig context uses"
			}
		case StateStarting:
			it.Detail = last
			if it.Detail == "" {
				it.Detail = "Connecting"
			}
		default:
			it.Detail = last
			if it.Detail == "" || state == activity.Failed {
				it.Detail = st.LastError
			}
		}
		switch {
		case state == activity.Up, state == activity.Running, st.State == StateWaiting:
			it.Actions = []string{activity.Stop}
		default:
			it.Actions = []string{activity.Retry, activity.Stop}
		}
		out = append(out, it)
	}
	return out
}

// Act implements activity.Source: stop switches the forward off (as
// POST /v1/forwards/{id}/off), retry starts it again now.
func (s *Forwards) Act(ctx context.Context, id, action string) error {
	n, err := strconv.ParseInt(strings.TrimPrefix(id, forwardPrefix), 10, 64)
	if err != nil || !strings.HasPrefix(id, forwardPrefix) {
		return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
	}
	st, ok := s.started()
	if !ok {
		return errors.New("forwards are not running yet")
	}
	s.mu.Lock()
	r := s.runners[n]
	s.mu.Unlock()
	if r == nil {
		return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
	}
	switch action {
	case activity.Stop:
		s.stopFor(n, HistoryEntry{Event: HistStopped, Reason: "switched off " + by(ctx)}, false)
		if _, err := st.SetEnabled(ctx, n, false); err != nil {
			return err
		}
		return s.Reload(ctx)
	case activity.Retry:
		why := "retried " + by(ctx)
		if forwardActivity[r.status().State] != activity.Failed {
			r.kick(why) // waiting to try again: try now
			return nil
		}
		// It gave up (AWS refused it, a tool is missing): a new runner.
		s.mu.Lock()
		s.stopWhy[n] = HistoryEntry{Event: HistRestarted, Reason: why}
		s.restart[n] = true
		s.mu.Unlock()
		return s.Reload(ctx)
	}
	return fmt.Errorf("%w: %s", activity.ErrAction, action)
}

const hostCheckPrefix = activity.KindHostCheck + ":"

// Activity implements activity.Source: login checks (POST
// /v1/hosts/{name}/check) running now, and the last result of each host.
func (hc *HealthChecker) Activity() []activity.Item {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	var out []activity.Item
	for name, c := range hc.checking {
		out = append(out, activity.Item{
			ID: hostCheckPrefix + name, Kind: activity.KindHostCheck, Ref: name,
			Title: "Test login to " + name, Detail: "ssh " + name + ", in BatchMode",
			State: activity.Running, Started: c.started, Updated: c.started,
			Link: "/ssh/hosts/" + url.PathEscape(name), Actions: []string{activity.Cancel},
		})
	}
	for name, lc := range hc.logins {
		if hc.checking[name] != nil {
			continue
		}
		it := activity.Item{
			ID: hostCheckPrefix + name, Kind: activity.KindHostCheck, Ref: name,
			Title:   "Test login to " + name,
			Started: lc.CheckedAt.Add(-time.Duration(lc.DurationMS) * time.Millisecond), Updated: lc.CheckedAt,
			Link: "/ssh/hosts/" + url.PathEscape(name),
		}
		switch {
		case lc.Result == "ok":
			it.State, it.Detail = activity.Done, fmt.Sprintf("Logged in (%d ms)", lc.DurationMS)
		case lc.Message == checkCancelled:
			it.State, it.Detail = activity.Stopped, "Cancelled"
		default:
			it.State, it.Detail = activity.Failed, lc.Message
			if it.Detail == "" {
				it.Detail = lc.Result
			}
		}
		out = append(out, it)
	}
	return out
}

// Act implements activity.Source: cancel ends a running login check.
func (hc *HealthChecker) Act(_ context.Context, id, action string) error {
	name, ok := strings.CutPrefix(id, hostCheckPrefix)
	if !ok {
		return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
	}
	if action != activity.Cancel {
		return fmt.Errorf("%w: %s", activity.ErrAction, action)
	}
	hc.mu.Lock()
	defer hc.mu.Unlock()
	c := hc.checking[name]
	if c == nil {
		return fmt.Errorf("%w: %s", activity.ErrAction, "the check has ended")
	}
	if c.cancel == nil {
		return fmt.Errorf("%w: %s", activity.ErrAction, "the check is only starting; try again")
	}
	c.cancelled = true
	c.cancel()
	return nil
}
