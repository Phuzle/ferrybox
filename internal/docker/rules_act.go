package docker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/notify"
)

// job is what one rule does now, in a goroutine of its own.
type job struct {
	*Rules
	r *rule
	// set is what the rule was told when it began.
	set RuleSettings
	ctx context.Context // ends when the rule is turned off, changed or deleted
}

// begin has a rule do something. Call it with mu held.
func (x *Rules) begin(r *rule, do func(job)) {
	leave, err := x.Control.turns.join("a rule is stopping, starting or limiting containers")
	if err != nil {
		return // the next round begins it
	}
	ctx, stop := context.WithCancel(x.ctx)
	r.stop = stop
	j := job{Rules: x, r: r, set: r.set, ctx: ctx}
	x.wg.Go(func() {
		defer func() {
			stop()
			x.mu.Lock()
			r.stop = nil
			x.mu.Unlock()
			leave()
		}()
		do(j)
	})
}

// skip is why a rule left a container alone.
type skip string

func (s skip) Error() string { return string(s) }

const (
	skipGone      skip = "it is gone"
	skipChanged   skip = "it was started or stopped by someone else meanwhile"
	skipNew       skip = "it was made anew meanwhile"
	skipProtected skip = "it is protected now"
	skipOff       skip = "the rule was turned off or changed meanwhile"
	skipAway      skip = "Docker does not answer"
)

// read is a container as it is now. Every action begins with it.
func (c *Control) read(ctx context.Context, name string) (*ctlBox, error) {
	cl, err := c.client()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, askFor)
	defer cancel()
	return c.find(ctx, cl, name)
}

// fresh reads the container name before something is done to it, and says when
// that must not be. id is the container that the rule means.
func (j job) fresh(name, id string) (*ctlBox, error) {
	if j.ctx.Err() != nil {
		return nil, skipOff
	}
	b, err := j.Control.read(j.ctx, name)
	switch {
	case err != nil:
		return nil, j.reason(err)
	case b.ID != id:
		return nil, skipNew
	}
	return b, nil
}

// reason makes a skip of an error after which nothing can be said against the
// container or the rule.
func (j job) reason(err error) error {
	var s skip
	if errors.As(err, &s) {
		return s
	}
	switch e := j.Control.explain(err); e.Code {
	case "not_found":
		return skipGone
	case "unavailable", "timeout":
		return skipAway
	case "stopping":
		return skipOff
	default:
		return e
	}
}

// running is fresh for a container that should still be in the same run.
func (j job) running(c *Container) (*ctlBox, error) {
	if j.set.stops(j.r.kind) && j.Engine.protected(c.Name) {
		return nil, skipProtected
	}
	b, err := j.fresh(c.Name, c.ID)
	if err != nil {
		return nil, err
	}
	if s := b.state(); s != StateRunning && s != StateUnhealthy || !dockerTime(b.State.StartedAt).Equal(c.Since) {
		return nil, skipChanged
	}
	return b, nil
}

// touched notes that the rule did something to the container, or tried.
func (j job) touched(name string) {
	k, at := actedKey{j.r.id, name}, j.now()
	j.mu.Lock()
	j.acted[k] = at
	j.mu.Unlock()
	j.write(j.r, "its pause", func() error { return j.db.acted(k, at) })
}

// act does v to b. It answers "gone" as done: it was made to go when it stops.
func (j job) act(b *ctlBox, v ctlVerb) (Acted, error) {
	a, err := j.Control.act(j.ctx, b.ID, v, j.by())
	var no *ctlError
	if errors.As(err, &no) && no.Code == "gone" {
		return Acted{Name: b.name(), State: StateStopped}, nil
	}
	if err != nil {
		return a, j.reason(err)
	}
	return a, nil
}

// by is who does it, for the timeline.
func (j job) by() string { return `by the rule "` + j.set.text(j.r.kind) + `"` }

// outcome gathers how it went with several containers.
type outcome struct {
	mu      sync.Mutex
	done    []string
	skipped map[skip][]string
	failed  []string // "web: the reason"
}

func (o *outcome) add(name string, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	var s skip
	switch {
	case err == nil:
		o.done = append(o.done, name)
	case errors.As(err, &s):
		if o.skipped == nil {
			o.skipped = map[skip][]string{}
		}
		o.skipped[s] = append(o.skipped[s], name)
	default:
		o.failed = append(o.failed, name+": "+err.Error())
	}
}

// waves puts what a container needs before it: a wave can go once the one
// before it is done. Those that need each other in a circle go last, together.
func waves(list []Container) [][]Container {
	var out [][]Container
	for left := list; len(left) > 0; {
		here := map[string]bool{}
		for _, c := range left {
			here[c.Name] = true
		}
		var ready, rest []Container
		for _, c := range left {
			if slices.ContainsFunc(c.DependsOn, func(d string) bool { return d != c.Name && here[d] }) {
				rest = append(rest, c)
			} else {
				ready = append(ready, c)
			}
		}
		if len(ready) == 0 {
			return append(out, left)
		}
		out, left = append(out, ready), rest
	}
	return out
}

