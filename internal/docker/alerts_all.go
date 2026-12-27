package docker

import (
	"context"
	"time"
)

// What follows is for internal/alerts, which shows the alerts of every place
// on one page and sends them to channels. They are still made and kept here.

// PlaceAlerts are the alerts of one place. Open has those that wait too.
type PlaceAlerts struct {
	At          string
	Open, Ended []Alert
	EndedTotal  int
}

// AllAlerts are the alerts of every place: those that go on, and at most
// ended ones that were over before then (zero: now). A place that cannot be
// read is left out.
func (p *Places) AllAlerts(ctx context.Context, before time.Time, ended int) []PlaceAlerts {
	var out []PlaceAlerts
	for _, at := range append([]string{""}, p.Servers()...) {
		x := p.alertsAt(at)
		if x == nil {
			continue
		}
		l, err := x.all(ctx, before, ended)
		if err != nil {
			x.log.Warn("docker alerts: they cannot be read", "err", err)
			continue
		}
		l.At = at
		out = append(out, l)
	}
	return out
}

// alertsAt are the Alerts of a place, once they were started.
func (p *Places) alertsAt(at string) *Alerts {
	if !p.started.Load() {
		return nil
	}
	if parts := p.At(at); parts != nil {
		return parts.Alerts
	}
	return nil
}

func (x *Alerts) all(ctx context.Context, before time.Time, ended int) (PlaceAlerts, error) {
	st, containers := x.state()
	var out PlaceAlerts
	if before.IsZero() {
		before = x.now().Add(time.Minute)
	}
	over, err := x.readAlerts(ctx, `WHERE ended < ? ORDER BY ended DESC, id DESC LIMIT ?`, before.UnixMilli(), ended)
	if err != nil {
		return out, err
	}
	if err := x.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM docker_alerts WHERE ended IS NOT NULL`).Scan(&out.EndedTotal); err != nil {
		return out, err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, a := range x.open {
		out.Open = append(out.Open, x.view(a, st, containers))
	}
	for _, a := range over {
		out.Ended = append(out.Ended, x.view(a, st, containers))
	}
	return out, nil
}

// OneAlert is an alert of a place, SnoozeAlert and WakeAlert do what the
// routes do. A place that there is not has no alerts.
func (p *Places) OneAlert(ctx context.Context, at, id string) (AlertDetail, error) {
	if x := p.alertsAt(at); x != nil {
		return x.detail(ctx, id)
	}
	return AlertDetail{}, noAlert()
}

func (p *Places) SnoozeAlert(ctx context.Context, at, id, length string) (Alert, error) {
	if x := p.alertsAt(at); x != nil {
		return x.snooze(ctx, id, length)
	}
	return Alert{}, noAlert()
}

func (p *Places) WakeAlert(ctx context.Context, at, id string) (Alert, error) {
	if x := p.alertsAt(at); x != nil {
		return x.wake(ctx, id)
	}
	return Alert{}, noAlert()
}

// AlertRefusal says whether err is a refusal, and which: its words are for
// people.
func AlertRefusal(err error) (status int, r Refusal, ok bool) {
	no, ok := err.(*ctlError)
	if !ok {
		return 0, Refusal{}, false
	}
	return no.status, no.Refusal, true
}

// QuietAt are the quiet hours of every place.
func (p *Places) QuietAt() map[string]QuietHours {
	out := map[string]QuietHours{}
	for _, at := range append([]string{""}, p.Servers()...) {
		if x := p.alertsAt(at); x != nil {
			x.mu.Lock()
			out[at] = *x.settings.Quiet
			x.mu.Unlock()
		}
	}
	return out
}

// SetQuiet gives a place other quiet hours. Whether urgent alerts are told in
// them stays as it is there.
func (p *Places) SetQuiet(ctx context.Context, at string, q QuietHours) error {
	x := p.alertsAt(at)
	if x == nil {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	s := x.settingsLocked()
	q.Urgent = s.Quiet.Urgent
	if *s.Quiet == q {
		return nil
	}
	s.Quiet = &q
	return x.saveSettings(ctx, s)
}
