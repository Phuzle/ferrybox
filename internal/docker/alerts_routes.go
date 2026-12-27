package docker

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

const (
	endedShown   = 50
	shortestNap  = time.Minute
	longestNap   = 30 * 24 * time.Hour
	morningClock = 8 // when tomorrow begins
)

// SnoozeRequest is the body of POST …/snooze: a time ("1h", "2d"),
// "tomorrow", or "always" for this kind of alert and this container.
type SnoozeRequest struct {
	For string `json:"for"`
}

// alertRoutes are on the socket and, behind the dashboard's session, on HTTP.
//
//	GET  /v1/docker/alerts               ?ended=50, how many that are over: AlertList
//	GET  /v1/docker/alerts/{id}          AlertDetail
//	POST /v1/docker/alerts/{id}/snooze   SnoozeRequest: Alert
//	POST /v1/docker/alerts/{id}/wake     Alert
//	GET  /v1/docker/alerts/settings      AlertSettings
//	PUT  /v1/docker/alerts/settings      AlertSettings, of which what is left out stays
//
// Errors are a Refusal.
func (x *Alerts) alertRoutes() []api.Route {
	on := func(pattern string, h func(*http.Request, http.ResponseWriter) (any, error)) api.Route {
		return api.Route{Pattern: pattern, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			v, err := h(r, w)
			var no *ctlError
			switch {
			case err == nil:
				api.WriteJSON(w, http.StatusOK, v)
			case errors.As(err, &no):
				api.WriteJSON(w, no.status, no.Refusal)
			default:
				x.log.Warn("docker alerts: a request failed", "err", err)
				api.WriteJSON(w, http.StatusInternalServerError, Refusal{Error: "The alerts could not be read or saved.", Code: "failed"})
			}
		})}
	}
	return []api.Route{
		on("GET /v1/docker/alerts", func(r *http.Request, _ http.ResponseWriter) (any, error) {
			n := endedShown
			if v := r.URL.Query().Get("ended"); v != "" {
				var err error
				if n, err = strconv.Atoi(v); err != nil || n < 0 || n > mostAlerts {
					return nil, ctlBad("ended is a number from 0 to %d.", mostAlerts)
				}
			}
			return x.list(r.Context(), n)
		}),
		on("GET /v1/docker/alerts/{id}", func(r *http.Request, _ http.ResponseWriter) (any, error) {
			return x.detail(r.Context(), r.PathValue("id"))
		}),
		on("POST /v1/docker/alerts/{id}/snooze", func(r *http.Request, w http.ResponseWriter) (any, error) {
			var q SnoozeRequest
			if err := readControl(w, r, &q); err != nil {
				return nil, err
			}
			return x.snooze(r.Context(), r.PathValue("id"), q.For)
		}),
		on("POST /v1/docker/alerts/{id}/wake", func(r *http.Request, _ http.ResponseWriter) (any, error) {
			return x.wake(r.Context(), r.PathValue("id"))
		}),
		on("GET /v1/docker/alerts/settings", func(*http.Request, http.ResponseWriter) (any, error) {
			x.mu.Lock()
			defer x.mu.Unlock()
			return x.settingsLocked(), nil
		}),
		on("PUT /v1/docker/alerts/settings", func(r *http.Request, w http.ResponseWriter) (any, error) {
			x.mu.Lock()
			q := x.settingsLocked()
			x.mu.Unlock()
			// Over the ones there are: a part of the quiet hours stays too.
			q.Kinds, q.Muted = nil, nil
			if err := readControl(w, r, &q); err != nil {
				return nil, err
			}
			s, err := x.set(r.Context(), q)
			if err == nil && q.Quiet != nil && x.OnQuiet != nil {
				x.OnQuiet(*s.Quiet)
			}
			return s, err
		}),
	}
}

func noAlert() *ctlError {
	return ctlRefuse(http.StatusNotFound, "not_found", "There is no alert with this number. ferrybox keeps them for a year.")
}

// state is how Docker and its containers are now.
func (x *Alerts) state() (Status, []Container) {
	_, st := x.Engine.Client()
	return st, x.Engine.Containers().Containers
}

