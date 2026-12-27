// Package judge decides what is an alert, by the rules of a Config, and whom
// to tell. It has no clock, no files and no network: it is told what was
// measured and when, and its State can be written down and taken up again.
package judge

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/send"
)

const (
	// calmLeast and calmMost are how long a value has to be good before its
	// alert is over. It is as long as the rule's own time, within these.
	calmLeast = 5 * time.Minute
	calmMost  = 15 * time.Minute
	// A value that goes up and down: each time it comes back within
	// pauseWithin, its alert stays open twice as long, up to pauseMost.
	pauseWithin = 6 * time.Hour
	pauseMost   = 2 * time.Hour
	// quickCalm is the same for what is either there or not.
	quickCalm = 2 * time.Minute
	// oomOpen is how long an alert about lack of memory stays, since the last
	// time; goneOpen how long one about a container that never comes back.
	oomOpen  = 24 * time.Hour
	goneOpen = 24 * time.Hour
	// unseen is how long nothing may be measured before what was about to
	// become an alert begins anew.
	unseen = 3 * time.Minute
	// refresh is how often the figures in an open alert's text are renewed.
	refresh = time.Hour
	// maxOpen is a stop for what nobody thought of.
	maxOpen = 100
)

// State is what a Judge has to remember. The probe writes it down as JSON.
type State struct {
	Alerts []*Alert             `json:"alerts,omitempty"` // open, or ended and not told to all
	Since  map[string]time.Time `json:"since,omitempty"`  // by key: since when it is bad, before it is an alert
	Past   map[string]past      `json:"past,omitempty"`   // by key: how often it came back
	Lines  []*Line              `json:"lines,omitempty"`  // the containers
	Looked bool                 `json:"looked,omitempty"` // it has seen the containers before
	Last   time.Time            `json:"last,omitzero"`    // the last Tick
	EventN int64                `json:"event,omitempty"`  // the last event's ID

	Channels map[string]probe.ChannelState `json:"channels,omitempty"`
	Recent   map[string][]time.Time        `json:"recent,omitempty"` // by channel: what was sent within the hour
}

type past struct {
	N    int       `json:"n"`
	Last time.Time `json:"last"`
}

// Alert is one with what only the probe needs to know about it.
type Alert struct {
	probe.Alert
	Key     string               `json:"key"`
	Began   time.Time            `json:"began"`          // as At, but moved along when the clock jumps
	Over    time.Time            `json:"over,omitzero"`  // as Ended
	Calm    time.Time            `json:"calm,omitzero"`  // since when it is good again
	Fresh   time.Time            `json:"fresh,omitzero"` // when its text was made
	Members []string             `json:"members,omitempty"`
	Tone    string               `json:"tone,omitempty"`
	OverT   string               `json:"over_title,omitempty"` // what is told when it is over; "" is nothing
	OverB   string               `json:"over_body,omitempty"`
	Drop    bool                 `json:"drop,omitempty"` // ended without a word
	To      map[string]*delivery `json:"to,omitempty"`   // by channel
}

// Pace is how fast a disk fills up. Known is false before there is a day of
// figures.
type Pace struct {
	PerDay float64 // bytes
	Known  bool
}

// Seen is a container as just read.
type Seen struct {
	probe.Use
	Inode uint64
	Kills uint64
}

// Input is what was measured in the last 15 seconds.
type Input struct {
	Now        time.Time
	Sample     probe.Sample
	Disks      []probe.Disk
	Memory     int64 // the server's
	Pace       map[string]Pace
	Containers map[string]Seen
	Started    map[string]int // how often each was started since the last Tick; nil: not known
	Killed     int            // ended for lack of memory since the last Tick, anywhere
	Rebooted   bool           // the first Tick after the server started
	Peers      map[string]bool
	Health     map[string]Health // nil: not asked
}

// Health is what Docker says about a container.
type Health struct {
	Name    string
	Healthy bool
}

// Judge works by the Config, which may be nil.
type Judge struct {
	State
	Config *probe.Config

	names   map[string]string // from the health part, which knows them at once
	changed map[string]*Alert
	events  []probe.Event
}

