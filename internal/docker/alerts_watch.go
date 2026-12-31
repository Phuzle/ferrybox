package docker

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/notify"
)

// When an alert begins and ends. The end is always further than the
// beginning, or takes its time, so that nothing goes on and off.
const (
	// roundPause is a time without rounds after which nothing that was
	// counted holds: this computer slept. The rounds of a server that nobody
	// looks at are a minute apart.
	roundPause  = 45 * time.Second
	serverPause = slowRound + roundPause

	connectionAfter = 30 * time.Second
	// serverAfter leaves time for a new network, or for the server to restart.
	serverAfter      = 2 * time.Minute
	connectionSettle = 30 * time.Second

	lowMemoryAfter = 3 * time.Minute // three readings
	memoryBack     = 0.25            // left, of the machine's
	lowDiskAfter   = 2 * time.Minute
	diskBack       = 0.12
	roomSettle     = 2 * time.Minute  // with so much left
	roomSlowly     = 15 * time.Minute // with less, but no longer low
	machineFresh   = 3 * time.Minute  // an older reading says nothing

	loopSpan  = 10 * time.Minute
	loopMost  = 5 // restarts in loopSpan
	loopQuiet = 5 * time.Minute

	healthSettle = time.Minute     // once Docker says that it is healthy
	healthSlowly = 5 * time.Minute // as long as it says nothing
	goneSettle   = time.Minute     // stopped, or not there: it may be made again

	logLarge = 1 << 30
	logSmall = logLarge / 5 * 4

	busyShare  = 0.80
	calmShare  = 0.70
	busyAfter  = 15 * time.Minute
	calmSettle = 5 * time.Minute
	// busySmooth is the time over which the CPU is evened out: one idle moment
	// does not start it again.
	busySmooth = 2 * time.Minute

	oomQuiet = 10 * time.Minute // without another one
	oomStale = 24 * time.Hour   // when it does not run again

	bodyEvery = 2 * time.Minute // how often what an alert says is written again
	mostSteps = 40
)

// watching is what the worker knows between two rounds.
type watching struct {
	health              Health
	lastRound, lastLive time.Time
	// away is since when Docker does not answer; zero when it does.
	away time.Time
	// live is when Docker began to answer, or was looked at again.
	live time.Time
	snap Snapshot // the last one that was live
	// since is from when on something looks wrong that is no alert yet.
	since map[alertKey]time.Time
	loops map[string]*loop
	busy  map[string]float64   // the share of its CPU, evened out
	well  map[string]time.Time // when Docker said that it is healthy
	good  []goodNews           // to be told
	oom   oomWatch
	// past is what Docker remembered, by ID, and known the containers that
	// were looked at for it.
	past  map[string][]time.Time
	known map[string]bool
	// looked is until when Docker was watched, also by the ferrybox before, and
	// seen what looked was when Docker last began to answer: what ended for
	// memory until then was told, or is from before ferrybox.
	looked, seen time.Time
}

func newWatching() watching {
	return watching{since: map[alertKey]time.Time{}, loops: map[string]*loop{}, busy: map[string]float64{}, well: map[string]time.Time{}, oom: newOOMWatch(),
		past: map[string][]time.Time{}, known: map[string]bool{}}
}

// loop counts how often Docker started a container again by itself.
type loop struct {
	id       string
	restarts int
	times    []time.Time
	last     time.Time // of a restart, or since when they are counted
	exit     *int
}

type goodNews struct {
	a     *alert
	title string
}

// round looks at one round: what began, what is over, and whom to tell.
func (x *Alerts) round(ctx context.Context, snap Snapshot) {
	at := snap.At.UTC()
	x.mu.Lock()
	opened, over := x.judge(at, snap)
	x.mu.Unlock()
	for _, a := range opened {
		x.look(ctx, a, at)
	}
	for _, a := range over {
		x.lastChart(ctx, a)
	}
	if !x.quiet(at) {
		x.tell(ctx, at)
	}
}