// inOrder does do to each of list, a few at a time: what others need first, or
// with backwards last.
func (j job) inOrder(list []Container, backwards bool, do func(*Container) error) *outcome {
	o := &outcome{}
	order := waves(list)
	if backwards {
		slices.Reverse(order)
	}
	for _, wave := range order {
		each(len(wave), func(i int) { o.add(wave[i].Name, do(&wave[i])) })
	}
	slices.Sort(o.done)
	slices.Sort(o.failed)
	return o
}

// report writes an outcome to the rule's log, and tells the user. verb is
// "Stopped", bad "Could not stop", and tail is what follows the names.
func (j job) report(o *outcome, verb, bad, tail string, quiet bool) {
	text := ""
	if len(o.done) > 0 {
		text = j.note(j.r, ruleDid, "%s %s%s", verb, namesText(o.done), tail)
		j.tell(j.r, notify.Info, text, "The rule: "+j.set.text(j.r.kind), j.linkOf(o.done), quiet)
	}
	for _, s := range []skip{skipProtected, skipChanged, skipNew, skipGone, skipAway, skipOff} {
		if s == skipOff && j.Rules.ctx.Err() != nil {
			continue // it is ferrybox that stops
		}
		if names := o.skipped[s]; len(names) > 0 {
			slices.Sort(names)
			why := string(s)
			if len(names) > 1 {
				why = strings.Replace(strings.Replace(why, "it is ", "they are ", 1), "it was ", "they were ", 1)
			}
			j.note(j.r, ruleSkipped, "Left %s alone: %s", namesText(names), why)
		}
	}
	for _, f := range o.failed {
		text := j.note(j.r, ruleFailed, "%s %s", bad, f)
		j.tell(j.r, notify.Error, text, "The rule: "+j.set.text(j.r.kind), "", false)
	}
}

// linkOf is the container's page for one, else the rule's.
func (j job) linkOf(names []string) string {
	if len(names) == 1 {
		return containerLink(names[0])
	}
	return ""
}

// full is what a threshold rule does to the containers that use too much.
func (j job) full(due []Container, why map[string]string) {
	for i := range due {
		c := &due[i]
		if j.set.Do == doTell {
			if j.ctx.Err() != nil {
				return
			}
			j.touched(c.Name)
			text := j.note(j.r, ruleDid, "Told you: %s used %s", c.Name, why[c.Name])
			j.tell(j.r, notify.Warning, strings.TrimPrefix(text, "Told you: "), "The rule: "+j.set.text(j.r.kind), containerLink(c.Name), false)
			continue
		}
		o := &outcome{}
		b, err := j.running(c)
		verb, bad := "", ""
		switch j.set.Do {
		case doRestart:
			verb, bad = "Restarted", "Could not restart"
			if err == nil {
				j.touched(c.Name)
				_, err = j.act(b, verbRestart)
			}
		case doStop:
			verb, bad = "Stopped", "Could not stop"
			if err == nil {
				j.touched(c.Name)
				_, err = j.act(b, verbStop)
			}
		case doLimit:
			verb, bad = "Limited", "Could not limit"
			if err == nil && b.cpus() > 0 && b.cpus() <= j.set.Cores {
				err = skipChanged // somebody was faster: never give it more
			}
			if err == nil {
				j.touched(c.Name)
				if _, err = j.Control.setLimits(j.ctx, b.ID, LimitsRequest{CPUs: &j.set.Cores}, j.by()); err != nil {
					err = j.reason(err)
				}
			}
		}
		o.add(c.Name, err)
		tail := ": it used " + why[c.Name]
		if j.set.Do == doLimit {
			tail = " to " + coresText(j.set.Cores) + tail
		}
		j.report(o, verb, bad, tail, false)
	}
}

// idle stops containers that do nothing, or tests when memory is low.
func (j job) idle(due, all []Container, why string) {
	o := j.inOrder(due, true, func(c *Container) error {
		b, err := j.running(c)
		if err != nil {
			return err
		}
		j.touched(c.Name)
		_, err = j.act(b, verbStop)
		return err
	})
	j.report(o, "Stopped", "Could not stop", ": "+why, true)
}

// handled notes that the stop of a schedule needs nothing more, or that it has
// to be tried again as Docker went away.
func (j job) handled(stop time.Time, o *outcome) {
	j.mu.Lock()
	if j.ctx.Err() != nil {
		j.mu.Unlock()
		return // turned off or changed: that noted its own time
	}
	if len(o.skipped[skipAway]) > 0 {
		j.r.again = j.now().Add(time.Minute)
		j.mu.Unlock()
		return
	}
	if !stop.IsZero() {
		j.r.state.Handled = stop
	}
	j.mu.Unlock()
	j.save(j.r)
}

