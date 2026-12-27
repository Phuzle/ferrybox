package docker

import (
	"fmt"
	"math"
	"slices"
	"time"
)

// Rules about use and about idleness count in whole minutes, each the average
// of its readings, as the history keeps them. So a dry run, which goes through
// the history with the functions of this file, says what a rule does.

// A container is idle in a minute with less than all of these. They are well
// above what a database does for itself (1% of a core or less), and below one
// page that somebody opens.
const (
	idleCPU     = 2 * 100  // in 0.01 percent of one core, on average
	idleCPUPeak = 10 * 100 // of one reading of 10 seconds
	idleNet     = 500      // bytes a second, in and out together
)

func idleIn(p point) bool {
	return p.cpu < idleCPU && p.cpuMax < idleCPUPeak && p.netIn+p.netOut < idleNet
}

// spell is how long something has been so, in minutes.
type spell struct {
	from, last, n int64
	sum           float64
}

// spellGap: one minute without a reading does not end a spell, as one can be
// lost. More, and nobody knows what was.
const spellGap = 2

// put adds a minute in which it was so, or not, with a figure to average.
func (s *spell) put(minute int64, so bool, v float64) {
	if d := minute - s.last; s.n > 0 && (d > spellGap || d <= 0) {
		*s = spell{}
	}
	if !so {
		*s = spell{}
		return
	}
	if s.n == 0 {
		s.from = minute
	}
	s.last, s.n, s.sum = minute, s.n+1, s.sum+v
}

func (s *spell) minutes() int64 {
	if s.n == 0 {
		return 0
	}
	return s.last - s.from + 1
}

func (s *spell) average() float64 { return s.sum / float64(max(1, s.n)) }

// share is how much of its memory or CPU a container used, in percent. Its own
// is its limit, or all that the machine has. ok is false when that is not
// known.
func (s *RuleSettings) share(p point, c *Container, m *Machine) (percent float64, ok bool) {
	if s.Of == "memory" {
		all := c.MemLimit
		if all == 0 && m != nil {
			all = m.Memory
		}
		if all <= 0 {
			return 0, false
		}
		return 100 * float64(p.mem*memUnit) / float64(all), true
	}
	cores := c.CPULimit
	if cores == 0 && m != nil {
		cores = float64(m.CPUs)
	}
	if cores <= 0 {
		return 0, false
	}
	return float64(p.cpu) * cpuUnit / cores, true
}

// tooMuch is "84% of its memory for 5 min".
func (s *RuleSettings) tooMuch(sp spell) string {
	return fmt.Sprintf("%.0f%% of its %s for %d min", math.Min(100, sp.average()), s.ofText(), sp.minutes())
}

// limited says whether a limit of the rule changes nothing for c.
func (s *RuleSettings) limited(c *Container) bool { return c.CPULimit > 0 && c.CPULimit <= s.Cores }

// lowFor is how many minutes the machine has to have little memory left.
const lowFor = 2

// ruleWatch is what the rules saw of the containers since they last could.
type ruleWatch struct {
	minute int64
	boxes  map[string]*watched // by name
	low    spell
}

// watched is one container: one run of it, as a new one begins from nothing.
type watched struct {
	id    string
	since time.Time
	at    time.Time // of the last reading
	slots []point   // of the minute that goes on
	idle  spell
	full  map[string]*spell // for each threshold rule
}

// forget starts everything over: for a time nobody knows what was.
func (w *ruleWatch) forget() { *w = ruleWatch{boxes: map[string]*watched{}} }