// judge finds what began and what is over. The caller holds x.mu.
func (x *Alerts) judge(at time.Time, snap Snapshot) (opened, over []*alert) {
	st := snap.Status
	x.health = st.Health
	if st.Health == Checking {
		return nil, nil
	}
	pause := x.pause()
	if at.Sub(x.lastRound) > pause {
		x.forget(alertKey{AlertConnection, ""})
	}
	x.lastRound = at
	if x.quiet(at) {
		// ferrybox stops and starts all of Docker now, as it was told to.
		if x.away.IsZero() {
			x.away = at
		}
		x.forget(alertKey{AlertConnection, ""})
		return nil, nil
	}
	if st.Health != Healthy {
		if x.away.IsZero() {
			x.away = at
			if !st.Since.IsZero() && at.Sub(st.Since) < pause {
				x.away = st.Since.UTC()
			}
		}
		// Nothing about containers begins or ends now.
		return x.connection(at, snap)
	}
	opened, over = x.connection(at, snap)
	defer func() { x.lastLive, x.snap = at, snap }()
	if !x.away.IsZero() || at.Sub(x.lastLive) > pause {
		// The first look after a pause is only something to compare with.
		for _, a := range x.open {
			if a.key.kind == AlertConnection {
				continue
			}
			x.forget(a.key)
			if !x.away.IsZero() {
				a.step(at, fmt.Sprintf("Docker answers again. In the %s before, nothing was measured", longText(at.Sub(x.away))))
				x.keep(a)
			}
		}
		clear(x.since)
		clear(x.busy)
		clear(x.loops)
		x.away, x.live = time.Time{}, at
		if x.looked.IsZero() && x.Engine.server == nil {
			x.looked = at // the first start: this is where it begins
		}
		x.seen = x.looked
		for _, c := range snap.Containers {
			x.count(at, c)
		}
		return opened, over
	}

	since := at.Sub(x.lastLive)
	here := make(map[string]bool, len(snap.Containers))
	add := func(o, e *alert) {
		if o != nil {
			opened = append(opened, o)
		}
		if e != nil {
			over = append(over, e)
		}
	}
	m := st.Machine
	if m != nil && at.Sub(st.At) <= machineFresh {
		add(x.lowMemory(at, m, snap))
		add(x.lowDisk(at, m))
		add(nil, x.oomOver(at, m))
	}
	add(x.leftovers(at, snap.Containers))
	for _, c := range snap.Containers {
		here[c.Name] = true
		add(x.crashLoop(at, c))
		add(x.unhealthy(at, c))
		add(x.largeLog(at, c))
		add(x.isBusy(at, since, c, m))
		add(x.pastOOM(at, c), nil)
		add(nil, x.oomContainerOver(at, c))
	}
	for k, a := range x.open {
		if k.object == "" || here[k.object] {
			continue
		}
		settle := goneSettle
		if k.kind == AlertOOM {
			settle = max(settle, oomQuiet-at.Sub(a.more.Last))
		}
		if when, ok := a.wellFor(at, true, settle); ok {
			add(nil, x.end(a, when, "The container was removed. Over", k.object+" was removed"))
		}
	}
	gone := func(name string) bool { return !here[name] }
	maps.DeleteFunc(x.loops, func(n string, _ *loop) bool { return gone(n) })
	maps.DeleteFunc(x.busy, func(n string, _ float64) bool { return gone(n) })
	maps.DeleteFunc(x.well, func(n string, _ time.Time) bool { return gone(n) })
	maps.DeleteFunc(x.since, func(k alertKey, _ time.Time) bool { return k.object != "" && gone(k.object) })
	x.looked = at
	return opened, over
}

// quiet says whether at is in a job of Colima's virtual machine.
func (x *Alerts) quiet(at time.Time) bool { return x.Control != nil && x.Control.turns.quiet(at) }

