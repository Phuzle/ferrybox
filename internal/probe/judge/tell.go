package judge

import (
	"cmp"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/send"
)

// waits are the pauses between tries: about 30 minutes together.
var waits = []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute}

const (
	// keepUntold is how long an alert that is over waits for the end of quiet
	// hours, or of a snooze.
	keepUntold = 24 * time.Hour
	// maxAnHour is how many messages a channel gets in an hour. More wait.
	maxAnHour = 30
)

// step is a message to a channel, and how it went.
type step struct {
	At    *time.Time `json:"at,omitempty"`
	Error string     `json:"error,omitempty"`
	Tries int        `json:"tries,omitempty"`
	First time.Time  `json:"first,omitzero"`
	Next  time.Time  `json:"next,omitzero"`
	Lost  bool       `json:"lost,omitempty"` // given up
}

func (s *step) waiting(now time.Time) bool {
	return s.At == nil && !s.Lost && !s.Next.After(now)
}

type delivery struct {
	Start step `json:"start,omitzero"`
	End   step `json:"end,omitzero"`
}

// Message is one to send now.
type Message struct {
	Channel send.Channel
	send.Message
	alert string
	end   bool
}

func (a *Alert) public() probe.Alert {
	out := a.Alert
	out.Told = nil
	for id, d := range a.To {
		if d.Start.At != nil || d.Start.Error != "" {
			out.Told = append(out.Told, probe.Told{Channel: id, At: d.Start.At, Error: d.Start.Error})
		}
	}
	slices.SortFunc(out.Told, func(a, b probe.Told) int { return strings.Compare(a.Channel, b.Channel) })
	return out
}

func (a *Alert) told() bool {
	for _, d := range a.To {
		if d.Start.At != nil {
			return true
		}
	}
	return false
}

// momentary: it was over when it was noticed, so its end is no reason not to
// tell it.
func (a *Alert) momentary() bool { return a.Kind == probe.RuleRestart }

// Due are the messages to send now. Each is asked for again until Done.
func (j *Judge) Due(now time.Time) []Message {
	if j.Config == nil {
		return nil
	}
	var out []Message
	for _, a := range j.Alerts {
		r := j.rule(a)
		if r == nil || a.Drop {
			continue
		}
		if j.silent(a, r, now) {
			if a.Ended == nil && !a.told() && !a.Quiet {
				a.Quiet = true
				j.touch(a, now)
			}
			if a.momentary() && !a.told() && !a.Quiet {
				a.Quiet = true
				j.touch(a, now)
			}
			continue
		}
		for _, c := range j.Config.Channels {
			if !slices.Contains(r.Channels, c.ID) || j.full(c.ID, now) {
				continue
			}
			d := a.To[c.ID]
			if d == nil {
				d = &delivery{}
			}
			switch {
			case a.Ended == nil || a.momentary():
				if d.Start.waiting(now) {
					out = append(out, j.message(a, c, false))
				}
			case d.Start.At != nil:
				if a.OverT != "" && d.End.waiting(now) {
					out = append(out, j.message(a, c, true))
				}
			case d.Start.Tries > 0:
				// It began and was over while the channel did not answer: one
				// message says both. If it was given up, there is one more
				// try.
				if d.End.waiting(now) {
					out = append(out, j.message(a, c, true))
				}
			}
			// Over before anybody was told, because it was quiet: nobody is.
		}
	}
	return out
}

func (j *Judge) message(a *Alert, c send.Channel, end bool) Message {
	m := Message{Channel: c, alert: a.ID, end: end}
	m.ID, m.Key, m.Tone, m.Urgent = a.ID+"|begin", a.ID, a.Tone, a.Urgent
	m.Host, m.Title, m.Body, m.At = j.Config.Host, a.Title, a.Body, a.At
	if !end {
		return m
	}
	m.ID, m.Tone, m.Urgent, m.At = a.ID+"|end", send.OK, false, *a.Ended
	d := a.To[c.ID]
	if d.Start.At != nil {
		m.Title, m.Body = a.OverT, a.OverB
	} else {
		// Its beginning never arrived there.
		m.Body = strings.TrimSpace(a.Body + " It is over.")
	}
	return m
}