// New takes up an earlier State.
func New(s State, c *probe.Config) *Judge {
	j := &Judge{State: s, changed: map[string]*Alert{}}
	if j.Since == nil {
		j.Since = map[string]time.Time{}
	}
	if j.Past == nil {
		j.Past = map[string]past{}
	}
	if j.Channels == nil {
		j.Channels = map[string]probe.ChannelState{}
	}
	if j.Recent == nil {
		j.Recent = map[string][]time.Time{}
	}
	j.Alerts = slices.DeleteFunc(j.Alerts, func(a *Alert) bool { return a == nil })
	j.Lines = slices.DeleteFunc(j.Lines, func(l *Line) bool { return l == nil })
	j.Config = c
	return j
}

// SetConfig changes the rules. An alert whose rule is gone ends without a
// word.
func (j *Judge) SetConfig(c *probe.Config, now time.Time) {
	j.Config = c
	for _, a := range j.Alerts {
		if a.Ended == nil && j.rule(a) == nil {
			j.drop(a, now)
		}
	}
	for id := range j.Channels {
		if !slices.ContainsFunc(c.Channels, func(x send.Channel) bool { return x.ID == id }) {
			delete(j.Channels, id)
			delete(j.Recent, id)
		}
	}
	for key := range j.Since {
		if !slices.ContainsFunc(c.Rules, func(r probe.Rule) bool { return strings.HasPrefix(key, r.ID+"|") }) {
			delete(j.Since, key)
		}
	}
	j.rename()
}

// Copy is what this Judge knows of the containers, for one with other rules.
func (j *Judge) Copy() State {
	s := State{Looked: j.Looked, Last: j.Last}
	for _, l := range j.Lines {
		n := *l
		n.Starts, n.Asked = slices.Clone(l.Starts), nil
		s.Lines = append(s.Lines, &n)
	}
	return s
}

// Release gives away the alerts, when there are no rules any more.
func (j *Judge) Release() []*Alert {
	out := j.Alerts
	j.Alerts = nil
	return out
}

// Adopt goes on with those of the open alerts that there is a rule for, and
// that nothing is known of yet. An alert that went to channels goes on only
// where one of them is: else it is somebody else's. It gives the rest.
func (j *Judge) Adopt(list []*Alert, now time.Time) (rest []*Alert) {
	for _, a := range list {
		ours := len(a.To) == 0
		for id := range a.To {
			ours = ours || slices.ContainsFunc(j.Config.Channels, func(c send.Channel) bool { return c.ID == id })
		}
		if !ours || a.Ended != nil || j.rule(a) == nil || j.open(a.Key) != nil {
			rest = append(rest, a)
			continue
		}
		n := *a
		n.Members = slices.Clone(a.Members)
		n.To = make(map[string]*delivery, len(a.To))
		for id, d := range a.To {
			if slices.ContainsFunc(j.Config.Channels, func(c send.Channel) bool { return c.ID == id }) {
				was := *d
				n.To[id] = &was
			}
		}
		j.Alerts = append(j.Alerts, &n)
		for _, l := range j.Lines {
			if slices.Contains(n.Members, l.Key) && !slices.Contains(l.Asked, n.Rule) {
				l.Asked = append(l.Asked, n.Rule)
			}
		}
		j.touch(&n, now)
	}
	return rest
}

func (j *Judge) rule(a *Alert) *probe.Rule {
	if j.Config == nil {
		return nil
	}
	for i := range j.Config.Rules {
		if r := &j.Config.Rules[i]; r.ID == a.Rule && r.Kind == a.Kind {
			return r
		}
	}
	return nil
}

func (j *Judge) rules(kind string, do func(r *probe.Rule)) {
	if j.Config == nil {
		return
	}
	for i := range j.Config.Rules {
		if j.Config.Rules[i].Kind == kind {
			do(&j.Config.Rules[i])
		}
	}
}

// Changed are the alerts that changed since the last call, as they are now.
func (j *Judge) Changed() []probe.Alert {
	out := make([]probe.Alert, 0, len(j.changed))
	for _, a := range j.changed {
		out = append(out, a.public())
	}
	clear(j.changed)
	slices.SortFunc(out, func(a, b probe.Alert) int {
		return cmp.Or(a.At.Compare(b.At), strings.Compare(a.ID, b.ID))
	})
	return out
}

// Events are what happened since the last call.
func (j *Judge) Events() []probe.Event {
	out := j.events
	j.events = nil
	return out
}

// Event writes down that something happened. Its ID grows, also when the
// files began anew.
func (j *Judge) Event(now time.Time, e probe.Event) {
	j.EventN = max(j.EventN+1, now.UnixMilli())
	e.ID = j.EventN
	if e.At.IsZero() {
		e.At = now
	}
	e.At = e.At.UTC().Truncate(time.Second)
	j.events = append(j.events, e)
}