// pause is the time without rounds after which nothing holds.
func (x *Alerts) pause() time.Duration {
	if x.Engine.server != nil {
		return serverPause
	}
	return roundPause
}

// forget starts the waiting for k anew: for its beginning, or its end.
func (x *Alerts) forget(k alertKey) {
	delete(x.since, k)
	if a := x.open[k]; a != nil {
		a.clear = time.Time{}
	}
}

// wrongFor says whether k looks wrong for so long, and since when.
func (x *Alerts) wrongFor(k alertKey, at time.Time, wrong bool, after time.Duration) (since time.Time, ok bool) {
	if !wrong {
		delete(x.since, k)
		return time.Time{}, false
	}
	since, was := x.since[k]
	if !was {
		since = at
		x.since[k] = at
	}
	if at.Sub(since) < after {
		return since, false
	}
	delete(x.since, k)
	return since, true
}

// wellFor says whether a looks well for so long, and since when.
func (a *alert) wellFor(at time.Time, well bool, settle time.Duration) (since time.Time, ok bool) {
	if !well {
		a.clear = time.Time{}
		return time.Time{}, false
	}
	if a.clear.IsZero() {
		a.clear = at
	}
	return a.clear, at.Sub(a.clear) >= settle
}

func (a *alert) step(at time.Time, text string) {
	if len(a.more.Steps) < mostSteps {
		a.more.Steps = append(a.more.Steps, AlertStep{At: at.UTC(), Text: text})
	}
}

func (a *alert) fact(label, text string) {
	for i, f := range a.more.Facts {
		if f.Label == label {
			a.more.Facts[i].Text = text
			return
		}
	}
	a.more.Facts = append(a.more.Facts, AlertFact{label, text})
}

// begin opens a, or again the one that the same container had a short while
// ago: it gives the one that is open now. It is written, and not told yet.
func (x *Alerts) begin(a *alert) *alert {
	a.at = a.at.UTC()
	a.said = a.at
	since := a.at
	if was := x.earlier(a); was != nil {
		was.reopen(a, x.settings.Kinds[a.key.kind])
		a = was
	} else {
		a.pending = x.settings.Kinds[a.key.kind]
	}
	x.open[a.key] = a
	x.cover(a, since)
	if a.key == (alertKey{AlertOOM, ""}) || a.key == (alertKey{AlertLowMemory, ""}) {
		x.coverAll(a)
	}
	x.keep(a)
	x.log.Info("docker alert: "+a.title, "kind", a.key.kind, "container", a.key.object)
	return a
}

// say changes what a says, now and then.
func (x *Alerts) say(a *alert, at time.Time, body string) {
	if body == a.body || at.Sub(a.said) < bodyEvery {
		return
	}
	a.body, a.said = body, at
	x.keep(a)
}

// end closes a: when it was over, what happened then, and the good news.
func (x *Alerts) end(a *alert, when time.Time, text, good string) *alert {
	if when.Before(a.at) {
		when = a.at
	}
	a.ended = when.UTC()
	a.title = pastTitle(a)
	// The last word is always kept.
	a.more.Steps = append(a.more.Steps, AlertStep{At: a.ended, Text: text})
	delete(x.open, a.key)
	x.keep(a)
	if a.told {
		x.good = append(x.good, goodNews{a, good})
	}
	x.log.Info("docker alert is over: "+a.title, "kind", a.key.kind, "container", a.key.object)
	return a
}

// ---- Docker as a whole