// scheduledStop stops what the schedule is about, and remembers what it was.
func (j job) scheduledStop(s Snapshot, stop time.Time) {
	// What it still holds from an earlier night goes on to be off.
	j.mu.Lock()
	var old []stoppedBox
	for name, b := range j.r.stopped {
		b.period = stop
		j.r.stopped[name] = b
		old = append(old, b)
	}
	j.mu.Unlock()
	for _, b := range old {
		j.keep(b)
	}
	var due []Container
	for _, c := range s.Containers {
		// A paused one is as the user left it.
		if j.set.about(j.r.kind, &c) && !c.Protected && c.State != StateStopped && c.State != StatePaused {
			due = append(due, c)
		}
	}
	if len(due) == 0 {
		j.note(j.r, ruleSkipped, "Nothing to stop: %s", j.idleWhy(s))
		j.handled(stop, &outcome{})
		return
	}
	o := j.inOrder(due, true, func(c *Container) error {
		if j.Engine.protected(c.Name) {
			return skipProtected
		}
		b, err := j.fresh(c.Name, c.ID)
		if err != nil {
			return err
		}
		if st := b.state(); st == StateStopped || st == StatePaused {
			return skipChanged
		}
		// Written first: if ferrybox ends in the middle, it still knows.
		held := stoppedBox{name: c.Name, id: c.ID, period: stop, asked: j.now()}
		if j.set.StartAt != "" {
			j.keep(held)
		}
		a, err := j.act(b, verbStop)
		switch {
		case j.set.StartAt == "":
		case err == nil && a.ID != "":
			held.finished = a.Since.UnixNano()
			j.keep(held)
		case err == nil:
			j.release(c.Name) // it is gone
		}
		return err
	})
	j.report(o, "Stopped", "Could not stop", "", true)
	j.handled(stop, o)
}

// idleWhy says why a schedule found nothing to stop.
func (j job) idleWhy(s Snapshot) string {
	here, kept := 0, 0
	for i := range s.Containers {
		if c := &s.Containers[i]; j.set.about(j.r.kind, c) {
			here++
			if c.Protected {
				kept++
			}
		}
	}
	switch {
	case here == 0 && !j.set.All:
		return "there is no " + j.set.who("") + " now"
	case kept > 0 && kept == here:
		return "all of it is protected"
	}
	return "it was off already"
}

// keep remembers a container that the schedule stopped.
func (j job) keep(b stoppedBox) {
	j.mu.Lock()
	j.r.hold(b)
	j.mu.Unlock()
	j.write(j.r, "what it stopped", func() error { return j.db.hold(j.r.id, b) })
}

func (j job) release(name string) {
	j.mu.Lock()
	delete(j.r.stopped, name)
	j.mu.Unlock()
	j.write(j.r, "what it stopped", func() error { return j.db.release(j.r.id, name) })
}

// untouched says whether nobody started or stopped b since the rule stopped it.
func (b *stoppedBox) untouched(now *ctlBox) bool {
	at := dockerTime(now.State.FinishedAt)
	if b.finished != 0 {
		return at.UnixNano() == b.finished
	}
	// The answer was not heard. Then it is the one stop that fits.
	return !at.Before(b.asked.Add(-time.Minute)) && !at.After(b.asked.Add(longestGrace+time.Minute))
}

// scheduledStart starts again what the schedule stopped, and nothing else.
func (j job) scheduledStart(s Snapshot, due []stoppedBox) {
	held := map[string]stoppedBox{}
	var list []Container
	for _, b := range due {
		held[b.name] = b
		c := Container{Name: b.name}
		if i := slices.IndexFunc(s.Containers, func(c Container) bool { return c.Name == b.name }); i >= 0 {
			c = s.Containers[i]
		}
		list = append(list, c)
	}
	o := j.inOrder(list, false, func(c *Container) error {
		h := held[c.Name]
		b, err := j.fresh(h.name, h.id)
		if err == nil && (b.state() != StateStopped || !h.untouched(b)) {
			err = skipChanged
		}
		if err == nil {
			_, err = j.act(b, verbStart)
		}
		// Only what could not be told is tried again.
		if err != skipAway && err != skipOff {
			j.release(h.name)
		}
		return err
	})
	j.report(o, "Started", "Could not start", " again", true)
	j.handled(time.Time{}, o)
}

// lostText are the ports that a repair did not bring back.
func lostText(did Reconnected) string {
	if len(did.Lost) == 0 {
		return ""
	}
	return fmt.Sprintf(". Not back: %s", strings.Join(did.Lost, "; "))
}