// touch says that an alert changed. Changed only grows, also within a second
// and when the clock is set back: ferrybox takes nothing that is not newer.
func (j *Judge) touch(a *Alert, now time.Time) {
	at := now.UTC().Truncate(time.Millisecond)
	if !at.After(a.Changed) {
		at = a.Changed.Add(time.Millisecond)
	}
	a.Changed = at
	j.changed[a.ID] = a
}

// Shift moves everything that is counted from along with a clock that
// jumped, so that 10 minutes stay 10 minutes.
func (j *Judge) Shift(d time.Duration) {
	move := func(t *time.Time) {
		if !t.IsZero() {
			*t = t.Add(d)
		}
	}
	move(&j.Last)
	for k, t := range j.Since {
		j.Since[k] = t.Add(d)
	}
	for k, p := range j.Past {
		p.Last = p.Last.Add(d)
		j.Past[k] = p
	}
	for _, l := range j.Lines {
		for _, t := range []*time.Time{&l.First, &l.Began, &l.Gone, &l.Told} {
			move(t)
		}
		for i := range l.Starts {
			move(&l.Starts[i])
		}
	}
	for _, a := range j.Alerts {
		for _, t := range []*time.Time{&a.Began, &a.Over, &a.Calm, &a.Fresh} {
			move(t)
		}
		for _, d := range a.To {
			for _, s := range []*step{&d.Start, &d.End} {
				move(&s.First)
				move(&s.Next)
			}
		}
	}
	for _, list := range j.Recent {
		for i := range list {
			move(&list[i])
		}
	}
}

func key(rule, about string) string { return rule + "|" + about }

func (j *Judge) open(k string) *Alert {
	for _, a := range j.Alerts {
		if a.Key == k && a.Ended == nil {
			return a
		}
	}
	return nil
}

// words are an alert's texts: Title and Body while it is open, Past when it
// is over, Over to tell that; "" tells nothing.
type words struct {
	Title, Body         string
	PastTitle, PastBody string
	OverTitle, OverBody string
}

// what a rule looks at.
type matter struct {
	rule  *probe.Rule
	about string // a mount, a peer, a container's line; "" is the server
	set   func(a *probe.Alert)
	tone  string
	hold  time.Duration // how long it has to be bad
	calm  time.Duration
	bad   bool // it is over the line
	good  bool // it is well under it
	value float64
	// better: a smaller value is worse (days that are left).
	better bool
	words  func(a *Alert, for_ time.Duration) words
}

// watch raises, renews and ends the alert of one rule about one thing.
func (j *Judge) watch(now time.Time, m matter) {
	k := key(m.rule.ID, m.about)
	a := j.open(k)
	if a == nil {
		if !m.bad {
			delete(j.Since, k)
			return
		}
		since, ok := j.Since[k]
		if !ok {
			since = now
			j.Since[k] = now
		}
		if now.Sub(since) < m.hold {
			return
		}
		delete(j.Since, k)
		if a = j.raise(now, since, m); a == nil {
			return
		}
		j.say(a, m, now)
		return
	}
	worse := m.value > a.Worst
	if m.better {
		worse = m.value < a.Worst
	}
	if worse && !m.good {
		a.Worst = m.value
	}
	if !m.good {
		a.Calm = time.Time{}
		if now.Sub(a.Fresh) >= refresh {
			j.say(a, m, now)
			j.touch(a, now)
		}
		return
	}
	if a.Calm.IsZero() {
		a.Calm = now
	}
	if now.Sub(a.Calm) >= j.pause(k, m.calm) {
		j.say(a, m, now)
		j.end(a, now)
	}
}

// say makes the texts of now.
func (j *Judge) say(a *Alert, m matter, now time.Time) {
	end := now
	if !a.Calm.IsZero() {
		end = a.Calm
	}
	w := m.words(a, end.Sub(a.Began))
	a.Title, a.Body, a.Fresh = w.Title, w.Body, now
	if !a.Calm.IsZero() {
		a.Title, a.Body = w.PastTitle, w.PastBody
	}
	a.OverT, a.OverB = w.OverTitle, w.OverBody
}

