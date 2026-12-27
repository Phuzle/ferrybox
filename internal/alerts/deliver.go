package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/send"
)

const (
	// tryFor is how long a message is tried. The beginning of something that
	// goes on is tried for longer, but less often.
	tryFor     = 30 * time.Minute
	tryForOpen = 24 * time.Hour
	// failsAfter tries, a channel is shown as one that takes nothing.
	failsAfter = 3
	// together: from so many hosts on, one message is about all of them.
	together = 3
	// relayWait is how long Relay itself may take, after a host's time is
	// up, to tell that it is silent.
	relayWait = 3 * time.Minute
)

func messageJSON(m send.Message) (string, error) {
	b, err := json.Marshal(m)
	return string(b), err
}

// told writes down that a channel got it, or why not.
func (s *Service) told(ctx context.Context, alert, channel, what string, at time.Time, why string, relay bool) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO alert_told (alert, channel, what, at, error, relay) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, alert, channel, what, ms(at), why, relay)
	return err
}

// queue has m sent to a channel, once for each what.
func (s *Service) queue(ctx context.Context, alert, channel, what string, m send.Message, urgent bool, now time.Time) error {
	if channel == Desktop {
		return nil // the notifications do that
	}
	raw, err := messageJSON(m)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO alert_out (alert, channel, what, message, urgent, made, first, due, tries)
		SELECT ?, ?, ?, ?, ?, ?, 0, ?, 0 WHERE NOT EXISTS (SELECT 1 FROM alert_told WHERE alert = ? AND channel = ? AND what = ?) ON CONFLICT DO NOTHING`,
		alert, channel, what, raw, urgent, ms(now), ms(now), alert, channel, what)
	if err == nil {
		s.kick(1)
	}
	return err
}

// enqueue has a sent to the channels of r, unless it is snoozed. due is when
// r would have told: a channel that is newer than that is not for it.
func (s *Service) enqueue(ctx context.Context, a *item, r Rule, due, now time.Time) error {
	snoozed, err := s.snoozes(ctx, now)
	if err != nil {
		return err
	}
	if _, held := snoozed[a.snoozeKey()]; held {
		return nil
	}
	what, body := "begin", a.body
	if a.more.Again > 0 {
		what, body = "again"+strconv.Itoa(a.more.Again), "It goes on. "+a.body
	}
	m := send.Message{ID: a.id + " " + what, Tone: a.tone, Urgent: r.Urgent, Host: a.host, Title: a.title, Body: body, At: a.at, Key: a.id}
	var errs []error
	for _, id := range r.Channels {
		if c := s.channelOf(id); c != nil && !c.Made.After(due) {
			errs = append(errs, s.queue(ctx, a.id, id, what, m, r.Urgent, now))
		}
	}
	return errors.Join(errs...)
}

// row is one of alert_out.
type row struct {
	alert, channel, what string
	m                    send.Message
	urgent               bool
	made, first          time.Time
	tries                int
}

// deliver sends what is due, each channel for itself: one that does not
// answer does not hold up the others.
func (s *Service) deliver(ctx context.Context, now time.Time) error {
	quiet := s.quiet().at(now)
	rows, err := s.db.QueryContext(ctx, `SELECT alert, channel, what, message, urgent, made, first, tries FROM alert_out WHERE due <= ? AND (urgent OR NOT ?) ORDER BY made, alert`, ms(now), quiet)
	if err != nil {
		return err
	}
	by := map[string][]row{}
	for rows.Next() {
		var o row
		var raw string
		var made, first int64
		if err := errors.Join(rows.Scan(&o.alert, &o.channel, &o.what, &raw, &o.urgent, &made, &first, &o.tries), json.Unmarshal([]byte(raw), &o.m)); err != nil {
			rows.Close()
			return err
		}
		o.made, o.first = ofMS(made), ofMS(first)
		by[o.channel] = append(by[o.channel], o)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var wg sync.WaitGroup
	errs := make([]error, len(by))
	for i, id := range sorted(by) {
		s.mu.Lock()
		wait := now.Before(s.pause[id])
		s.mu.Unlock()
		if !wait {
			wg.Go(func() { errs[i] = s.deliverTo(ctx, id, by[id], now) })
		}
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (s *Service) deliverTo(ctx context.Context, id string, list []row, now time.Time) error {
	c := s.channelOf(id)
	if c == nil {
		_, err := s.db.ExecContext(ctx, `DELETE FROM alert_out WHERE channel = ?`, id)
		return err
	}
	full, err := s.full(c)
	if err != nil {
		return s.settle(ctx, c, list, now, err)
	}
	if c.Relay != nil {
		if list, err = s.leaveToRelay(ctx, c, full, list, now); err != nil {
			return err
		}
	}
	all := bundle(list)
	if len(all) > 1 {
		// Another one goes first each time, so that a message that the
		// channel cannot take does not hold up the others.
		n := all[0][0].tries % len(all)
		all = append(slices.Clone(all[n:]), all[:n]...)
	}
	for i, l := range all {
		m := l[0].m
		if len(l) > 1 {
			m = joined(l)
		}
		err := s.Send(ctx, full, m)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && !errors.Is(err, send.ErrNever) {
			// The channel takes nothing now, so the rest failed as well.
			return s.settle(ctx, c, slices.Concat(all[i:]...), now, err)
		}
		if e := s.settle(ctx, c, l, now, err); e != nil || err != nil {
			return e
		}
	}
	return nil
}

// bundle puts the messages about many hosts together: when a provider has an
// outage, that is one message and not twenty.
func bundle(list []row) [][]row {
	key := func(o row) string {
		if strings.HasPrefix(o.alert, sourceHost+":") {
			return o.m.Title + " " + o.what[:1]
		}
		return ""
	}
	by := map[string][]row{}
	for _, o := range list {
		if k := key(o); k != "" {
			by[k] = append(by[k], o)
		}
	}
	var out [][]row
	for _, o := range list {
		l := by[key(o)]
		switch {
		case len(l) < together:
			out = append(out, []row{o})
		case l[0].alert == o.alert:
			out = append(out, l)
		}
	}
	return out
}

func joined(l []row) send.Message {
	m := l[0].m
	var names []string
	for _, o := range l {
		names = append(names, o.m.Host)
		m.Urgent = m.Urgent || o.m.Urgent
	}
	last := map[bool]string{true: "answer again", false: "do not answer"}[m.Tone == send.OK]
	if t := m.Title; t != "Does not answer" && t != "Answers again" {
		last = strings.ToLower(t[:1]) + t[1:]
		m.Title = fmt.Sprintf("%d hosts: %s", len(l), last)
	} else {
		m.Title = fmt.Sprintf("%d hosts %s", len(l), last)
	}
	m.Body = strings.Join(names, ", ") + "."
	m.Host = ""
	ids := make([]string, len(l))
	for i, o := range l {
		ids[i] = o.m.ID
	}
	m.ID, m.Key = "together "+short(strings.Join(ids, "\n")), "together "+short(strings.Join(names, "\n"))
	return m
}

// settle writes down how it went for what was sent together.
func (s *Service) settle(ctx context.Context, c *channel, list []row, now time.Time, failed error) error {
	s.work.Lock()
	var errs []error
	lost, tries, first, due := 0, 0, now, now
	for _, o := range list {
		if o.first.IsZero() {
			o.first = now
		}
		o.tries++
		tries = max(tries, o.tries)
		if o.first.Before(first) {
			first = o.first
		}
		if failed == nil {
			errs = append(errs, s.arrived(ctx, o, now))
			continue
		}
		wait := backoff(o.tries)
		most := tryFor
		if o.what != "end" {
			if open, err := s.stillOpen(ctx, o.alert); err == nil && open {
				most = tryForOpen
			}
		}
		if now.Sub(o.first) >= tryFor {
			wait = 15 * time.Minute
		}
		wait = max(wait, send.RetryAfter(failed))
		if errors.Is(failed, send.ErrNever) || now.Add(wait).Sub(o.first) > most {
			lost++
			errs = append(errs, s.told(ctx, o.alert, c.ID, o.what, now, failed.Error()+".", false), s.unqueue(ctx, o))
			continue
		}
		due = now.Add(wait)
		_, err := s.db.ExecContext(ctx, `UPDATE alert_out SET first = ?, due = ?, tries = ? WHERE alert = ? AND channel = ? AND what = ?`, ms(o.first), ms(due), o.tries, o.alert, o.channel, o.what)
		errs = append(errs, err)
	}
	s.mu.Lock()
	if due.After(now) {
		s.pause[c.ID] = due
	} else {
		delete(s.pause, c.ID)
	}
	s.mu.Unlock()
	s.work.Unlock()
	errs = append(errs, s.change(ctx, c.ID, func(c *channel) {
		switch {
		case failed == nil:
			c.Last, c.Failed = now.UTC(), nil
		case c.Failed != nil:
			f := *c.Failed
			f.Why, f.Lost = failed.Error()+".", f.Lost+lost
			c.Failed = &f
		case lost > 0 || tries >= failsAfter:
			c.Failed = &Failure{Since: first.UTC(), Why: failed.Error() + ".", Fix: fixOf(c.Kind), Lost: lost}
		}
	}))
	s.kick(0)
	s.changed()
	return errors.Join(errs...)
}

func backoff(tries int) time.Duration {
	steps := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}
	return steps[min(max(tries, 1), len(steps))-1]
}

func (s *Service) unqueue(ctx context.Context, o row) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM alert_out WHERE alert = ? AND channel = ? AND what = ?`, o.alert, o.channel, o.what)
	return err
}

func (s *Service) arrived(ctx context.Context, o row, now time.Time) error {
	if err := errors.Join(s.told(ctx, o.alert, o.channel, o.what, now, "", false), s.unqueue(ctx, o)); err != nil || o.what == "end" {
		return err
	}
	// It ended while this was on its way, so nobody was found to tell.
	a, err := s.one(ctx, o.alert)
	if err != nil || a == nil || a.open() || a.kind == "test" {
		return err
	}
	return s.over(ctx, a.id, send.Message{Host: a.host, Title: "Over: " + a.title, Body: "It lasted " + long(a.ended.Sub(a.at)) + "."})
}

// stillOpen says whether an alert goes on.
func (s *Service) stillOpen(ctx context.Context, id string) (bool, error) {
	if strings.HasPrefix(id, sourceDocker+":") {
		return true, nil // what is over is taken out (over)
	}
	a, err := s.one(ctx, id)
	return a != nil && a.open(), err
}
