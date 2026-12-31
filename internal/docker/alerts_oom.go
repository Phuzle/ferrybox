package docker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Who was ended for memory. Docker says that it happened, not always, and
// never why; the kernel's log does. It is read only after a container ended
// that way, never to look whether one did.

const (
	// oomGather is for the kernel to end what else it ends.
	oomGather = 3 * time.Second
	// oomReadEvery is the least time between two readings of its log.
	oomReadEvery = 30 * time.Second
	oomReadLimit = 20 * time.Second
	// oomWindow is how much before the first one seen the others can be.
	oomWindow = 2 * time.Minute
	// oomPossibly is how soon after it an end may have to do with it.
	oomPossibly = time.Minute
	// askedWindow is how long after someone asked a container to stop its
	// end is no surprise.
	askedWindow = longestGrace + askFor
	// oomDrift is how far the kernel's clock may be off.
	oomDrift = 5 * time.Minute
	mostKeep = 200
)

// oomWatch is what Docker's events told.
type oomWatch struct {
	asked map[string]time.Time // by ID: when someone asked it to stop
	// deaths are the last ends that nobody asked for.
	deaths   []death
	suspects []death
	before   []Container // as they were before the first suspect
	readAt   time.Time
	// seen is the kernel's time of the last thing that was read.
	seen float64
	// drift is how far the kernel's clock is off, once Docker's word showed it.
	drift time.Duration
}

type death struct {
	at       time.Time
	id, name string
	exit     int
	oom      bool // Docker said that it was for memory
}

func newOOMWatch() oomWatch { return oomWatch{asked: map[string]time.Time{}} }

// event takes one of Docker's events. read: the kernel's log is to be read.
func (x *Alerts) event(e Event) (read bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.quiet(e.At) {
		return false
	}
	if e.Past {
		if list := x.past[e.ID]; len(list) < mostKeep && len(x.past) < mostKeep {
			x.past[e.ID] = append(list, e.At)
		}
		return false
	}
	o := &x.oom
	switch e.Action {
	case "health_status: healthy":
		x.well[e.Name] = e.At
	case "kill":
		if len(o.asked) > mostKeep {
			for id, at := range o.asked {
				if e.At.Sub(at) > askedWindow {
					delete(o.asked, id)
				}
			}
		}
		o.asked[e.ID] = e.At
	case "oom":
		return x.suspect(death{at: e.At, id: e.ID, name: e.Name, oom: true})
	case "die":
		at, asked := o.asked[e.ID]
		asked = asked && e.At.Sub(at) < askedWindow
		delete(o.asked, e.ID)
		if e.Exit == nil {
			return false
		}
		l := x.loops[e.Name]
		if l == nil && !x.lastLive.IsZero() && x.away.IsZero() {
			l = &loop{id: e.ID, last: e.At} // new since the last round
			x.loops[e.Name] = l
		}
		if l != nil {
			l.exit = e.Exit
		}
		if asked || *e.Exit == 0 {
			return false
		}
		d := death{at: e.At, id: e.ID, name: e.Name, exit: *e.Exit}
		o.deaths = append(o.deaths, d)
		if len(o.deaths) > mostKeep {
			o.deaths = slices.Clone(o.deaths[1:])
		}
		if d.exit == 137 {
			return x.suspect(d)
		}
		if a := x.open[alertKey{AlertOOM, ""}]; a != nil && a.possibly(d) {
			x.keep(a)
		}
	}
	return false
}

func (x *Alerts) suspect(d death) bool {
	low := x.snap.Status.Machine.memoryLow()
	if a := x.open[alertKey{AlertOOM, d.name}]; a != nil && a.more.Kernel == kernelRead && !low {
		// It hits the same limit again. How is known already.
		if d.at.Sub(a.more.Last) > oomGather {
			a.step(d.at, "It hits its limit again")
			x.again(a, d.at)
			a.recount()
			x.keep(a)
		}
		return false
	}
	o := &x.oom
	if len(o.suspects) == 0 {
		o.before = x.snap.Containers
	}
	if len(o.suspects) < mostKeep {
		o.suspects = append(o.suspects, d)
	}
	return true
}