func (x *Alerts) connection(at time.Time, snap Snapshot) (opened, over []*alert) {
	st := snap.Status
	k := alertKey{AlertConnection, ""}
	fault := st.Health == Fault || st.Health == NoPermission
	wrong := fault || st.Health == Unreachable
	after, tries := connectionAfter, "ferrybox asks again every 5 seconds"
	if sv := x.Engine.server; sv != nil {
		after, tries = serverAfter, "ferrybox goes on trying"
		if wrong && x.open[k] == nil && sv.network() == "" {
			wrong = false // this computer is offline, and its user knows
		}
	}
	a := x.open[k]
	if a == nil {
		since, ok := x.wrongFor(k, at, wrong, after)
		if !ok {
			return nil, nil
		}
		if s := st.Since; !s.IsZero() && s.Before(since) && since.Sub(s) < x.pause() {
			since = s
		}
		a = &alert{key: k, tone: toneBad, urgent: true, at: since}
		a.step(since, "Docker stops answering. "+tries)
		a.connection(x.Engine.host(), st)
		a.step(at, a.connectionSeen(st))
		return []*alert{x.begin(a)}, nil
	}
	if wrong && fault != a.more.Fault {
		a.connection(x.Engine.host(), st)
		a.step(at, a.connectionSeen(st))
		x.keep(a)
	}
	since, ok := a.wellFor(at, !wrong, connectionSettle)
	if !ok {
		return nil, nil
	}
	lasted := longText(since.Sub(a.at))
	if st.Health != Healthy {
		a.fact("What still runs", "Nothing: Docker is turned off.")
		return nil, []*alert{x.end(a, since, "Docker is turned off. Over", "Docker is turned off")}
	}
	a.body = "It did not answer for " + lasted + "."
	a.more.Facts = slices.DeleteFunc(a.more.Facts, func(f AlertFact) bool { return f.Label == "What still runs" })
	a.fact("What kept running", keptRunning(snap.Containers, a.at))
	a.fact("Gap in the history", "Nothing was measured in these "+lasted+", so charts show a hole there.")
	return nil, []*alert{x.end(a, since, "Docker answers again. Over", "Docker answers again")}
}

func (x *Alerts) lowMemory(at time.Time, m *Machine, snap Snapshot) (opened, over *alert) {
	k := alertKey{AlertLowMemory, ""}
	low := m.memoryLow()
	a := x.open[k]
	if a == nil {
		since, ok := x.wrongFor(k, at, low, lowMemoryAfter)
		if !ok {
			return nil, nil
		}
		a = &alert{key: k, tone: toneBad, urgent: true, at: since, title: "Memory is running low", body: memoryBody(m, snap.Containers)}
		a.more.Limit = m.Memory
		a.step(since, "Less than "+bytesText(int64(lowMemoryLeft*float64(m.Memory)))+" left")
		return x.begin(a), nil
	}
	if low {
		x.say(a, at, memoryBody(m, snap.Containers))
	}
	if since, ok := a.wellFor(at, !low, settleFor(m.memoryIsBack())); ok {
		return nil, x.end(a, since, bytesText(m.Memory-m.MemoryUsed)+" free again. Over", "Docker has enough memory again")
	}
	return nil, nil
}

func (m *Machine) memoryIsBack() bool {
	return float64(m.Memory-m.MemoryUsed) >= memoryBack*float64(m.Memory)
}

func settleFor(back bool) time.Duration {
	if back {
		return roomSettle
	}
	return roomSlowly
}

func (x *Alerts) lowDisk(at time.Time, m *Machine) (opened, over *alert) {
	k := alertKey{AlertDisk, ""}
	if m.Disk <= 0 {
		return nil, nil
	}
	low, left := m.diskLow(), m.Disk-m.DiskUsed
	body := bytesText(left) + " of " + bytesText(m.Disk) + " left. When it is full, containers fail to write."
	a := x.open[k]
	if a == nil {
		since, ok := x.wrongFor(k, at, low, lowDiskAfter)
		if !ok {
			return nil, nil
		}
		a = &alert{key: k, tone: toneWarn, at: since, title: "Docker's disk is nearly full", body: body}
		a.step(since, "Less than "+bytesText(int64(lowDiskLeft*float64(m.Disk)))+" left")
		return x.begin(a), nil
	}
	if low {
		x.say(a, at, body)
	}
	if since, ok := a.wellFor(at, !low, settleFor(float64(left) >= diskBack*float64(m.Disk))); ok {
		return nil, x.end(a, since, bytesText(left)+" free again. Over", "Docker has disk space again")
	}
	return nil, nil
}