func (j *Judge) full(channel string, now time.Time) bool {
	list := slices.DeleteFunc(j.Recent[channel], func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	if len(list) == 0 {
		delete(j.Recent, channel)
	} else {
		j.Recent[channel] = list
	}
	return len(list) >= maxAnHour
}

// Done says how a message went. wait is how long the service asked to be left
// alone, 0 if it did not.
func (j *Judge) Done(now time.Time, m Message, err error, wait time.Duration) {
	id := m.Channel.ID
	state := j.Channels[id]
	at := now.UTC().Truncate(time.Second)
	lost := false
	for _, a := range j.Alerts {
		if a.ID != m.alert {
			continue
		}
		if a.To == nil {
			a.To = map[string]*delivery{}
		}
		d := a.To[id]
		if d == nil {
			d = &delivery{}
			a.To[id] = d
		}
		s := &d.Start
		if m.end {
			s = &d.End
		}
		s.Tries++
		if s.First.IsZero() {
			s.First = now
		}
		if err == nil {
			s.At, s.Error = &at, ""
			if m.end && d.Start.At == nil {
				d.Start.At, d.Start.Error = &at, ""
			}
			a.Quiet = false
		} else {
			s.Error = short(err.Error())
			if m.end && d.Start.At == nil {
				d.Start.Error = s.Error
			}
			if errors.Is(err, send.ErrNever) || s.Tries > len(waits) {
				s.Lost, lost = true, true
			} else {
				s.Next = now.Add(max(waits[s.Tries-1], min(wait, waits[len(waits)-1])))
			}
		}
		j.touch(a, now)
	}
	if err == nil {
		state = probe.ChannelState{Sent: &at}
		j.Recent[id] = append(j.Recent[id], now)
	} else {
		if state.Failed == nil {
			state.Failed = &at
		}
		state.Error = short(err.Error())
		if lost {
			state.Lost++
		}
	}
	j.Channels[id] = state
}

// Reached says how a sign of life to a channel went, which is no message.
func (j *Judge) Reached(now time.Time, channel string, err error) {
	state := j.Channels[channel]
	if err == nil {
		// The failure of a test stays long enough to be read.
		if state.Failed == nil || now.Sub(*state.Failed).Abs() < 50*time.Second {
			return
		}
		state.Failed, state.Error, state.Lost = nil, "", 0
	} else {
		if state.Failed == nil {
			at := now.UTC().Truncate(time.Second)
			state.Failed = &at
		}
		state.Error = short(err.Error())
	}
	j.Channels[channel] = state
}

// Tried says how a test message to a channel went. A failure is as of now,
// also when the channel failed before: that is how ferrybox knows this one's.
func (j *Judge) Tried(now time.Time, channel string, err error) {
	at := now.UTC().Truncate(time.Second)
	if err == nil {
		j.Channels[channel] = probe.ChannelState{Sent: &at}
		return
	}
	state := j.Channels[channel]
	state.Failed, state.Error = &at, cmp.Or(short(err.Error()), "It could not be sent")
	j.Channels[channel] = state
}

// short keeps an error to a line.
func short(s string) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	if len(s) > 200 {
		s = strings.ToValidUTF8(s[:200], "") + "…"
	}
	return s
}

// silent says whether an alert is not to be told now.
func (j *Judge) silent(a *Alert, r *probe.Rule, now time.Time) bool {
	for _, s := range j.Config.Snoozes {
		if s.Rule == a.Rule && (s.Until == nil || s.Until.After(now)) && j.isAbout(a, s.About) {
			return true
		}
	}
	return !r.Urgent && j.Config.Quiet != nil && inQuiet(*j.Config.Quiet, now)
}

// isAbout: a snooze names a container by its ID or, as that changes with
// every release, by its name.
func (j *Judge) isAbout(a *Alert, about string) bool {
	if about == "" || about == a.Mount || about == a.Peer || about == a.Container {
		return true
	}
	k, _ := strings.CutPrefix(a.Key, a.Rule+"|")
	_, k, _ = strings.Cut(k, ":")
	return slices.ContainsFunc(j.Lines, func(l *Line) bool {
		return (l.Name == about || l.ID == about || l.Key == about) && (l.Key == k || len(a.Members) == 1 && a.Members[0] == l.Key)
	})
}

// inQuiet says whether now is between From and To on the user's clock.
func inQuiet(q probe.Quiet, now time.Time) bool {
	from, ok1 := clock(q.From)
	to, ok2 := clock(q.To)
	if !ok1 || !ok2 || from == to {
		return false
	}
	east := 0
	for i, o := range q.Offsets {
		if i == 0 || !o.At.After(now) {
			east = o.Seconds
		}
	}
	t := now.UTC().Add(time.Duration(east) * time.Second)
	at := t.Hour()*60 + t.Minute()
	if from < to {
		return at >= from && at < to
	}
	return at >= from || at < to
}

// clock reads "22:00" as minutes of the day.
func clock(s string) (int, bool) {
	h, m, ok := strings.Cut(s, ":")
	a, err1 := strconv.Atoi(h)
	b, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || a < 0 || a > 24 || b < 0 || b > 59 {
		return 0, false
	}
	return (a*60 + b) % (24 * 60), true
}

// tidy forgets alerts that are over and told, or that nobody will be told of.
func (j *Judge) tidy(now time.Time) {
	for _, a := range j.Alerts {
		if a.Ended != nil {
			continue
		}
		// Those about lack of memory end by themselves; those about a
		// container that nobody remembers have no other end.
		_, about, _ := strings.Cut(a.Key, "|")
		kind, line, _ := strings.Cut(about, ":")
		lost := (kind == "loop" || kind == "sick") && (a.Kind == probe.RuleContainer || a.Kind == probe.RuleHealth) &&
			!slices.ContainsFunc(j.Lines, func(l *Line) bool { return l.Key == line })
		if lost || a.Kind == probe.RuleOOM && now.Sub(a.Fresh) >= oomOpen {
			j.drop(a, now)
		}
	}
	j.Alerts = slices.DeleteFunc(j.Alerts, func(a *Alert) bool {
		if a.Ended == nil {
			return false
		}
		r := j.rule(a)
		if a.Drop || r == nil || now.Sub(a.Over) > keepUntold {
			return true
		}
		if !a.momentary() && !a.told() && a.Quiet {
			return true
		}
		for _, c := range j.Config.Channels {
			if !slices.Contains(r.Channels, c.ID) {
				continue
			}
			d := a.To[c.ID]
			if d == nil {
				d = &delivery{}
			}
			done := func(s step) bool { return s.At != nil || s.Lost }
			switch {
			case a.momentary():
				if !done(d.Start) {
					return false
				}
			case d.Start.At != nil:
				if a.OverT != "" && !done(d.End) {
					return false
				}
			case d.Start.Tries > 0:
				if !done(d.End) {
					return false
				}
			}
		}
		return true
	})
}