// kernelWait is how long to wait before the kernel's log is read.
func (x *Alerts) kernelWait(now time.Time) time.Duration {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.Engine.server != nil {
		return oomGather // nothing is read
	}
	return max(oomGather, oomReadEvery-now.Sub(x.oom.readAt))
}

// kernel reads the kernel's log once for the suspects, and tells what it was.
func (x *Alerts) kernel(ctx context.Context, now time.Time) {
	x.mu.Lock()
	o := &x.oom
	suspects := o.suspects
	o.suspects, o.readAt = nil, now
	x.mu.Unlock()
	if len(suspects) == 0 {
		return
	}
	x.Engine.mu.Lock()
	p := x.Engine.place
	x.Engine.mu.Unlock()
	var text string
	err := errNoLoad // a server's is not read
	if x.Engine.server == nil {
		rctx, cancel := context.WithTimeout(ctx, oomReadLimit)
		text, err = x.Engine.sys.kernelLog(rctx, p)
		cancel()
	}
	if ctx.Err() != nil {
		return
	}
	var kills []kill
	uptime := 0.0
	if err == nil {
		uptime, kills = parseKills(text)
		if uptime == 0 {
			err = errors.New("it is not as expected")
		}
	}
	if err != nil && x.Engine.server == nil {
		x.log.Info("docker alerts: the kernel's log cannot be read", "err", err)
	}
	x.mu.Lock()
	if err == nil {
		if uptime < o.seen {
			o.seen, o.drift = 0, 0 // the machine started again
		}
		kills, o.drift = datedKills(kills, uptime, o.drift, suspects, now)
	}
	opened := x.ended(suspects, kills, err == nil)
	x.mu.Unlock()
	for _, a := range opened {
		x.look(ctx, a, now)
	}
	x.tell(ctx, now)
}

