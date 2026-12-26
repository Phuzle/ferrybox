package docker

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Preview is what a rule would have done in the last 7 days. Nothing is done
// for it.
type Preview struct {
	Text string `json:"text"` // the rule as a sentence
	// From is when it begins: 7 days ago, or when ferrybox began to watch.
	From time.Time `json:"from"`
	// Measured is false when there is no history at all yet.
	Measured bool `json:"measured"`
	// Total is how often it would have done something, and Runs are the last
	// of these times, the newest first.
	Total int          `json:"total"`
	Runs  []PreviewRun `json:"runs"`
	// Spared are the containers it leaves alone, as they are protected.
	Spared []string `json:"spared"`
	// Note says how exact this is.
	Note string `json:"note"`
}

// PreviewRun is one time that a rule would have done something.
type PreviewRun struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

const (
	previewDays = 7
	previewRuns = 50
)

const (
	noteMinutes  = "Worked out from the average of each minute, with the limits of today. Containers that are gone are not in it."
	noteSchedule = "It goes by what ran at that time. Containers that are gone are not in it."
	noteOutages  = "ferrybox writes these down only while it runs."
)

// minutes reads the history of a container, or of the machine, into to: its
// first point is the minute first. A time that nobody measured is not ok.
func (s *store) minutes(ctx context.Context, name string, first int64, to []point) error {
	clear(to)
	put := func(at int64, p point) {
		if i := at/60 - first; p.ok && i >= 0 && i < int64(len(to)) {
			to[i] = p
		}
	}
	p := span{step: time.Minute, n: len(to), from: fromMinutes}
	detail := s.waiting(name) // before the tables: see series
	var id int64
	err := s.conn.QueryRowContext(ctx, `SELECT id FROM docker_series WHERE name = ?`, name).Scan(&id)
	if err == nil {
		err = s.read(ctx, id, p, first*60, (first+int64(len(to)))*60, detail, put)
	} else if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	putDetail(detail, p, put)
	return err
}

// preview goes through the history with a rule.
func (x *Rules) preview(ctx context.Context, kind RuleKind, set RuleSettings) (Preview, error) {
	x.tryOut.Lock() // it reads much: one at a time
	defer x.tryOut.Unlock()
	if err := ctx.Err(); err != nil {
		return Preview{}, err
	}
	now := x.now()
	all := x.Engine.Containers().Containers
	_, st := x.Engine.Client()
	t := &tryout{ctx: ctx, store: x.Engine.store, set: set, kind: kind, all: all, machine: st.Machine, now: now, zone: x.zone()}
	t.n = previewDays * 24 * 60
	t.first = now.Unix()/60 - int64(t.n)
	out := Preview{Text: set.text(kind), From: now.AddDate(0, 0, -previewDays).UTC(), Runs: []PreviewRun{}, Spared: spared(kind, &set, all)}
	t.host = make([]point, t.n)
	if err := t.store.minutes(ctx, machineName, t.first, t.host); err != nil {
		return Preview{}, err
	}
	if i := slices.IndexFunc(t.host, func(p point) bool { return p.ok }); i >= 0 {
		out.Measured = true
		if i > 60 { // an hour less is still the 7 days
			out.From = t.at(i).UTC()
		}
	}
	var err error
	switch kind {
	case RuleSchedule:
		out.Note = noteSchedule
		err = t.schedule()
	case RuleThreshold:
		out.Note = noteMinutes
		err = t.full()
	case RuleIdle, RuleTests:
		out.Note = noteMinutes
		err = t.idle()
	case RuleRepair:
		out.Note = noteOutages
		var list []outage
		if list, err = x.db.outages(now.AddDate(0, 0, -previewDays)); err == nil {
			t.repair(list)
		}
	}
	if err != nil {
		return Preview{}, err
	}
	slices.SortStableFunc(t.runs, func(a, b PreviewRun) int { return b.At.Compare(a.At) })
	out.Total = len(t.runs)
	out.Runs = append(out.Runs, t.runs[:min(len(t.runs), previewRuns)]...)
	return out, nil
}