func (j *Judge) raise(now, since time.Time, m matter) *Alert {
	n := 0
	for _, a := range j.Alerts {
		if a.Ended == nil {
			n++
		}
	}
	if n >= maxOpen {
		return nil
	}
	k := key(m.rule.ID, m.about)
	a := &Alert{Key: k, Began: since, Fresh: now, Tone: m.tone}
	a.Rule, a.Kind, a.Urgent = m.rule.ID, m.rule.Kind, m.rule.Urgent
	a.At = since.UTC().Truncate(time.Second)
	a.ID = k + "|" + strconv.FormatInt(a.At.Unix(), 10)
	a.Value, a.Worst = m.value, m.value
	if m.set != nil {
		m.set(&a.Alert)
	}
	j.Alerts = append(j.Alerts, a)
	j.touch(a, now)
	return a
}

// pause is how long it has to be good: longer each time that it came back.
func (j *Judge) pause(k string, calm time.Duration) time.Duration {
	return max(calm, min(calm<<min(j.Past[k].N, 10), pauseMost))
}

func (j *Judge) end(a *Alert, now time.Time) {
	over := now
	if !a.Calm.IsZero() {
		over = a.Calm
	}
	a.Over = now
	at := over.UTC().Truncate(time.Second)
	if at.Before(a.At) {
		at = a.At
	}
	a.Ended = &at
	j.Past[a.Key] = past{N: j.Past[a.Key].N + 1, Last: now}
	j.touch(a, now)
}

// drop ends an alert that is of no interest any more.
func (j *Judge) drop(a *Alert, now time.Time) {
	a.Drop = true
	j.end(a, now)
}

func minutes(n int) time.Duration { return time.Duration(n) * time.Minute }

func calmFor(hold time.Duration) time.Duration { return min(max(hold, calmLeast), calmMost) }

// Tick takes in what was measured, and raises and ends alerts.
func (j *Judge) Tick(in Input) {
	in.Now = in.Now.UTC().Truncate(time.Second)
	now := in.Now
	if j.Last.IsZero() || now.Sub(j.Last) > unseen {
		clear(j.Since)
		for _, a := range j.Alerts {
			a.Calm = time.Time{}
		}
	}
	for id, h := range in.Health {
		if j.names == nil {
			j.names = map[string]string{}
		}
		if h.Name != "" {
			j.names[id] = h.Name
		}
	}
	for id := range j.names {
		if _, ok := in.Health[id]; !ok && in.Health != nil {
			delete(j.names, id)
		}
	}
	j.containers(in)
	j.disks(in)
	j.server(in)
	j.peers(in)
	j.health(in)
	j.Last = now
	for k, p := range j.Past {
		if now.Sub(p.Last) > pauseWithin && j.open(k) == nil {
			delete(j.Past, k)
		}
	}
	j.tidy(now)
}

func (j *Judge) disks(in Input) {
	for _, d := range in.Disks {
		if d.Size <= 0 {
			continue
		}
		full := 100 * float64(d.Used) / float64(d.Size)
		left := d.Size - d.Used
		pace := in.Pace[d.Mount]
		set := func(a *probe.Alert) { a.Mount = d.Mount }
		isFull := false
		j.rules(probe.RuleDisk, func(r *probe.Rule) {
			hold := minutes(r.Minutes)
			isFull = isFull || full >= r.Value
			j.watch(in.Now, matter{
				rule: r, about: d.Mount, set: set, tone: send.Bad, hold: hold, calm: calmFor(hold), value: full,
				bad: full >= r.Value, good: full < r.Value-min(2, r.Value/20),
				words: func(a *Alert, long time.Duration) words { return diskWords(d, full, left, pace, a.Worst, long) },
			})
		})
		j.rules(probe.RuleDiskSoon, func(r *probe.Rule) {
			days := 1e6
			if pace.Known && pace.PerDay > 0 {
				days = min(float64(left)/pace.PerDay, days)
			}
			k := key(r.ID, d.Mount)
			if isFull && j.open(k) == nil {
				// The other rule says it already.
				delete(j.Since, k)
				return
			}
			if !pace.Known {
				return
			}
			j.watch(in.Now, matter{
				rule: r, about: d.Mount, set: set, tone: send.Warn, hold: time.Hour, calm: 6 * time.Hour, value: days, better: true,
				bad: days <= float64(r.Days), good: days > float64(r.Days)*1.25+1,
				words: func(a *Alert, long time.Duration) words { return soonWords(d, full, days, a.Worst, pace) },
			})
		})
	}
	// A disk that is not there any more.
	for _, a := range j.Alerts {
		if a.Ended == nil && a.Mount != "" && len(in.Disks) > 0 && !slices.ContainsFunc(in.Disks, func(d probe.Disk) bool { return d.Mount == a.Mount }) {
			if a.Calm.IsZero() {
				a.Calm = in.Now
			}
			if in.Now.Sub(a.Calm) > calmMost {
				j.drop(a, in.Now)
			}
		}
	}
}