// ended makes alerts of what the kernel ended. The caller holds x.mu.
func (x *Alerts) ended(suspects []death, kills []kill, read bool) (opened []*alert) {
	o := &x.oom
	names := map[string]string{}
	limits := map[string]int64{}
	for _, list := range [][]Container{o.before, x.snap.Containers} {
		for _, c := range list {
			names[c.ID], limits[c.ID] = c.Name, c.MemLimit
		}
	}
	for _, d := range slices.Concat(o.deaths, suspects) {
		names[d.id] = d.name
	}
	open := func(a *alert) *alert {
		if was := x.open[a.key]; was != nil {
			was.clear = time.Time{}
			return was
		}
		a = x.begin(a)
		opened = append(opened, a)
		return a
	}
	byKernel := map[string]bool{}
	var all []kill // for the whole machine
	own := map[string][]kill{}
	var order []string
	last := o.seen
	for _, k := range kills {
		byKernel[k.container] = true
		if k.ts <= o.seen {
			continue
		}
		last = max(last, k.ts)
		if !k.own || k.container == "" {
			all = append(all, k)
			continue
		}
		if own[k.container] == nil {
			order = append(order, k.container)
		}
		own[k.container] = append(own[k.container], k)
	}
	o.seen = last

	put := func(a *alert, kills []kill) {
		a.more.Kernel = kernelRead
		for _, k := range kills {
			if slices.ContainsFunc(a.more.Killed, func(o AlertKilled) bool { return o.PID == k.pid && o.Process == k.process }) || len(a.more.Killed) >= mostKeep {
				continue
			}
			name := ""
			if k.container != "" {
				name = cmp.Or(names[k.container], k.container[:12])
				if !k.own {
					x.hit(name)
				}
			}
			a.more.Killed = append(a.more.Killed, AlertKilled{At: k.at, Process: k.process, PID: k.pid, Container: name, Memory: k.memory})
			if k.at.After(a.more.Last) {
				a.more.Last = k.at
			}
		}
	}
	if len(all) > 0 {
		first := all[0].at
		a := &alert{key: alertKey{AlertOOM, ""}, tone: toneBad, urgent: true, at: first, title: "Docker ran out of memory", body: "The kernel ended something to free memory."}
		if m := x.snap.Status.Machine; m != nil {
			a.more.Limit = m.Memory
		}
		a = open(a)
		put(a, all)
		what := fmt.Sprintf("%d processes", len(all))
		if len(all) == 1 {
			what = all[0].process
		}
		text := "No memory left. The kernel ends " + what
		if d := all[len(all)-1].at.Sub(first); d >= time.Second {
			text += " in " + longText(d)
		}
		a.step(first, text)
		if n := len(a.more.Killed); n == 1 {
			a.body = "The kernel ended " + a.more.Killed[0].Process + in(a.more.Killed[0].Container) + " to free memory."
		} else {
			a.body = fmt.Sprintf("The kernel ended %d processes%s to free memory.", n, a.killedIn())
		}
		for _, d := range o.deaths {
			if !byKernel[d.id] {
				a.possibly(d)
			}
		}
		x.keep(a)
	}
	for _, id := range order {
		list := own[id]
		name, limit := cmp.Or(names[id], id[:12]), limits[id]
		its := "its limit"
		body := "Docker as a whole had memory left."
		if limit > 0 {
			its += " of " + bytesText(limit)
			body = "Its own limit of " + bytesText(limit) + ". " + body
		}
		a := &alert{key: alertKey{AlertOOM, name}, tone: toneWarn, at: list[0].at, title: name + " hit its memory limit", body: body}
		a.more.Kernel, a.more.Limit, a.more.Said, a.more.Times = kernelRead, limit, body, 1
		if was := open(a); was != a {
			a = was
			x.again(a, list[len(list)-1].at)
			a.recount()
		}
		put(a, list)
		a.step(list[0].at, "It reaches "+its+". The kernel ends "+list[0].process)
		if limit > 0 {
			a.fact("Limit", bytesText(limit))
		}
		x.keep(a)
	}
	// What the kernel's log does not have.
	for _, d := range suspects {
		if byKernel[d.id] || read && !d.oom {
			continue // it was for another reason, or possibly for this one
		}
		if a := x.open[alertKey{AlertOOM, d.name}]; a != nil {
			if d.at.Sub(a.more.Last) <= oomGather {
				continue // Docker tells of one end twice: oom, then die
			}
			x.again(a, d.at)
			if d.oom {
				a.step(d.at, "It is ended for memory again")
				a.outOfMemory(machineLow(x.snap))
			}
			a.recount()
			x.keep(a)
			continue
		}
		a := &alert{key: alertKey{AlertOOM, d.name}, tone: toneWarn, at: d.at}
		a.more.Kernel, a.more.Last, a.more.Limit = kernelUnread, d.at, limits[d.id]
		switch {
		case d.oom:
			a.more.Times = 1
			a.outOfMemory(machineLow(x.snap))
			a.step(d.at, "Docker says that something in it was ended for memory")
		case machineLow(x.snap):
			a.title = d.name + " was killed"
			a.body = "Nobody asked for it, and memory was low. That is possibly the reason."
			a.more.Said = a.body
			a.more.Steps = append(a.more.Steps, AlertStep{At: d.at, Text: "It ends with exit code 137: it was killed"}, AlertStep{At: d.at, Text: "Memory was low, so that is possibly why", Guess: true})
		default:
			continue
		}
		if was := open(a); was != a {
			x.again(was, d.at)
			was.recount()
			x.keep(was)
		}
	}
	return opened
}

// again counts one more end for memory.
func (a *alert) again(at time.Time) {
	a.more.Times = max(1, a.more.Times) + 1
	a.more.Last, a.clear = at.UTC(), time.Time{}
}