// view is a as others see it. The caller holds x.mu.
func (x *Alerts) view(a *alert, st Status, list []Container) Alert {
	v := Alert{ID: a.id, Kind: a.key.kind, Tone: a.tone, Urgent: a.urgent, Container: a.key.object, Title: a.title, Body: a.text(), At: a.at, Told: a.told, Fix: a.fix(st, list)}
	if !a.open() {
		end := a.ended
		v.Ended = &end
	}
	switch {
	case x.muted[a.key]:
		v.Snoozed = &Snooze{Always: true}
	case a.open() && a.until.After(x.now()):
		until := a.until
		v.Snoozed = &Snooze{Until: &until}
	}
	v.Waiting = a.open() && a.key.kind != AlertConnection && st.Health != Healthy && st.Health != Checking
	return v
}

func (x *Alerts) list(ctx context.Context, ended int) (AlertList, error) {
	st, containers := x.state()
	out := AlertList{Health: st.Health, Open: []Alert{}, Ended: []Alert{}}
	over, err := x.readAlerts(ctx, `WHERE ended IS NOT NULL ORDER BY ended DESC, id DESC LIMIT ?`, ended)
	if err != nil {
		return out, err
	}
	if err := x.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM docker_alerts WHERE ended IS NOT NULL`).Scan(&out.EndedTotal); err != nil {
		return out, err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, a := range x.open {
		if v := x.view(a, st, containers); v.Waiting {
			out.Waiting++
		} else {
			out.Open = append(out.Open, v)
		}
	}
	rank := func(a Alert) int {
		switch {
		case a.Urgent:
			return 0
		case a.Tone == toneBad:
			return 1
		}
		return 2
	}
	slices.SortFunc(out.Open, func(a, b Alert) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), b.At.Compare(a.At), cmp.Compare(b.ID, a.ID))
	})
	for _, a := range over {
		out.Ended = append(out.Ended, x.view(a, st, containers))
	}
	return out, nil
}

// find is the alert with this number, from memory while it goes on. The
// caller holds x.mu.
func (x *Alerts) find(ctx context.Context, ref string) (*alert, error) {
	id, err := strconv.ParseInt(ref, 10, 64)
	if err != nil {
		return nil, noAlert()
	}
	for _, a := range x.open {
		if a.id == id {
			return a, nil
		}
	}
	list, err := x.readAlerts(ctx, `WHERE id = ?`, id)
	if err == nil && len(list) == 0 {
		return nil, noAlert()
	}
	if err != nil {
		return nil, err
	}
	return list[0], nil
}

func (x *Alerts) detail(ctx context.Context, ref string) (AlertDetail, error) {
	st, containers := x.state()
	x.mu.Lock()
	a, err := x.find(ctx, ref)
	if err != nil {
		x.mu.Unlock()
		return AlertDetail{}, err
	}
	d := AlertDetail{Alert: x.view(a, st, containers), Chart: a.more.Chart, alertMore: a.more.alertMore, Todo: a.todo(st, containers, x.now())}
	// Its lists are still written to.
	d.Steps = append([]AlertStep{}, d.Steps...)
	d.Facts = append([]AlertFact{}, d.Facts...)
	d.Killed = append([]AlertKilled{}, d.Killed...)
	d.Growing = append([]AlertGrowing{}, d.Growing...)
	d.Possibly = append([]AlertPossibly{}, d.Possibly...)
	copied := *a
	x.mu.Unlock()
	slices.SortStableFunc(d.Steps, func(a, b AlertStep) int { return a.At.Compare(b.At) })
	if copied.open() && copied.key.kind != AlertOOM {
		d.Chart = x.chart(ctx, &copied, x.now())
	}
	if st.Health == Healthy {
		for i, k := range d.Killed {
			d.Killed[i].Gone = k.Container != "" && !slices.ContainsFunc(containers, func(c Container) bool { return c.Name == k.Container })
		}
	}
	return d, nil
}

func (x *Alerts) snooze(ctx context.Context, ref, length string) (Alert, error) {
	st, containers := x.state()
	x.mu.Lock()
	defer x.mu.Unlock()
	a, err := x.find(ctx, ref)
	if err != nil {
		return Alert{}, err
	}
	if !a.open() {
		return Alert{}, ctlRefuse(http.StatusConflict, "over", "This alert is over.")
	}
	if length == "always" {
		if a.key.object == "" {
			return Alert{}, ctlBad("Only an alert about a container can be snoozed for always. To never hear of this kind, turn it off in the settings of the alerts.")
		}
		s := x.settingsLocked()
		s.Muted = append(s.Muted, AlertMute{a.key.kind, a.key.object})
		if len(s.Muted) > mostMuted {
			return Alert{}, ctlBad("ferrybox keeps at most %d of these.", mostMuted)
		}
		if err := x.saveSettings(ctx, s); err != nil {
			return Alert{}, err
		}
		a.pending, a.until = false, time.Time{}
	} else {
		until, err := napUntil(length, x.now())
		if err != nil {
			return Alert{}, err
		}
		// It is told again if it still goes on then.
		a.until, a.pending = until.UTC(), x.settings.Kinds[a.key.kind]
	}
	x.keep(a)
	return x.view(a, st, containers), nil
}

// napUntil reads a time to snooze.
func napUntil(length string, now time.Time) (time.Time, error) {
	if length == "tomorrow" {
		y, m, d := now.Local().Date()
		return time.Date(y, m, d+1, morningClock, 0, 0, 0, time.Local), nil
	}
	d, err := time.ParseDuration(length)
	if days, ok := strings.CutSuffix(length, "d"); ok {
		var n int
		n, err = strconv.Atoi(days)
		d = time.Duration(min(max(n, 0), 1000)) * 24 * time.Hour
	}
	if err != nil || d < shortestNap || d > longestNap {
		return time.Time{}, ctlBad("Say how long: a time from 1m to 30d, \"tomorrow\", or \"always\".")
	}
	return now.Add(d), nil
}

func (x *Alerts) wake(ctx context.Context, ref string) (Alert, error) {
	st, containers := x.state()
	x.mu.Lock()
	defer x.mu.Unlock()
	a, err := x.find(ctx, ref)
	if err != nil {
		return Alert{}, err
	}
	if x.muted[a.key] {
		s := x.settingsLocked()
		s.Muted = slices.DeleteFunc(s.Muted, func(m AlertMute) bool { return alertKey{m.Kind, m.Container} == a.key })
		if err := x.saveSettings(ctx, s); err != nil {
			return Alert{}, err
		}
	}
	if a.open() {
		// Whoever wakes it has seen it.
		a.until, a.pending, a.more.Back = time.Time{}, false, false
		x.keep(a)
	}
	return x.view(a, st, containers), nil
}

// aboutContainers are the kinds that can be muted for one.
var aboutContainers = []string{AlertOOM, AlertCrashLoop, AlertHealth, AlertLogs, AlertBusy}

// set takes over what q has.
func (x *Alerts) set(ctx context.Context, q AlertSettings) (AlertSettings, error) {
	for k := range q.Kinds {
		if !alertKind(k) {
			return AlertSettings{}, ctlBad("There is no kind of alert %q.", short60(k))
		}
	}
	if q.Quiet != nil {
		from, ok1 := clockMinutes(q.Quiet.From)
		to, ok2 := clockMinutes(q.Quiet.To)
		switch {
		case !ok1 || !ok2:
			return AlertSettings{}, ctlBad("Quiet hours are from and to a time like 22:00.")
		case q.Quiet.On && from == to:
			return AlertSettings{}, ctlBad("Quiet hours cannot begin and end at the same time.")
		}
	}
	if len(q.Muted) > mostMuted {
		return AlertSettings{}, ctlBad("ferrybox keeps at most %d of these.", mostMuted)
	}
	for _, m := range q.Muted {
		if !slices.Contains(aboutContainers, m.Kind) || !nameOrID.MatchString(m.Container) {
			return AlertSettings{}, ctlBad("What is never told is a kind of alert about containers, and the name of one.")
		}
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	s := x.settingsLocked()
	maps.Copy(s.Kinds, q.Kinds)
	if q.Quiet != nil {
		s.Quiet = q.Quiet
	}
	if q.Muted != nil {
		s.Muted = q.Muted
	}
	if err := x.saveSettings(ctx, s); err != nil {
		return AlertSettings{}, err
	}
	return x.settingsLocked(), nil
}
