package judge

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/send"
)

const (
	// resident is how long a container has to be there before anybody misses
	// it: one that does a job and ends is not gone.
	resident = 6 * time.Hour
	// takeover is how long before or after a container's end the one that
	// takes its place may come. A release starts the new one first, or ends
	// the old one first.
	takeover = 15 * time.Minute
	// shortLife: one that was replaced sooner did not work, and it counts as
	// restarted.
	shortLife = 10 * time.Minute
	// proven is how long a new one has to run before it takes a place.
	proven = time.Minute
	// removed: an alert about a container that somebody removed ends by itself
	// after this.
	removedAfter = time.Hour
	// many containers gone at once are one alert.
	many       = 3
	maxLines   = 250
	maxStarts  = 60
	restartLog = 10 * time.Minute // one event for restarts in this time
)

// Line is a container and those that took its place after it.
type Line struct {
	Key    string      `json:"key"` // the first one's ID
	ID     string      `json:"id"`  // the latest one's
	Name   string      `json:"name,omitempty"`
	First  time.Time   `json:"first"`
	Began  time.Time   `json:"began"`
	Gone   time.Time   `json:"gone,omitzero"`
	Old    bool        `json:"old,omitempty"` // it was there before the probe
	Inode  uint64      `json:"inode,omitempty"`
	Kills  uint64      `json:"kills,omitempty"`
	Memory int64       `json:"memory,omitempty"`
	Limit  int64       `json:"limit,omitempty"`
	Starts []time.Time `json:"starts,omitempty"`
	Untold int         `json:"untold,omitempty"` // restarts that no event says yet
	Told   time.Time   `json:"told,omitzero"`
	Sick   bool        `json:"sick,omitempty"`
	Off    bool        `json:"off,omitempty"`   // gone because the server restarted
	Asked  []string    `json:"asked,omitempty"` // the rules that have said that it is gone
}

func (l *Line) title() string {
	if l.Name != "" {
		return l.Name
	}
	return "Container " + l.ID
}

func (l *Line) resident(now time.Time) bool { return l.Old || now.Sub(l.First) >= resident }

func (j *Judge) name(id string) string {
	if n := j.names[id]; n != "" {
		return n
	}
	if j.Config != nil {
		return j.Config.Names[id]
	}
	return ""
}

// rename gives the containers the names that have become known.
func (j *Judge) rename() {
	for _, l := range j.Lines {
		if n := j.name(l.ID); n != "" {
			l.Name = n
		}
	}
}