// recount writes the body again with how often it happened.
func (a *alert) recount() {
	if a.more.Said != "" {
		a.body = a.more.Said + a.often()
	}
}

// often says how often it happened and when, if there is something to say.
func (a *alert) often() string {
	last := clockText(a.more.Last)
	switch {
	case a.more.Times > 1:
		return fmt.Sprintf(" It happened %d times since %s, last at %s.", a.more.Times, clockText(a.at), last)
	case !a.more.Seen.IsZero():
		return " It happened at " + last + "."
	}
	return ""
}

// clockText is a time by this computer's clock, with the day if it is another.
func clockText(t time.Time) string {
	if t = t.Local(); time.Since(t) > 12*time.Hour {
		return t.Format("15:04 on January 2")
	}
	return t.Format("15:04")
}

// outOfMemory says what Docker's word means when the kernel's own is not
// known. low: all of Docker had little memory left.
func (a *alert) outOfMemory(low bool) {
	name := a.key.object
	a.title = name + " ran out of memory"
	if a.more.Limit == 0 {
		a.body = "Docker says so. Whether it was its own limit or all of Docker's memory is not known."
	} else {
		a.body = "Its limit is " + bytesText(a.more.Limit) + "."
		a.fact("Limit", bytesText(a.more.Limit))
		switch {
		case low:
			a.body += " Docker as a whole had little memory left, too."
		case a.more.Seen.IsZero():
			a.title = name + " hit its memory limit"
			a.body += " Docker as a whole had memory left."
		default:
			a.title = name + " hit its memory limit"
		}
	}
	a.more.Said = a.body
	a.recount()
}

// pastOOM opens an alert for a container that ended for memory while ferrybox
// did not run or was not connected, as far as Docker can still tell. What was
// before ferrybox first saw this computer's Docker is no news. Of a server
// that was just added, the last day is told.
func (x *Alerts) pastOOM(at time.Time, c Container) *alert {
	times := x.past[c.ID]
	delete(x.past, c.ID)
	if !x.known[c.ID] && c.OOMKilled {
		times = append(times, c.Since)
	}
	if len(x.known) > 5000 {
		clear(x.known) // what was told is known from the database
	}
	x.known[c.ID] = true
	k := alertKey{AlertOOM, c.Name}
	if len(times) == 0 || x.open[k] != nil || slices.ContainsFunc(x.oom.suspects, func(d death) bool { return d.id == c.ID }) {
		return nil
	}
	after := at.Add(-pastFor)
	if x.seen.After(after) {
		after = x.seen
	}
	if last := x.lastOOM(c.Name).Add(oomGather); last.After(after) {
		after = last // that was told
	}
	slices.SortFunc(times, time.Time.Compare)
	var new []time.Time
	for _, t := range times {
		if t.After(after) && !t.After(x.live) && (len(new) == 0 || t.Sub(new[len(new)-1]) > oomGather) {
			new = append(new, t.UTC())
		}
	}
	if len(new) == 0 {
		return nil
	}
	a := &alert{key: k, tone: toneWarn, at: new[0]}
	a.more.Kernel, a.more.Limit, a.more.Times, a.more.Seen, a.more.Last = kernelUnread, c.MemLimit, len(new), at, new[len(new)-1]
	a.outOfMemory(false)
	for i, t := range new {
		if i < 3 || i >= len(new)-3 {
			a.step(t, "Docker says that something in it was ended for memory")
		}
	}
	if c.Restarts > 0 {
		a.fact("Restarts", strconv.Itoa(c.Restarts)+" since it was made, by Docker")
	}
	if isUp(c) {
		a.step(c.Since, "It runs again")
	}
	a.step(at, "ferrybox hears of it: it was not connected then")
	b := x.begin(a)
	if b != a {
		b.more.Times, b.more.Last = max(1, b.more.Times)+len(new), a.more.Last
		b.outOfMemory(false)
		x.keep(b)
	}
	return b
}