// ---- one container

// count takes a container's restarts by Docker. The user's own do not count:
// Docker begins at 0 again with them.
func (x *Alerts) count(at time.Time, c Container) *loop {
	l := x.loops[c.Name]
	if l == nil || l.id != c.ID || c.Restarts < l.restarts {
		was := l
		l = &loop{id: c.ID, restarts: c.Restarts, last: at}
		if was != nil {
			l.exit = was.exit
		}
		x.loops[c.Name] = l
		return l
	}
	for ; l.restarts < c.Restarts; l.restarts++ {
		l.times, l.last = append(l.times, at), at
		if len(l.times) > 100 {
			l.times = l.times[1:]
			l.restarts = c.Restarts - 1
		}
	}
	for len(l.times) > 0 && at.Sub(l.times[0]) > loopSpan {
		l.times = l.times[1:]
	}
	return l
}

func isUp(c Container) bool {
	return c.State == StateRunning || c.State == StateUnhealthy || c.State == StatePaused
}

func (x *Alerts) crashLoop(at time.Time, c Container) (opened, over *alert) {
	k := alertKey{AlertCrashLoop, c.Name}
	l := x.count(at, c)
	n := len(l.times)
	body := strconv.Itoa(n) + " restarts in 10 minutes" + exitText(l.exit) + "."
	a := x.open[k]
	if a == nil {
		if n <= loopMost || c.State == StateStopped {
			return nil, nil
		}
		a = &alert{key: k, tone: toneBad, at: l.times[0], title: c.Name + " keeps restarting", body: body}
		a.more.Exit = l.exit
		a.step(l.times[0], "It ends"+exitWith(l.exit)+", and Docker starts it again")
		a.step(at, "The "+ordinal(n)+" restart in 10 minutes")
		a.crashFacts(c, l.exit)
		return x.begin(a), nil
	}
	switch {
	case c.State == StateStopped:
		if since, ok := a.wellFor(at, true, goneSettle); ok {
			return nil, x.end(a, since, "It stopped, and Docker does not start it again. Over", c.Name+" is stopped")
		}
	case isUp(c) && at.Sub(l.last) >= loopQuiet:
		return nil, x.end(a, l.last, "It runs from here on without another restart. Over", c.Name+" runs again")
	default:
		a.clear = time.Time{}
		if n > loopMost {
			if l.exit != nil {
				a.more.Exit = l.exit
			}
			x.say(a, at, body)
		}
	}
	return nil, nil
}

func (x *Alerts) unhealthy(at time.Time, c Container) (opened, over *alert) {
	k := alertKey{AlertHealth, c.Name}
	wrong := c.State == StateUnhealthy
	a := x.open[k]
	if a == nil {
		if !wrong {
			return nil, nil
		}
		a = &alert{key: k, tone: toneWarn, at: at, title: c.Name + " fails its health check", body: "It runs, but Docker calls it unhealthy."}
		a.step(at, "Docker calls it unhealthy. The container itself still runs")
		return x.begin(a), nil
	}
	settle := healthSlowly
	switch {
	case c.State == StateStopped:
		settle = goneSettle
	case x.well[c.Name].After(a.began()):
		settle = healthSettle
	}
	since, ok := a.wellFor(at, !wrong && c.State != StateRestarting, settle)
	switch {
	case !ok:
		return nil, nil
	case c.State == StateStopped:
		return nil, x.end(a, since, "It was stopped. Over", c.Name+" is stopped")
	}
	return nil, x.end(a, since, "Its health check works again. Over", c.Name+" is healthy again")
}