// role is a container's name without what a release changes in it: numbers,
// hashes and colours. shop-web-1 and shop-web-2 are both shop-web.
func role(name string) string {
	parts := strings.FieldsFunc(name, func(r rune) bool { return r == '-' || r == '_' || r == '.' })
	var out []string
	for _, p := range parts {
		if p == "blue" || p == "green" || p == "old" || p == "new" || strings.ContainsAny(p, "0123456789") {
			continue
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return name
	}
	return strings.Join(out, "-")
}

// heir says whether a new container with this name can take l's place.
func (l *Line) heir(name string) bool {
	return name == "" || l.Name == "" || name == l.Name || role(name) == role(l.Name)
}

func (j *Judge) containers(in Input) {
	now := in.Now
	j.rename()
	known := make(map[string]*Line, len(j.Lines))
	for _, l := range j.Lines {
		known[l.ID] = l
	}
	started := in.Started
	if in.Rebooted {
		// All that come back were started by that.
		started = nil
		for _, l := range j.Lines {
			l.Inode, l.Kills = 0, 0
		}
	}

	// Who is gone or was started again.
	killed := in.Killed
	var suspects []*Line
	for _, l := range j.Lines {
		c, here := in.Containers[l.ID]
		n := started[l.ID]
		switch {
		case here && l.Gone.IsZero():
			if again := c.Inode != l.Inode && l.Inode != 0; again {
				n = max(n, 1)
				l.Kills = 0
				suspects = append(suspects, l)
			} else if c.Inode != 0 {
				// The same as last time: we saw this start already.
				n = 0
			}
		case here:
			// Back, under the same ID.
			if n = max(n, 1); l.Off || in.Rebooted {
				n = 0
			} else {
				l.Untold += n
				l.Told = time.Time{}
			}
			l.Gone, l.Off, l.Asked, l.Kills = time.Time{}, false, nil, 0
			l.Began = now
			j.restarted(l, n, now)
			n = 0
		case l.Gone.IsZero():
			l.Gone, l.Off = now, in.Rebooted
			suspects = append(suspects, l)
			if !l.Off {
				j.Event(now, probe.Event{Kind: probe.EventGone, Container: l.ID})
			}
		case n > 0:
			// It came and went between two looks.
			l.Gone, l.Off, l.Asked = now, false, nil
			suspects = append(suspects, l)
		}
		if n > 0 {
			j.restarted(l, n, now)
			l.Untold += n
		}
		if l.Untold > 0 && now.Sub(l.Told) >= restartLog {
			j.Event(now, probe.Event{Kind: probe.EventNew, Container: l.ID, Limit: l.Limit, Count: l.Untold})
			l.Untold, l.Told = 0, now
		}
		if here {
			if c.Kills > l.Kills {
				killed -= int(min(c.Kills-l.Kills, 1<<20))
				l.Limit = c.Limit
				j.oom(l, in)
			}
			l.Inode, l.Kills, l.Memory, l.Limit = c.Inode, c.Kills, c.Memory, c.Limit
		}
	}

	// Who is new.
	for id, c := range in.Containers {
		if known[id] != nil || len(j.Lines) >= maxLines {
			continue
		}
		l := &Line{Key: id, ID: id, Name: j.name(id), First: now, Began: now, Old: !j.Looked, Inode: c.Inode, Memory: c.Memory, Limit: c.Limit}
		if j.Looked {
			j.Event(now, probe.Event{Kind: probe.EventNew, Container: id, Limit: c.Limit})
			if c.Kills > 0 {
				killed -= int(min(c.Kills, 1<<20))
				j.oom(l, in)
			}
		}
		l.Kills = c.Kills
		j.Lines = append(j.Lines, l)
		if n := started[id] - 1; n > 0 && j.Looked {
			j.restarted(l, n, now)
			l.Untold += n
		}
	}
	if killed > 0 && j.Looked {
		j.oomOf(suspects, killed, in)
	}
	j.Looked = true
	j.inherit(now)
	j.restarts(in)
	j.gone(now)

	// Those nobody will ask about again.
	watched := map[string]bool{}
	for _, a := range j.Alerts {
		if a.Ended == nil {
			for _, m := range a.Members {
				watched[m] = true
			}
		}
	}
	j.Lines = slices.DeleteFunc(j.Lines, func(l *Line) bool {
		if l.Gone.IsZero() || watched[l.Key] {
			return false
		}
		old := now.Sub(l.Gone)
		return old > goneOpen || old > time.Hour && !l.resident(l.Gone)
	})
}

func (j *Judge) restarted(l *Line, n int, now time.Time) {
	for range min(n, maxStarts) {
		l.Starts = append(l.Starts, now)
	}
	if extra := len(l.Starts) - maxStarts; extra > 0 {
		l.Starts = slices.Delete(l.Starts, 0, extra)
	}
}

// inherit puts a new container in the place of one that is gone.
func (j *Judge) inherit(now time.Time) {
	var taken []*Line
	for _, l := range j.Lines {
		if l.Gone.IsZero() {
			continue
		}
		wait := takeover
		if j.missed(l) {
			wait = goneOpen
		}
		var best *Line
		for _, n := range j.Lines {
			// Free is one that is new itself, and took nobody's place.
			if n == l || !n.Gone.IsZero() || n.Old || n.Key != n.ID || slices.Contains(taken, n) || !l.heir(n.Name) {
				continue
			}
			if now.Sub(n.Began) < proven || n.Began.Before(l.Gone.Add(-takeover)) || n.Began.After(l.Gone.Add(wait)) {
				continue
			}
			same := n.Name != "" && l.Name != "" && role(n.Name) == role(l.Name)
			if best == nil || same && role(best.Name) != role(l.Name) || !same && n.Limit == l.Limit && best.Limit != l.Limit {
				best = n
			}
		}
		if best == nil {
			continue
		}
		taken = append(taken, best)
		if l.Gone.Sub(l.Began) < shortLife && l.Key != l.ID {
			j.restarted(l, 1, now)
		}
		l.ID, l.Began, l.Gone, l.Sick, l.Off, l.Asked = best.ID, best.Began, time.Time{}, best.Sick, false, nil
		l.Inode, l.Kills, l.Memory, l.Limit = best.Inode, best.Kills, best.Memory, best.Limit
		l.Starts = append(l.Starts, best.Starts...)
		if best.Name != "" {
			l.Name = best.Name
		}
	}
	j.Lines = slices.DeleteFunc(j.Lines, func(l *Line) bool { return slices.Contains(taken, l) })
}

// missed says whether an alert is open about l being gone.
func (j *Judge) missed(l *Line) bool {
	return slices.ContainsFunc(j.Alerts, func(a *Alert) bool {
		return a.Ended == nil && slices.Contains(a.Members, l.Key)
	})
}

func containerRule(r *probe.Rule) (within time.Duration, times int) {
	within, times = minutes(r.Minutes), int(r.Value)
	if within <= 0 {
		within = 10 * time.Minute
	}
	return within, times
}

func (j *Judge) restarts(in Input) {
	now := in.Now
	j.rules(probe.RuleContainer, func(r *probe.Rule) {
		within, times := containerRule(r)
		if times <= 0 {
			return
		}
		for _, l := range j.Lines {
			n := 0
			for _, t := range l.Starts {
				if now.Sub(t) < within {
					n++
				}
			}
			about := "loop:" + l.Key
			if a := j.open(key(r.ID, about)); a != nil && !l.Gone.IsZero() && now.Sub(l.Gone) > removedAfter {
				// It does not restart any more, it stays away; whoever was
				// told knows about it.
				l.Asked = append(l.Asked, r.ID)
				j.drop(a, now)
				continue
			}
			j.watch(now, matter{
				rule: r, about: about, set: func(a *probe.Alert) { a.Container = l.ID }, tone: send.Bad,
				calm: quickCalm, value: float64(n), bad: n >= times, good: n == 0 && l.Gone.IsZero(),
				words: func(a *Alert, _ time.Duration) words {
					var first, last time.Time
					all := 0
					for _, t := range l.Starts {
						if t.Before(a.Began.Add(-within)) {
							continue
						}
						if all++; first.IsZero() || t.Before(first) {
							first = t
						}
						if t.After(last) {
							last = t
						}
					}
					return loopWords(l.title(), max(all, int(a.Value)), max(n, int(a.Value)), max(last.Sub(first), time.Minute), within)
				},
			})
		}
	})
}

func (j *Judge) gone(now time.Time) {
	j.rules(probe.RuleContainer, func(r *probe.Rule) {
		within, _ := containerRule(r)
		var due []*Line
		for _, l := range j.Lines {
			if l.Gone.IsZero() || now.Sub(l.Gone) < within || !l.resident(l.Gone) || now.Sub(l.Gone) > goneOpen {
				continue
			}
			if slices.Contains(l.Asked, r.ID) {
				continue
			}
			if j.open(key(r.ID, "loop:"+l.Key)) != nil {
				continue // "keeps restarting" says more
			}
			due = append(due, l)
		}
		if len(due) >= many {
			j.lost(r, due, now)
		} else {
			for _, l := range due {
				j.lost(r, []*Line{l}, now)
			}
		}
		for _, a := range j.Alerts {
			if a.Ended != nil || a.Rule != r.ID || len(a.Members) == 0 {
				continue
			}
			j.back(a, now)
		}
	})
}

func (j *Judge) lost(r *probe.Rule, lines []*Line, now time.Time) {
	about, since := "gone:"+lines[0].Key, lines[0].Gone
	names := make([]string, len(lines))
	for i, l := range lines {
		names[i] = l.title()
		if l.Gone.Before(since) {
			since = l.Gone
		}
	}
	slices.Sort(names)
	if len(lines) > 1 {
		about = "gone:" + strconv.Itoa(len(lines)) + ":" + lines[0].Key
	}
	a := j.raise(now, since, matter{rule: r, about: about, tone: send.Bad})
	if a == nil {
		return
	}
	for _, l := range lines {
		a.Members = append(a.Members, l.Key)
		l.Asked = append(l.Asked, r.ID)
	}
	if len(lines) == 1 {
		a.Container = lines[0].ID
	}
	w := goneWords(names, now.Sub(since))
	a.Title, a.Body = w.Title, w.Body
}

// back ends an alert about containers that are gone: when all of them are
// there again, or nobody will miss them.
func (j *Judge) back(a *Alert, now time.Time) {
	gone, removed := 0, 0
	var names []string
	for _, l := range j.Lines {
		if !slices.Contains(a.Members, l.Key) {
			continue
		}
		names = append(names, l.title())
		if l.Gone.IsZero() {
			continue
		}
		gone++
		// Docker does not list it any more: somebody removed it.
		if c := j.Config; c != nil && len(c.Names) > 0 && c.Made.After(l.Gone.Add(time.Minute)) && c.Names[l.ID] == "" {
			removed++
		}
	}
	slices.Sort(names)
	switch {
	case len(names) == 0 || gone > 0 && gone == removed && now.Sub(a.Began) > removedAfter || now.Sub(a.Began) > goneOpen:
		j.drop(a, now)
	case gone > 0:
		a.Calm = time.Time{}
	default:
		if a.Calm.IsZero() {
			a.Calm = now
		}
		if now.Sub(a.Calm) < j.pause(a.Key, quickCalm) {
			return
		}
		w := goneWords(names, a.Calm.Sub(a.Began))
		a.Title, a.Body, a.OverT, a.OverB = w.PastTitle, w.PastBody, w.OverTitle, w.OverBody
		j.end(a, now)
	}
}

// oom is that something in l was ended for lack of memory.
func (j *Judge) oom(l *Line, in Input) {
	j.Event(in.Now, probe.Event{Kind: probe.EventOOM, Container: l.ID, Limit: l.Limit, Count: 1})
	j.short(in, "oom:"+l.Key, func(a *Alert, n int) (string, string) {
		a.Container = l.ID
		return oomWords(l.title(), l.Limit, in.Memory-in.Sample.Memory, in.Memory, n)
	})
}

// oomOf finds out who it was, when no cgroup says so: a container that ends
// takes its count along. If exactly one container ended or was started again
// in these seconds, or exactly one of them was near its limit, it was that.
func (j *Judge) oomOf(suspects []*Line, n int, in Input) {
	near := slices.DeleteFunc(slices.Clone(suspects), func(l *Line) bool { return l.Limit <= 0 || l.Memory < l.Limit/2 })
	switch {
	case len(suspects) == 1:
		j.oom(suspects[0], in)
	case len(near) == 1:
		j.oom(near[0], in)
	default:
		j.Event(in.Now, probe.Event{Kind: probe.EventOOM, Count: n})
		j.short(in, "oom:", func(a *Alert, n int) (string, string) {
			return oomWords("", 0, in.Memory-in.Sample.Memory, in.Memory, n)
		})
	}
}

// short raises or renews an alert about lack of memory. It has no end that
// anybody could see, so it is over after a day, without a word.
func (j *Judge) short(in Input, about string, text func(a *Alert, n int) (string, string)) {
	j.rules(probe.RuleOOM, func(r *probe.Rule) {
		a := j.open(key(r.ID, about))
		if a == nil {
			if a = j.raise(in.Now, in.Now, matter{rule: r, about: about, tone: send.Bad}); a == nil {
				return
			}
			a.Value, a.Worst = 1, 0
		}
		a.Worst++
		a.Fresh = in.Now
		a.Title, a.Body = text(a, int(a.Worst))
		j.touch(a, in.Now)
	})
}