func machineLow(s Snapshot) bool { return s.Status.Machine.memoryLow() }

func in(container string) string {
	if container == "" {
		return ""
	}
	return " in " + container
}

// possibly notes an end that came just after, without proof.
func (a *alert) possibly(d death) bool {
	after := d.at.Sub(a.more.Last)
	if after < 0 || after > oomPossibly || len(a.more.Possibly) >= mostKeep ||
		slices.ContainsFunc(a.more.Possibly, func(p AlertPossibly) bool { return p.Container == d.name }) {
		return false
	}
	a.more.Possibly = append(a.more.Possibly, AlertPossibly{Container: d.name, At: d.at.UTC(), Seconds: int(after.Seconds()), Exit: d.exit})
	a.more.Steps = append(a.more.Steps, AlertStep{At: d.at.UTC(), Text: d.name + " ends with exit code " + strconv.Itoa(d.exit) + ", possibly because of this", Guess: true})
	return true
}

func (x *Alerts) oomOver(at time.Time, m *Machine) *alert {
	a := x.open[alertKey{AlertOOM, ""}]
	if a == nil {
		return nil
	}
	since, ok := a.wellFor(at, !m.memoryLow() && at.Sub(a.more.Last) > oomGather, settleFor(m.memoryIsBack()))
	if !ok {
		return nil
	}
	return x.end(a, since, bytesText(m.Memory-m.MemoryUsed)+" free again. Over", "Docker has memory again")
}

func (x *Alerts) oomContainerOver(at time.Time, c Container) *alert {
	a := x.open[alertKey{AlertOOM, c.Name}]
	if a == nil {
		return nil
	}
	a.clear = time.Time{} // it is there
	quiet := at.Sub(a.more.Last)
	if !a.more.Seen.IsZero() {
		quiet = min(quiet, at.Sub(a.more.Seen)) // time to read it
	}
	switch {
	case isUp(c) && quiet >= oomQuiet:
		when := a.more.Last
		if c.Since.After(when) {
			when = c.Since
		}
		return x.end(a, when, "It runs normally from here on. Over", c.Name+" runs normally again")
	case c.State == StateStopped && quiet >= oomStale:
		return x.end(a, at, "It was not started again for a day. Over", c.Name+" is still stopped")
	}
	return nil
}

// ---- the kernel's log

// kill is a process that the kernel ended for memory.
type kill struct {
	ts        float64 // the kernel's clock, in seconds
	at        time.Time
	process   string
	pid       int
	container string // its ID; "" for one in none
	// own: its container's limit was full, not the machine.
	own    bool
	memory int64
}

const killLines = "oom-kill:|Killed process"

// kernelLog is how long the machine runs, and the lines of its kernel's log
// about memory. In Colima's machine its user may read it as root. Elsewhere it
// is read as this user, if the system lets everyone.
func (s *system) kernelLog(ctx context.Context, p place) (string, error) {
	if p.lima != "" {
		out, err := s.inside(ctx, p, "log=$(sudo -n dmesg) || exit 3; cat /proc/uptime; printf '%s\\n' \"$log\" | grep -E '"+killLines+"' | tail -n 200")
		return string(out), err
	}
	uptime, err := os.ReadFile(filepath.Join(s.proc, "uptime"))
	if err != nil {
		return "", errNoLoad // the kernel here is not the one that Docker uses
	}
	out, err := s.run(ctx, "dmesg")
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(string(uptime)) + "\n"
	for line := range strings.Lines(string(out)) {
		if strings.Contains(line, "oom-kill:") || strings.Contains(line, "Killed process") {
			text += line
		}
	}
	return text, nil
}