func (x *Alerts) largeLog(at time.Time, c Container) (opened, over *alert) {
	if c.LogSize == 0 {
		return nil, nil // not read
	}
	k := alertKey{AlertLogs, c.Name}
	body := "It takes " + bytesText(c.LogSize) + ", and has no size limit."
	if c.LogCap > 0 {
		body = "It takes " + bytesText(c.LogSize) + ". Docker keeps it under " + bytesText(c.LogCap) + "."
	}
	a := x.open[k]
	switch {
	case a == nil && c.LogSize > logLarge:
		a = &alert{key: k, tone: toneWarn, at: at, title: "The log of " + c.Name + " is large", body: body}
		a.step(at, "The log is over 1 GB")
		return x.begin(a), nil
	case a == nil:
	case c.LogSize < logSmall:
		return nil, x.end(a, at, "It takes "+bytesText(c.LogSize)+" now. Over", "The log of "+c.Name+" is small again")
	default:
		x.say(a, at, body)
	}
	return nil, nil
}

func (x *Alerts) isBusy(at time.Time, since time.Duration, c Container, m *Machine) (opened, over *alert) {
	k := alertKey{AlertBusy, c.Name}
	a := x.open[k]
	var cpu, memory float64
	cores := c.CPULimit
	if cores == 0 && m != nil {
		cores = float64(m.CPUs)
	}
	if u := c.Usage; u != nil {
		if cores > 0 {
			cpu = u.CPU / 100 / cores
		}
		if c.MemLimit > 0 {
			memory = float64(u.Memory) / float64(c.MemLimit)
		}
		if was, ok := x.busy[c.Name]; ok {
			cpu = was + (cpu-was)*min(1, float64(since)/float64(busySmooth))
		}
		x.busy[c.Name] = cpu
	} else if isUp(c) {
		return nil, nil // not measured
	}
	body := func(ofCPU bool) string {
		switch {
		case !ofCPU:
			return fmt.Sprintf("It uses %.0f%% of its memory limit of %s.", 100*memory, bytesText(c.MemLimit))
		case c.CPULimit > 0:
			return fmt.Sprintf("It uses %.0f%% of its CPU limit of %s.", 100*cpu, coresText(c.CPULimit))
		}
		return fmt.Sprintf("It uses %.0f%% of all %s. It has no limit.", 100*cpu, coresText(cores))
	}
	if a == nil {
		since, ok := x.wrongFor(k, at, cpu > busyShare || memory > busyShare, busyAfter)
		if !ok {
			return nil, nil
		}
		ofCPU := cpu > busyShare
		a = &alert{key: k, tone: toneWarn, at: since, title: c.Name + " is busy for long", body: body(ofCPU)}
		a.more.CPU, a.more.Limit = ofCPU, c.MemLimit
		if ofCPU {
			a.more.Limit = int64(100 * cores) // percent of one core, as it is measured
		}
		a.step(since, "It uses more than 80% of its "+map[bool]string{true: "CPU", false: "memory"}[ofCPU])
		return x.begin(a), nil
	}
	now := memory
	if a.more.CPU {
		now = cpu
	}
	if now > calmShare {
		x.say(a, at, body(a.more.CPU))
	}
	if since, ok := a.wellFor(at, now < calmShare, calmSettle); ok {
		if !isUp(c) {
			return nil, x.end(a, since, "It was stopped. Over", c.Name+" is stopped")
		}
		return nil, x.end(a, since, "It uses less than 70% again. Over", c.Name+" is no longer busy")
	}
	return nil, nil
}

// ---- telling