// tryout is one dry run.
type tryout struct {
	ctx     context.Context
	store   *store
	kind    RuleKind
	set     RuleSettings
	all     []Container
	machine *Machine
	now     time.Time
	zone    *time.Location
	first   int64 // the minute of index 0
	n       int
	host    []point // the machine's
	runs    []PreviewRun
}

// at is the end of the minute i, when a rule looks at it.
func (t *tryout) at(i int) time.Time { return time.Unix((t.first+int64(i)+1)*60, 0) }

func (t *tryout) add(at time.Time, format string, a ...any) {
	t.runs = append(t.runs, PreviewRun{At: at.UTC(), Text: fmt.Sprintf(format, a...)})
}

// free are the containers the rule may do something to.
func (t *tryout) free() []Container {
	var out []Container
	for _, c := range t.all {
		if t.set.about(t.kind, &c) && !(c.Protected && t.set.stops(t.kind)) {
			out = append(out, c)
		}
	}
	return out
}

// full is a threshold rule: each container for itself.
func (t *tryout) full() error {
	verb := map[string]string{doTell: "Tell you about", doRestart: "Restart", doStop: "Stop", doLimit: "Limit"}[t.set.Do]
	pause := int(t.set.cooldown() / time.Minute)
	points := make([]point, t.n)
	for _, c := range t.free() {
		if t.set.Do == doLimit && t.set.limited(&c) {
			continue
		}
		if err := t.store.minutes(t.ctx, c.Name, t.first, points); err != nil {
			return err
		}
		var sp spell
		last := -pause
		for i, p := range points {
			if !p.ok {
				continue
			}
			percent, known := t.set.share(p, &c, t.machine)
			sp.put(t.first+int64(i), known && percent >= float64(t.set.Percent), percent)
			if sp.minutes() < int64(t.set.Minutes) || i-last < pause {
				continue
			}
			t.add(t.at(i), "%s %s: %s", verb, c.Name, t.set.tooMuch(sp))
			last = i
			if t.set.Do == doLimit {
				break // from then on it could not
			}
			if t.set.Do != doTell {
				sp = spell{} // it began anew
			}
		}
	}
	return nil
}

// What a container did in a minute, for the idle rules.
const (
	minuteUnknown = iota
	minuteIdle
	minuteBusy
)

// idle is an idle rule: containers together, as one that is needed stays.
func (t *tryout) idle() error {
	free := t.free()
	// Those that need one of them count too.
	names := map[string]bool{}
	for _, c := range free {
		names[c.Name] = true
	}
	for more := true; more; {
		more = false
		for _, c := range t.all {
			if !names[c.Name] && slices.ContainsFunc(c.DependsOn, func(d string) bool { return names[d] }) {
				names[c.Name], more = true, true
			}
		}
	}
	type box struct {
		minutes []uint8
		quiet   spell
		done    bool  // stopped in this spell
		low     int   // when it was last stopped for the memory
		lowOf   int64 // and in which time of little memory
	}
	pause := int(t.set.cooldown() / time.Minute)
	boxes := map[string]*box{}
	points := make([]point, t.n)
	var known []Container
	for _, c := range t.all {
		if !names[c.Name] {
			continue
		}
		if err := t.store.minutes(t.ctx, c.Name, t.first, points); err != nil {
			return err
		}
		b := &box{minutes: make([]uint8, t.n), low: -pause}
		for i, p := range points {
			switch {
			case !p.ok:
			case idleIn(p):
				b.minutes[i] = minuteIdle
			default:
				b.minutes[i] = minuteBusy
			}
		}
		boxes[c.Name] = b
		c.State = StateStopped // until the history says that it ran
		known = append(known, c)
	}
	long := int64(t.set.Hours) * 60
	quiet := func(c *Container) bool { return boxes[c.Name].quiet.minutes() >= long }
	var low spell
	for i := range t.n {
		minute := t.first + int64(i)
		if t.set.LowMemory && t.host[i].ok && t.machine != nil {
			low.put(minute, (&Machine{Memory: t.machine.Memory, MemoryUsed: t.host[i].mem * memUnit}).memoryLow(), 0)
		}
		for k := range known {
			b := boxes[known[k].Name]
			if b.minutes[i] == minuteUnknown {
				if b.quiet.n > 0 && minute-b.quiet.last > spellGap {
					b.quiet = spell{}
				}
				if b.quiet.n == 0 {
					known[k].State = StateStopped
				}
				continue
			}
			known[k].State = StateRunning
			b.quiet.put(minute, b.minutes[i] == minuteIdle, 0)
			if b.quiet.n <= 1 {
				b.done = false
			}
		}
		var stop, full []string
		for k := range known {
			c := &known[k]
			b := boxes[c.Name]
			if b.minutes[i] == minuteUnknown || !t.set.about(t.kind, c) || c.Protected {
				continue
			}
			switch {
			case low.minutes() >= lowFor && low.last == minute && b.lowOf != low.from && i-b.low >= pause:
				b.low, b.lowOf, b.done = i, low.from, true
				full = append(full, c.Name)
			case !b.done && quiet(c) && !needed(known, c.Name, quiet, nil):
				b.done = true
				stop = append(stop, c.Name)
			}
		}
		if len(full) > 0 {
			t.add(t.at(i), "Stop %s: memory was low", namesText(full))
		}
		if len(stop) > 0 {
			t.add(t.at(i), "Stop %s: no activity for %d h", namesText(stop), t.set.Hours)
		}
	}
	return nil
}

