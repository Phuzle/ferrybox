package docker

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// One problem is told once: what follows from it, or comes back after a short
// while, is in the list without another word.

const (
	// sameAgain is how soon after its end the same problem of a container is
	// the same alert, and sameFor how long after its beginning at most: what
	// comes and goes for days is told once a day.
	sameAgain = 4 * time.Hour
	sameFor   = 24 * time.Hour

	// backStays is how long what came back may go on until it is told again,
	// and spokenMost how long an alert about Docker's memory may speak for a
	// container: what lasts is always told, however it began.
	backStays  = 15 * time.Minute
	spokenMost = time.Hour

	// memoryWait is how long the alert about Docker's memory may take to come
	// after what follows from it.
	memoryWait = lowMemoryAfter + 2*time.Minute

	mostNamed = 3 // containers in a sentence
)

// earlier is the alert that a is the same as: of the same container, and over
// for a short while only.
func (x *Alerts) earlier(a *alert) *alert {
	if a.key.object == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), alertWrite)
	defer cancel()
	list, err := x.readAlerts(ctx, `WHERE kind = ? AND object = ? AND ended > ? AND at > ? ORDER BY ended DESC, id DESC LIMIT 1`,
		a.key.kind, a.key.object, a.at.Add(-sameAgain).UnixMilli(), a.at.Add(-sameFor).UnixMilli())
	if err != nil {
		x.log.Warn("docker alerts: the earlier ones cannot be read", "err", err)
	}
	if err != nil || len(list) == 0 {
		return nil
	}
	return list[0]
}

// reopen has a go on as now says. on: its kind is to be told. How often
// something was ended for memory is counted by who found it.
func (a *alert) reopen(now *alert, on bool) {
	a.ended, a.clear, a.said = time.Time{}, time.Time{}, now.said
	a.tone, a.urgent, a.title, a.body = now.tone, now.urgent, now.title, now.body
	m, n := &a.more, &now.more
	m.Began = now.at
	m.Said, m.Seen, m.Limit, m.CPU, m.Exit, m.Held = n.Said, n.Seen, n.Limit, n.CPU, n.Exit, ""
	if m.Kernel == "" || n.Kernel == kernelRead {
		m.Kernel = n.Kernel
	}
	if a.key.kind != AlertOOM {
		m.Times, m.Last = max(1, m.Times)+1, now.at
	}
	a.step(now.at, "It is back")
	for _, s := range n.Steps {
		if len(m.Steps) < mostSteps {
			m.Steps = append(m.Steps, s)
		}
	}
	for _, f := range n.Facts {
		a.fact(f.Label, f.Text)
	}
	// Whoever snoozed it is still told when that is over.
	a.pending = on && (!a.told || a.until.After(now.at))
	if a.told {
		a.back, m.Back = true, true
	}
}

// speaks says whether the alert k is open, and one that the user hears of.
func (x *Alerts) speaks(k alertKey) bool {
	return x.open[k] != nil && x.settings.Kinds[k.kind] && !x.muted[k]
}

// ofMemory are the kinds that often follow from too little memory.
func ofMemory(kind string) bool { return kind == AlertOOM || kind == AlertHealth }

// speaker is the kind of another open alert that speaks for a, or "": that
// the container keeps restarting, or that Docker has too little memory.
func (x *Alerts) speaker(a *alert) string {
	switch {
	case a.key.object == "" || a.key.kind == AlertCrashLoop:
		return ""
	case x.speaks(alertKey{AlertCrashLoop, a.key.object}):
		return AlertCrashLoop
	case !ofMemory(a.key.kind) || a.more.Alone:
		return ""
	case x.speaks(alertKey{AlertOOM, ""}):
		return AlertOOM
	case x.speaks(alertKey{AlertLowMemory, ""}):
		return AlertLowMemory
	}
	return ""
}

// spokenFor says whether nothing is to be said of a now, as another open
// alert speaks for it. One about Docker's memory can go on for days, so it
// does that only for a while.
func (x *Alerts) spokenFor(a *alert, c Container, at time.Time) bool {
	switch x.speaker(a) {
	case "":
		return false
	case AlertCrashLoop:
		return true // about the same container, and told
	}
	return at.Sub(a.began()) < spokenMost || !x.wrong(a, c, at)
}

// stays says whether a, whose end was told, came back and does not go away.
func (x *Alerts) stays(a *alert, c Container, at time.Time) bool {
	return a.told && a.more.Back && at.Sub(a.began()) >= backStays && x.wrong(a, c, at)
}