func (j *Judge) server(in Input) {
	s := in.Sample
	if in.Memory > 0 && s.Memory > 0 {
		used := 100 * float64(s.Memory) / float64(in.Memory)
		j.rules(probe.RuleMemory, func(r *probe.Rule) {
			hold := minutes(r.Minutes)
			j.watch(in.Now, matter{
				rule: r, tone: send.Warn, hold: hold, calm: calmFor(hold), value: used,
				bad: used >= r.Value, good: used < r.Value-min(3, r.Value/20),
				words: func(a *Alert, long time.Duration) words {
					return memoryWords(r.Value, used, in.Memory-s.Memory, in.Memory, a.Worst, long, j.biggest(in))
				},
			})
		})
	}
	j.rules(probe.RuleCPU, func(r *probe.Rule) {
		hold := minutes(r.Minutes)
		j.watch(in.Now, matter{
			rule: r, tone: send.Warn, hold: hold, calm: calmFor(hold), value: s.CPU,
			bad: s.CPU >= r.Value, good: s.CPU < r.Value-min(5, r.Value/10),
			words: func(a *Alert, long time.Duration) words {
				return cpuWords(r.Value, s.CPU, a.Worst, long, j.busiest(in))
			},
		})
	})
}

// Booted says that the server started. seen is when the probe last ran on
// it before, off how long it was off.
func (j *Judge) Booted(now, boot, seen time.Time, clean bool) {
	at := boot
	if at.IsZero() || at.After(now) {
		at = now
	}
	from := seen.UTC().Truncate(time.Second)
	j.Event(now, probe.Event{Kind: probe.EventBoot, At: at, From: &from, Clean: clean})
	j.rules(probe.RuleRestart, func(r *probe.Rule) {
		m := matter{rule: r, tone: send.Warn}
		a := j.raise(now, at, m)
		if a == nil {
			return
		}
		a.Title, a.Body = bootWords(at.Sub(seen), clean)
		ended := a.At
		a.Ended, a.Over = &ended, now
	})
}

func (j *Judge) peers(in Input) {
	if len(in.Peers) == 0 {
		return
	}
	any := false
	for _, ok := range in.Peers {
		any = any || ok
	}
	if !any && len(in.Peers) > 1 {
		// None of several answers: more likely it is this server's own
		// network.
		return
	}
	for peer, ok := range in.Peers {
		j.rules(probe.RulePeer, func(r *probe.Rule) {
			j.watch(in.Now, matter{
				rule: r, about: peer, set: func(a *probe.Alert) { a.Peer = peer }, tone: send.Bad,
				hold: minutes(r.Minutes), calm: quickCalm, bad: !ok, good: ok,
				words: func(a *Alert, long time.Duration) words { return peerWords(peer, j.host(), long) },
			})
		})
	}
	for _, a := range j.Alerts {
		if _, ok := in.Peers[a.Peer]; a.Peer != "" && !ok && a.Ended == nil {
			j.drop(a, in.Now)
		}
	}
}

func (j *Judge) host() string {
	if j.Config == nil || j.Config.Host == "" {
		return "This server"
	}
	return j.Config.Host
}

func (j *Judge) health(in Input) {
	if in.Health == nil {
		return
	}
	for _, l := range j.Lines {
		h, ok := in.Health[l.ID]
		ok = ok && l.Gone.IsZero()
		// One that is gone, or has no check now, is not sick any more.
		sick := ok && !h.Healthy
		if ok && l.Sick != sick {
			kind := probe.EventHealthy
			if sick {
				kind = probe.EventUnhealthy
			}
			j.Event(in.Now, probe.Event{Kind: kind, Container: l.ID})
		}
		l.Sick = sick
		j.rules(probe.RuleHealth, func(r *probe.Rule) {
			j.watch(in.Now, matter{
				rule: r, about: "sick:" + l.Key, set: func(a *probe.Alert) { a.Container = l.ID }, tone: send.Bad,
				hold: minutes(r.Minutes), calm: quickCalm, bad: l.Sick, good: !l.Sick,
				words: func(a *Alert, long time.Duration) words { return healthWords(l.title(), long) },
			})
		})
	}
}