// count takes the readings of a round.
func (w *ruleWatch) count(s Snapshot) {
	here := make(map[string]bool, len(s.Containers))
	for i := range s.Containers {
		c := &s.Containers[i]
		if c.State != StateRunning && c.State != StateUnhealthy {
			continue // a paused one is as the user left it
		}
		here[c.Name] = true
		b := w.boxes[c.Name]
		if b == nil || b.id != c.ID || !b.since.Equal(c.Since) {
			b = &watched{id: c.ID, since: c.Since, full: map[string]*spell{}}
			w.boxes[c.Name] = b
		}
		if u := c.Usage; u != nil && !u.At.Equal(b.at) {
			b.at = u.At
			b.slots = append(b.slots, newPoint(sample{cpu: u.CPU, memory: u.Memory, in: u.NetIn, out: u.NetOut}))
		}
	}
	for name := range w.boxes {
		if !here[name] {
			delete(w.boxes, name)
		}
	}
}

// close ends the minute: it is what the rules go by.
func (w *ruleWatch) close(s Snapshot, rules []*rule) {
	m := s.Status.Machine
	if m != nil && s.At.Sub(s.Status.At).Abs() < 3*time.Minute {
		w.low.put(w.minute, m.memoryLow(), 0)
	}
	byName := make(map[string]*Container, len(s.Containers))
	for i := range s.Containers {
		byName[s.Containers[i].Name] = &s.Containers[i]
	}
	for name, b := range w.boxes {
		p := merge(b.slots)
		b.slots = b.slots[:0]
		c := byName[name]
		if !p.ok || c == nil {
			continue
		}
		b.idle.put(w.minute, idleIn(p), 0)
		for _, r := range rules {
			if r.kind != RuleThreshold {
				continue
			}
			if !r.on || !r.set.about(r.kind, c) {
				delete(b.full, r.id)
				continue
			}
			sp := b.full[r.id]
			if sp == nil {
				sp = &spell{}
				b.full[r.id] = sp
			}
			percent, known := r.set.share(p, c, m)
			sp.put(w.minute, known && percent >= float64(r.set.Percent), percent)
		}
	}
}

// fits says whether b is about the container c as it is now.
func (b *watched) fits(c *Container) bool {
	return b != nil && b.id == c.ID && b.since.Equal(c.Since)
}

// look takes a round.
func (x *Rules) look(s Snapshot) {
	now := s.At.Round(0)
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.Control.turns.quiet(s.At) {
		x.watch.forget() // ferrybox restarts all of Docker: none of it is the containers' doing
		return
	}
	x.lookAway(s, now)
	if s.Status.Health != Healthy {
		x.watch.forget()
		return
	}
	w, minute := &x.watch, now.Unix()/60
	// Asleep, or the clock was set: what was before is not what is now.
	if d := minute - w.minute; w.minute != 0 && (d < 0 || d > spellGap) {
		w.forget()
	}
	if w.minute != 0 && w.minute != minute {
		w.close(s, x.sorted())
		x.decide(s, now)
	}
	w.minute = minute
	w.count(s)
	x.keepTime(s, now)
}

// decide begins what is due by the minute that is over.
func (x *Rules) decide(s Snapshot, now time.Time) {
	for _, r := range x.sorted() {
		if !r.on || r.stop != nil {
			continue
		}
		switch r.kind {
		case RuleThreshold:
			x.decideFull(r, s, now)
		case RuleIdle, RuleTests:
			x.decideIdle(r, s, now)
		}
	}
}

// ready says whether r may do something to c: it is not protected from it, and
// the last time is long enough ago.
func (x *Rules) ready(r *rule, c *Container, now time.Time) bool {
	if r.set.stops(r.kind) && c.Protected {
		return false
	}
	last, ok := x.acted[actedKey{r.id, c.Name}]
	return !ok || now.Sub(last) >= r.set.cooldown() || last.After(now.Add(time.Minute))
}

func (x *Rules) decideFull(r *rule, s Snapshot, now time.Time) {
	var due []Container
	why := map[string]string{}
	for i := range s.Containers {
		c := &s.Containers[i]
		b := x.watch.boxes[c.Name]
		if !r.set.about(r.kind, c) || !b.fits(c) || !x.ready(r, c, now) || r.set.Do == doLimit && r.set.limited(c) {
			continue
		}
		if sp := b.full[r.id]; sp != nil && sp.minutes() >= int64(r.set.Minutes) {
			due, why[c.Name] = append(due, *c), r.set.tooMuch(*sp)
		}
	}
	if len(due) > 0 {
		x.begin(r, func(j job) { j.full(due, why) })
	}
}