// tell sends what is to be told and nothing holds back, and the good news.
func (x *Alerts) tell(ctx context.Context, at time.Time) {
	x.mu.Lock()
	quiet := x.settings.Quiet.at(at)
	type post struct {
		e   notify.Event
		a   *alert // nil for good news
		was bool   // told before
	}
	var posts []post
	here := make(map[string]Container, len(x.snap.Containers))
	for _, c := range x.snap.Containers {
		here[c.Name] = c
	}
	list := slices.SortedFunc(maps.Values(x.open), func(a, b *alert) int { return cmp.Compare(a.id, b.id) })
	for _, a := range list {
		if a.back {
			a.back = false
			e := a.event(notify.DockerAlert, a.title)
			e.Quiet = true
			posts = append(posts, post{e: e})
		}
		if !a.until.IsZero() && !at.Before(a.until) {
			a.until = time.Time{}
			x.keep(a)
		}
		c := here[a.key.object]
		stays := x.stays(a, c, at)
		never := func() {
			if a.pending {
				a.pending = false
				x.keep(a)
			}
		}
		switch {
		case !a.pending && !stays:
			continue
		case !x.settings.Kinds[a.key.kind] || x.Notify == nil:
			never()
			continue
		case c.Temporary:
			never() // a test may well do that; it is in the list
			continue
		case x.spokenFor(a, c, at) || x.waits(a, at):
			continue
		case a.past(c):
			never()
			continue
		case a.key.object != "" && c.ID == "":
			continue // not seen yet, or gone already: then nobody needs to know
		case !a.until.IsZero(), x.muted[a.key], quiet && !(a.urgent && x.settings.Quiet.Urgent), a.key.kind != AlertConnection && x.health != Healthy:
			continue
		}
		text := "ferrybox sends this alert"
		if stays {
			text = "It is back, and has not gone away. ferrybox sends this alert again"
		} else if a.told {
			text = "It goes on, and is no longer snoozed. ferrybox sends this alert again"
		}
		posts = append(posts, post{a.event(notify.DockerAlert, a.title), a, a.told})
		a.pending, a.told, a.more.Back, a.more.Held = false, true, false, ""
		a.step(at, text)
		x.keep(a)
	}
	for _, g := range x.good {
		e := g.a.event(notify.DockerRecovered, g.title)
		e.Severity = notify.Success
		e.Body = "It lasted " + longText(g.a.ended.Sub(g.a.began())) + "." + g.a.hits()
		if g.a.more.Back {
			e.Body, e.Quiet = strings.TrimSpace(g.a.often()), true
		}
		e.NoAlert = quiet || x.muted[g.a.key] || at.Before(g.a.until) || !x.settings.Kinds[g.a.key.kind]
		posts = append(posts, post{e: e})
	}
	x.good = nil
	x.mu.Unlock()
	if x.Notify == nil {
		return
	}
	for _, p := range posts {
		err := x.Notify.Post(ctx, p.e)
		if err == nil || ctx.Err() != nil {
			continue
		}
		x.log.Warn("docker alerts: nobody was told", "err", err)
		if p.a != nil {
			x.mu.Lock()
			p.a.pending, p.a.told = true, p.was // with the next round
			p.a.more.Steps = slices.DeleteFunc(p.a.more.Steps, func(s AlertStep) bool { return s.At.Equal(at) && strings.HasSuffix(s.Text, "sends this alert") })
			x.keep(p.a)
			x.mu.Unlock()
		}
	}
}

func (a *alert) event(kind notify.Kind, title string) notify.Event {
	e := notify.Event{Kind: kind, Severity: notify.Warning, Title: title, Body: a.text(), Link: alertLink(a.id), Key: "docker-alert:" + strconv.FormatInt(a.id, 10)}
	if a.tone == toneBad {
		e.Severity = notify.Error
	}
	return e
}

func alertLink(id int64) string { return "/docker/alerts/" + strconv.FormatInt(id, 10) }

// at says whether t is in the quiet hours.
func (q *QuietHours) at(t time.Time) bool {
	if q == nil || !q.On {
		return false
	}
	from, ok1 := clockMinutes(q.From)
	to, ok2 := clockMinutes(q.To)
	if !ok1 || !ok2 {
		return false
	}
	t = t.Local()
	now := t.Hour()*60 + t.Minute()
	if from < to {
		return now >= from && now < to
	}
	return now >= from || now < to // over midnight
}

func clockMinutes(s string) (int, bool) {
	t, err := time.Parse("15:04", s)
	return t.Hour()*60 + t.Minute(), err == nil && len(s) == 5
}