var (
	uptimeRE = regexp.MustCompile(`^(\d+\.\d+)(?: \d+\.\d+)?\s*$`)
	kernelRE = regexp.MustCompile(`^(?:<\d+>)?\[\s*(\d+\.\d+)\]\s*(.*?)\s*$`)
	// oom-kill:constraint=CONSTRAINT_MEMCG,nodemask=(null),cpuset=…,mems_allowed=0,oom_memcg=…,task_memcg=…,task=vector,pid=9921,uid=0
	oomKillRE = regexp.MustCompile(`oom-kill:constraint=(\w+),.*?(?:oom_memcg=([^,]*),)?task_memcg=([^,]*),task=(.*),pid=(\d+),uid=\d+`)
	killedRE  = regexp.MustCompile(`((?:Memory cgroup o|O)ut of memory)[^:]*: Killed process (\d+) \((.*)\) total-vm:\d+kB, anon-rss:(\d+)kB, file-rss:(\d+)kB(?:, shmem-rss:(\d+)kB)?`)
	// /docker/<id> with cgroupfs, …/docker-<id>.scope with systemd.
	cgroupRE = regexp.MustCompile(`docker[-/]([0-9a-f]{64})`)
)

// parseKills reads what kernelLog gives. Each kill has two lines: which limit
// was full and whose process it is, then what it used.
func parseKills(text string) (uptime float64, kills []kill) {
	type reason struct {
		own       bool
		container string
		pid       int
		ts        float64
	}
	var why reason
	for line := range strings.Lines(text) {
		if m := uptimeRE.FindStringSubmatch(line); m != nil {
			uptime, _ = strconv.ParseFloat(m[1], 64)
			continue
		}
		m := kernelRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		ts, _ := strconv.ParseFloat(m[1], 64)
		if r := oomKillRE.FindStringSubmatch(m[2]); r != nil {
			why = reason{own: r[1] == "CONSTRAINT_MEMCG", ts: ts}
			why.pid, _ = strconv.Atoi(r[5])
			for _, group := range []string{r[2], r[3]} { // whose limit, then whose process
				if id := cgroupRE.FindStringSubmatch(group); id != nil {
					why.container = id[1]
					break
				}
			}
			continue
		}
		r := killedRE.FindStringSubmatch(m[2])
		if r == nil {
			continue
		}
		k := kill{ts: ts, own: r[1] != "Out of memory", process: cut(cleanText(r[3]), 40)}
		k.pid, _ = strconv.Atoi(r[2])
		for _, n := range r[4:7] {
			k.memory += kilobytes(n)
		}
		if k.pid == why.pid || ts-why.ts < 1 && k.own == why.own {
			k.container = why.container
		}
		kills = append(kills, k)
	}
	return uptime, kills
}

// datedKills gives the kills around the suspects their time. The kernel counts
// from its start, and its clock can be off by a while in a machine that slept;
// Docker told when one of them happened, so the others are measured from that.
// It also gives how far the clock is off, for the next time.
func datedKills(kills []kill, uptime float64, drift time.Duration, suspects []death, now time.Time) ([]kill, time.Duration) {
	seconds := func(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }
	start := now.Add(-seconds(uptime))
	zero := start.Add(drift) // when the kernel's clock was 0
	guess := zero
	best := time.Duration(math.MaxInt64)
	first := now
	for _, d := range suspects {
		if d.at.Before(first) {
			first = d.at
		}
		for _, k := range slices.Backward(kills) {
			if k.container != d.id {
				continue
			}
			z := d.at.Add(-seconds(k.ts))
			off := z.Sub(guess).Abs()
			// Without Docker's word an old one is only the last of its container.
			if off < best && (d.oom || off <= oomDrift) {
				best, zero = off, z
			}
			break
		}
	}
	var out []kill
	for _, k := range kills {
		k.at = zero.Add(seconds(k.ts)).UTC()
		if k.at.After(first.Add(-oomWindow)) && k.at.Before(now.Add(oomWindow)) {
			out = append(out, k)
		}
	}
	slices.SortStableFunc(out, func(a, b kill) int { return cmp.Compare(a.ts, b.ts) })
	return out, zero.Sub(start)
}