// schedule goes by what ran at each of its times.
func (t *tryout) schedule() error {
	stop, _ := parseClock(t.set.StopAt)
	type run struct {
		at    time.Time
		i     int // the minute in which it would have come
		names []string
	}
	var runs []*run
	now := t.now.In(t.zone)
	for day := -previewDays; day <= 0; day++ {
		at := stop.on(now, day)
		if !t.set.dayOK(at) || at.After(now) {
			continue
		}
		// The first minute in which somebody looked, as long as it is still
		// off then.
		until := t.set.offUntil(at)
		for i := int(at.Unix()/60 - t.first); i < t.n && t.first*60+int64(i)*60 < until.Unix(); i++ {
			if i < 0 {
				break // more than 7 days ago
			}
			if t.host[i].ok {
				come := at
				if i > int(at.Unix()/60-t.first)+2 {
					come = t.at(i)
				}
				runs = append(runs, &run{at: come, i: i})
				break
			}
		}
	}
	if len(runs) == 0 {
		return nil
	}
	points := make([]point, t.n)
	for _, c := range t.free() {
		if err := t.store.minutes(t.ctx, c.Name, t.first, points); err != nil {
			return err
		}
		for _, r := range runs {
			if slices.ContainsFunc(points[max(0, r.i-2):min(t.n, r.i+2)], func(p point) bool { return p.ok }) {
				r.names = append(r.names, c.Name)
			}
		}
	}
	for _, r := range runs {
		if len(r.names) == 0 {
			continue
		}
		text := "Stop " + namesText(r.names)
		if t.set.StartAt != "" {
			text += " until " + hourText(t.set.StartAt)
		}
		t.add(r.at, "%s", text)
	}
	return nil
}

// repair goes by the outages that were written down.
func (t *tryout) repair(list []outage) {
	from, only := parseClock(t.set.From)
	to, _ := parseClock(t.set.To)
	for _, o := range list {
		at := o.began.Add(awayFor)
		if only && !within(at.In(t.zone), from, to) {
			at = from.firstAt(at.In(t.zone))
			if o.ended.IsZero() || !at.Before(o.ended) {
				continue
			}
		}
		text := "Repair the connection"
		if !o.ended.IsZero() {
			text += ". It was gone for " + goneText(o.ended.Sub(o.began))
		}
		t.add(at, "%s", text)
	}
}

// goneText is "18 min" or "2 h 5 min".
func goneText(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	switch {
	case m < 1:
		return "less than a minute"
	case m < 60:
		return fmt.Sprintf("%d min", m)
	case m%60 == 0:
		return fmt.Sprintf("%d h", m/60)
	}
	return fmt.Sprintf("%d h %d min", m/60, m%60)
}