// wrong says whether c still has the problem of a at this moment, not only
// had it a while ago.
func (x *Alerts) wrong(a *alert, c Container, at time.Time) bool {
	switch a.key.kind {
	case AlertOOM: // Docker may be about to start it again
		return !isUp(c) && at.Sub(a.more.Last) >= goneSettle
	case AlertHealth:
		return c.State == StateUnhealthy
	case AlertCrashLoop:
		l := x.loops[a.key.object]
		return l != nil && len(l.times) > 0 && at.Sub(l.last) < loopQuiet && c.State != StateStopped
	}
	return a.clear.IsZero() && at.After(x.live) // it was looked at
}

// cover is for a when it began or happened again: another alert speaks for
// it, or no longer does.
func (x *Alerts) cover(a *alert, at time.Time) {
	if a.key.object == "" {
		return
	}
	// A limit of its own is another problem than a full machine.
	a.more.Alone = a.key.kind == AlertOOM && !machineLow(x.snap) && (a.more.Kernel == kernelRead || a.more.Limit > 0)
	if ofMemory(a.key.kind) && !a.more.Alone {
		x.hit(a.key.object)
	}
	switch by := x.speaker(a); {
	case by != "" && !a.told && a.more.Held == "":
		a.more.Held = by
		a.step(at, "ferrybox does not send this alert: another one that is open speaks for it")
	case by == "" && a.more.Held != "":
		a.more.Held, a.pending = "", !a.told
	}
}

// coverAll has a, which is about Docker's memory and just began, speak for
// what waited for it.
func (x *Alerts) coverAll(a *alert) {
	for _, c := range slices.SortedFunc(maps.Values(x.open), func(a, b *alert) int { return cmp.Compare(a.id, b.id) }) {
		if ofMemory(c.key.kind) && c.key.object != "" && c.pending && !c.began().Before(a.at.Add(-time.Minute)) {
			x.cover(c, a.at)
			x.keep(c)
		}
	}
}

// waits says whether a is held back for a moment: Docker's memory may be the
// reason, and the alert about that comes a bit later.
func (x *Alerts) waits(a *alert, at time.Time) bool {
	last := a.began()
	if a.more.Last.After(last) {
		last = a.more.Last
	}
	if a.key.object == "" || !ofMemory(a.key.kind) || a.more.Alone || at.Sub(last) >= memoryWait {
		return false
	}
	return x.settings.Kinds[AlertLowMemory] && machineLow(x.snap) || x.settings.Kinds[AlertOOM] && len(x.oom.suspects) > 0
}

// past says whether a held alert is not worth a word any more, now that
// nothing speaks for it: its container was ended for memory and runs again,
// or was told of as one that keeps restarting.
func (a *alert) past(c Container) bool {
	return a.key.kind == AlertOOM && a.more.Held != "" && (a.more.Held == AlertCrashLoop || isUp(c))
}

// again is alert.again, for one that may be told now.
func (x *Alerts) again(a *alert, at time.Time) {
	a.again(at)
	x.cover(a, at)
}

// hit has the open alerts about Docker's memory count a container.
func (x *Alerts) hit(name string) {
	for _, kind := range []string{AlertOOM, AlertLowMemory} {
		a := x.open[alertKey{kind, ""}]
		if a == nil || len(a.more.Hit) >= mostKeep || slices.Contains(a.more.Hit, name) {
			continue
		}
		a.more.Hit = append(a.more.Hit, name)
		x.keep(a)
	}
}

// text is the whole of what a says: also how often, and for how many
// containers it speaks.
func (a *alert) text() string {
	text := a.body
	if a.key.kind != AlertOOM {
		text += a.often() // for memory it is in the body
	}
	return text + a.hits()
}

// hits says which containers a speaks for. Those that the kernel ended are
// named by themselves.
func (a *alert) hits() string {
	var names []string
	for _, n := range a.more.Hit {
		if !slices.ContainsFunc(a.more.Killed, func(k AlertKilled) bool { return k.Container == n }) {
			names = append(names, n)
		}
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return " Meanwhile, " + names[0] + " ran out of memory, was killed or failed its health check."
	}
	return fmt.Sprintf(" Meanwhile, %d containers ran out of memory, were killed or failed their health check: %s.", len(names), someOf(names))
}

// someOf names the first ones: a, b, c and 4 more.
func someOf(names []string) string {
	last := names[len(names)-1]
	if n := len(names) - mostNamed; n > 0 {
		names, last = names[:mostNamed+1], fmt.Sprintf("%d more", n)
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + last
}

// killedIn says in how many containers the kernel ended something, if in more
// than one.
func (a *alert) killedIn() string {
	in := map[string]bool{}
	for _, k := range a.more.Killed {
		if k.Container != "" {
			in[k.Container] = true
		}
	}
	if len(in) < 2 {
		return ""
	}
	return fmt.Sprintf(" in %d containers", len(in))
}