func (x *Rules) decideIdle(r *rule, s Snapshot, now time.Time) {
	long := int64(r.set.Hours) * 60
	low := r.kind == RuleTests && r.set.LowMemory && x.watch.low.minutes() >= lowFor
	quiet := func(c *Container) bool {
		b := x.watch.boxes[c.Name]
		return b.fits(c) && b.idle.minutes() >= long
	}
	// Hours from before the rule was turned on do not count: nothing stops
	// the moment one turns it on.
	young := now.Sub(r.state.Handled) < time.Duration(r.set.Hours)*time.Hour
	var due []Container
	for i := range s.Containers {
		c := &s.Containers[i]
		if r.set.about(r.kind, c) && x.watch.boxes[c.Name].fits(c) && x.ready(r, c, now) && (low || !young && quiet(c) && !needed(s.Containers, c.Name, quiet, nil)) {
			due = append(due, *c)
		}
	}
	if len(due) == 0 {
		return
	}
	why := fmt.Sprintf("no activity for %d h", r.set.Hours)
	if low {
		why = "memory was low"
	}
	x.begin(r, func(j job) { j.idle(due, s.Containers, why) })
}

// needed says whether a container that runs and is not quiet needs name, by
// itself or through others.
func needed(all []Container, name string, quiet func(*Container) bool, seen []string) bool {
	if slices.Contains(seen, name) {
		return false // they need each other
	}
	seen = append(seen, name)
	for i := range all {
		o := &all[i]
		if o.State != StateStopped && slices.Contains(o.DependsOn, name) && (!quiet(o) || needed(all, o.Name, quiet, seen)) {
			return true
		}
	}
	return false
}

// keepTime begins what the schedules have to do by now.
func (x *Rules) keepTime(s Snapshot, now time.Time) {
	if !x.Engine.listed() {
		return // no container is known yet: that is not the same as none
	}
	var loc *time.Location
	for _, r := range x.sorted() {
		if r.kind != RuleSchedule || !r.on || r.stop != nil || now.Before(r.again) {
			continue
		}
		if loc == nil {
			loc = x.zone()
		}
		x.keepSchedule(r, s, now.In(loc))
	}
}

// keepSchedule does one of two things at most: what should be off by now is
// stopped, also when the time for it passed unseen; what should be on again is
// started. So a night that was slept through begins nothing.
func (x *Rules) keepSchedule(r *rule, s Snapshot, now time.Time) {
	var missed func() // says that a stop was not seen
	if stop, ok := r.set.lastStop(now); ok && stop.After(r.state.Handled) {
		if now.Before(r.set.offUntil(stop)) {
			x.begin(r, func(j job) { j.scheduledStop(s, stop) })
			return
		}
		r.state.Handled = stop
		who, when := r.set.who("every container"), hourText(r.set.StopAt)
		missed = func() {
			x.save(r)
			x.note(r, ruleSkipped, "Did not stop %s at %s: %s", who, when, x.whyMissed())
		}
	}
	var due []stoppedBox
	for _, b := range r.stopped {
		if r.set.StartAt != "" && !r.set.offUntil(b.period.In(now.Location())).After(now) {
			due = append(due, b)
		}
	}
	switch {
	case len(due) > 0:
		x.begin(r, func(j job) {
			if missed != nil {
				missed() // first, so that the log has them in this order
			}
			j.scheduledStart(s, due)
		})
	case missed != nil:
		x.wg.Go(missed)
	}
}

// whyMissed is why a time to stop went by.
func (x *Rules) whyMissed() string {
	if host := x.Engine.host(); host != "" {
		return "this computer slept, ferrybox was off, or " + host + " could not be reached"
	}
	return "this computer slept, or Docker or ferrybox was off"
}
