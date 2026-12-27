package monitor

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/selfupdate"
)

const (
	visitFor  = 90 * time.Second // one ssh
	mostTurns = 20               // of one visit, when there is more than fits in one answer
	// namesEvery is how often Docker is asked for the containers' names, if
	// there is no new one.
	namesEvery = 5 * time.Minute
	// configEvery is how long a Config that was left there may wait for the
	// probe, and refusedEvery when it is sent again after it was refused.
	configEvery  = 3 * time.Minute
	refusedEvery = time.Hour
	pruneEvery   = time.Hour
)

var (
	errAgain     = errors.New("the network changed: once more")
	errNoNetwork = errors.New("this computer has no network")
	errMissing   = errors.New("the probe is not there")
	errOldProbe  = errors.New("the probe is too old")
	errOther     = errors.New("this is another server than before")
	errStopping  = errors.New("ferrybox is stopping")
	errNoSeat    = errors.New("the probe does not take the alert rules")
	errShared    = errors.New("the alert rules are not kept apart from others'")
)

// hereError is about what is kept on this computer, not about the server.
type hereError struct{ err error }

func (e *hereError) Error() string { return "its figures cannot be saved here: " + e.err.Error() }

func (e *hereError) Unwrap() error { return e.err }

// probeError is a probe that is there and does not do what it should.
type probeError struct{ said string }

func (e *probeError) Error() string { return "the probe could not be read: " + sshReason(e.said) }

// backoff is how long to wait after so many visits in a row that failed.
func backoff(fails int, code string, watched bool) time.Duration {
	if code == CodePassword || code == CodeHostKey {
		// Every try is a login that failed, and some servers shut such a
		// client out. Nobody watching changes that.
		return []time.Duration{10 * time.Minute, 30 * time.Minute, time.Hour}[min(max(fails, 1), 3)-1]
	}
	steps := []time.Duration{15 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 30 * time.Minute}
	d := steps[min(max(fails, 1), len(steps))-1]
	if watched {
		d = min(d, time.Minute)
	}
	return d
}

// loop has the visits made when it is time.
func (s *Service) loop() {
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		case <-s.wake:
		}
		s.tick()
		t.Reset(s.untilNext())
	}
}

func (s *Service) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) untilNext() time.Duration {
	now, d := s.now(), tickEvery
	if s.network() == "" {
		return d
	}
	for _, b := range s.all() {
		b.mu.Lock()
		host, waits, next := b.row.host, b.row.off == nil && !b.gone && b.flight == nil, b.next
		b.mu.Unlock()
		if waits && !s.working(host) {
			d = min(d, next.Sub(now))
		}
	}
	return max(d, 200*time.Millisecond)
}

// tick looks who is to be visited now.
func (s *Service) tick() {
	// By the wall clock: the other one can stand still in sleep.
	now, net := s.now().Round(0), s.network()
	s.mu.Lock()
	slept := now.Sub(s.ticked).Abs() > 6*tickEvery
	moved := net != s.lastNet
	s.lastNet, s.ticked = net, now
	s.mu.Unlock()
	s.compare()
	if net == "" {
		return // it can only fail
	}
	if slept || moved {
		s.kick(now)
	}
	for _, b := range s.all() {
		b.mu.Lock()
		off := b.row.off != nil
		due := !off && !b.gone && b.flight == nil && !b.next.After(now)
		old := off && now.Sub(b.prunedAt).Abs() >= 24*time.Hour
		if old {
			b.prunedAt = now
		}
		host := b.row.host
		b.mu.Unlock()
		switch {
		case due && !s.working(host):
			s.begin(b)
		case old:
			s.wg.Go(func() { s.age(b, host, now) })
		}
	}
}

// age drops what is too old of a history that is only kept, and in the end
// all of it.
func (s *Service) age(b *box, host string, now time.Time) {
	err := b.st.prune(s.ctx, now)
	empty := false
	if err == nil {
		empty, err = b.st.empty(s.ctx)
	}
	if err != nil {
		if s.ctx.Err() == nil {
			s.log.Warn("monitor: an old history cannot be cleaned up", "host", host, "err", err)
		}
		return
	}
	if empty && now.Sub(b.row.since) > time.Hour {
		s.drop(b, host)
	}
}

// kick has every server visited now, because this computer was asleep or has
// another network: a visit that goes on would notice much later.
func (s *Service) kick(now time.Time) {
	for _, b := range s.all() {
		b.mu.Lock()
		b.next = now
		if b.flight != nil {
			b.again = true
			b.flight.cancel(errAgain)
		}
		b.mu.Unlock()
	}
}

// compare puts the list and the ssh settings together: a host that has
// another name now goes on under that, and one that is gone is not visited.
func (s *Service) compare() {
	if s.SSHHosts == nil {
		return
	}
	hosts, ok := s.SSHHosts()
	if !ok {
		return
	}
	for _, b := range s.all() {
		b.mu.Lock()
		host, address, off := b.row.host, b.row.address, b.row.off != nil
		now, there := hosts[host]
		was := b.gone
		b.gone = !there
		if there && now != address {
			b.row.address = now
		}
		r := b.row
		if there && was {
			b.next = time.Time{}
		}
		b.mu.Unlock()
		if there {
			if now != address {
				if err := s.list.save(s.ctx, r); err != nil {
					s.log.Warn("monitor: a changed address cannot be saved", "host", host, "err", err)
				}
			}
			continue
		}
		if s.working(host) {
			continue
		}
		to := ""
		for name, a := range hosts {
			if a != address || address == "" || s.box(name) != nil || s.working(name) {
				continue
			}
			if to != "" {
				to = ""
				break // more than one: nobody knows which it became
			}
			to = name
		}
		if to != "" {
			s.rename(b, host, to)
		} else if !was && !off {
			s.log.Info("monitor: a monitored host is not in the ssh settings any more", "host", host)
			s.changed()
		}
	}
}

func (s *Service) rename(b *box, from, to string) {
	if err := s.list.rename(s.ctx, from, to); err != nil {
		s.log.Warn("monitor: a host's new name cannot be saved", "from", from, "to", to, "err", err)
		return
	}
	s.mu.Lock()
	delete(s.boxes, from)
	delete(s.jobs, from)
	s.boxes[to] = b
	s.mu.Unlock()
	b.mu.Lock()
	b.row.host, b.gone, b.next = to, false, time.Time{}
	b.mu.Unlock()
	s.log.Info("monitor: a host has another name now", "from", from, "to", to)
	s.record(history.Event{Kind: history.Change, Object: to, Result: history.Info, Text: "Monitoring goes on under the new name", Detail: "It was " + from, Link: pageOf(to)})
	for _, do := range s.onRename {
		do(from, to)
	}
	s.changed()
}

// Visit has a server visited soon, for example after a rule changed. It does
// not wait. An unknown host is nothing.
func (s *Service) Visit(host string) {
	b := s.box(host)
	if b == nil {
		return
	}
	b.mu.Lock()
	b.next, b.again = s.now(), b.flight != nil
	b.mu.Unlock()
	s.poke()
}

// watch notes that a page shows a server.
func (s *Service) watch(b *box) {
	now := s.now()
	b.mu.Lock()
	b.asked = now
	due := false
	if b.row.off == nil && b.trouble == nil && b.known.Heard != 0 {
		// Every 15 seconds from the last visit on.
		if at := when(b.known.Heard).Add(watchEvery); b.next.After(at) {
			b.next, due = at, true
		}
	} else if b.trouble != nil && b.trouble.code != CodePassword && b.trouble.code != CodeHostKey {
		if at := now.Add(watchEvery); b.next.After(at.Add(time.Minute)) {
			b.next, due = at, true
		}
	}
	b.mu.Unlock()
	if due {
		s.poke()
	}
}

// gate is held by whoever talks to a host: one at a time.
func (s *Service) gate(host string) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.gates[host]
	if g == nil {
		g = make(chan struct{}, 1)
		s.gates[host] = g
	}
	return g
}

func take(ctx context.Context, c chan struct{}) error {
	select {
	case c <- struct{}{}:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// begin begins a visit, or gives back the one that goes on.
func (s *Service) begin(b *box) *flight {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.flight != nil {
		return b.flight
	}
	f := &flight{done: make(chan struct{})}
	s.mu.Lock()
	stopped := s.stopped
	if !stopped {
		s.wg.Add(1)
	}
	s.mu.Unlock()
	if stopped {
		f.err, f.cancel = errStopping, func(error) {}
		close(f.done)
		return f
	}
	var ctx context.Context
	ctx, f.cancel = context.WithCancelCause(s.ctx)
	b.flight, b.again = f, false
	began := s.now()
	go func() {
		defer s.wg.Done()
		defer f.cancel(nil)
		host := b.host()
		f.err = func() error {
			if err := take(ctx, s.gate(host)); err != nil {
				return err
			}
			defer func() { <-s.gate(host) }()
			if err := take(ctx, s.room); err != nil {
				return err
			}
			defer func() { <-s.room }()
			return s.collect(ctx, b, host)
		}()
		if ctx.Err() != nil {
			f.err = context.Cause(ctx)
		}
		s.landed(b, host, began, f.err)
		b.mu.Lock()
		b.flight = nil
		b.mu.Unlock()
		close(f.done)
		s.poke()
		s.changed()
	}()
	return f
}

// collectNow visits a server at once, and waits for it.
func (s *Service) collectNow(ctx context.Context, b *box) error {
	b.mu.Lock()
	host, off, gone := b.row.host, b.row.off != nil, b.gone
	b.mu.Unlock()
	switch {
	case off:
		return refuse(http.StatusConflict, "off", "%s is not monitored.", host)
	case gone:
		return refuse(http.StatusConflict, CodeUnknown, "%s is not in your ssh settings any more.", host)
	case s.working(host):
		return refuse(http.StatusConflict, "busy", "Monitoring of %s is being switched right now.", host)
	}
	f := s.begin(b)
	select {
	case <-f.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	if f.err != nil && !errors.Is(f.err, errAgain) && !errors.Is(f.err, errStopping) {
		// Somebody waits for the answer: the first failure counts.
		s.fail(b, host, f.err, true)
	}
	return nil
}

// landed plans the next visit.
func (s *Service) landed(b *box, host string, began time.Time, err error) {
	now := s.now()
	if err != nil {
		if errors.Is(err, errAgain) || errors.Is(err, context.Canceled) || errors.Is(err, errStopping) {
			b.mu.Lock()
			b.next = now
			b.mu.Unlock()
			return
		}
		b.mu.Lock()
		b.fails++
		n := b.fails
		b.mu.Unlock()
		s.fail(b, host, err, n > 1)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fails = 0
	every := visitEvery + time.Duration(rand.Int64N(int64(30*time.Second))) // not all at the same moment
	if now.Sub(b.asked) <= watchedFor {
		every = watchEvery
	}
	b.next = began.Add(every)
	if b.sentID != "" && now.Sub(b.sentAt) < time.Minute {
		b.next = minTime(b.next, now.Add(20*time.Second)) // did the probe take it?
	}
	if b.again || !b.next.After(now) {
		b.next = now
	}
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// fail notes why a server could not be collected from. The first time in a
// row can be a hiccup, and is only shown when somebody asked (show).
func (s *Service) fail(b *box, host string, err error, show bool) {
	now := s.now()
	t := s.troubleOf(host, err)
	b.mu.Lock()
	watched := now.Sub(b.asked) <= watchedFor
	wait := backoff(b.fails, t.code, watched)
	if t.code == CodeStopped || t.code == CodeMissing || t.code == CodeOldProbe || t.code == CodeOther {
		show, wait = true, visitEvery // the server answers: there is nothing to wait out
		if watched {
			wait = 4 * watchEvery
		}
	}
	b.next = now.Add(wait)
	if show {
		b.trouble = &t
	}
	heard, since := b.known.Heard, b.row.since
	b.mu.Unlock()
	if !show {
		return
	}
	s.log.Info("monitor: no figures from a server", "host", host, "code", t.code, "why", t.reason)
	at := since
	if heard != 0 {
		at = when(heard)
	}
	kind := ""
	switch t.code {
	case CodeSSH:
		kind = EventSilent
	case CodeMissing:
		kind = EventStopped
	}
	if kind != "" {
		if err := b.st.begin(context.WithoutCancel(s.ctx), kind, at); err != nil {
			s.log.Warn("monitor: an event cannot be saved", "host", host, "err", err)
		}
	}
}

// troubleOf says what is wrong, and what helps.
func (s *Service) troubleOf(host string, err error) trouble {
	on := "`ferrybox hosts monitor " + host + " on`"
	var p *probeError
	var stopped *stoppedError
	var here *hereError
	switch {
	case errors.As(err, &here):
		return trouble{StateQuiet, CodeHere, "The figures of " + host + " cannot be saved on this computer: " + clean(here.err.Error(), 200) + ".", "See whether its disk is full. The probe goes on measuring: nothing is lost for 7 days."}
	case errors.Is(err, errNoNetwork):
		return trouble{StateQuiet, CodeNoNetwork, "This computer has no network, so " + host + " cannot be asked.", "ferrybox asks as soon as there is one."}
	case errors.Is(err, errMissing):
		return trouble{StateStopped, CodeMissing, "The probe is not on " + host + " any more. Somebody removed it, or the server was set up anew.", "Put it there again: " + on + "."}
	case errors.Is(err, errOldProbe):
		return trouble{StateOutdated, CodeOldProbe, "The probe on " + host + " is too old for this ferrybox to read.", "Update it: " + on + ". It loses nothing."}
	case errors.Is(err, errOther):
		return trouble{StateQuiet, CodeOther, host + " leads to another server than before in your ssh settings. Its figures are not mixed with the old ones.",
			"If the server moved or was set up anew, go on with it: " + on + ". To begin a new history, forget the old one first: `ferrybox hosts monitor " + host + " off -forget -delete-history`."}
	case errors.Is(err, errNoSeat):
		return trouble{StateLeft, CodeNoSeat, "The probe on " + host + " does not take the alert rules of this ferrybox: another ferrybox put it there, or you log in as another user now. The figures come as before.",
			"Switch it on again, and it has a place for your rules: " + on + "."}
	case errors.Is(err, errShared):
		return trouble{StateLeft, CodeShared, "Another ferrybox updated the probe on " + host + ". Your alert rules still work there, but they have no place of their own yet: an older ferrybox can overwrite them.",
			"Switch it on again, and they have one: " + on + "."}
	case errors.As(err, &stopped):
		return trouble{StateStopped, CodeStopped, stopped.why, "Start it again: " + on + "."}
	case errors.As(err, &p):
		return trouble{StateStopped, CodeStopped, "The probe on " + host + " does not answer as it should: " + sshReason(p.said) + ".", "Put it there again: " + on + "."}
	}
	code, why := sshProblem(host, err)
	t := trouble{StateQuiet, code, strings.TrimSuffix(why, ".") + ".", "ferrybox tries again by itself. To see what ssh says: `ssh " + host + "`."}
	switch code {
	case CodePassword:
		t.state = StatePassword
		t.fix = "Unlock your key with `ssh-add`, or log in once with `ssh " + host + "`. The probe goes on measuring: nothing is lost for 7 days."
	case CodeHostKey:
		t.fix = "Look at the key first: `ssh " + host + "`."
	}
	return t
}

// stoppedError is a server that answers with a probe that does not run.
type stoppedError struct{ why string }

func (e *stoppedError) Error() string { return e.why }

// collect fetches what is new, and leaves a new Config there. The caller holds
// the host's gate.
func (s *Service) collect(ctx context.Context, b *box, host string) error {
	if s.network() == "" {
		return errNoNetwork
	}
	b.mu.Lock()
	k, names := b.known, maps.Clone(b.names)
	every := namesEvery
	if b.noNames {
		every = visitEvery
	}
	ask := s.now().Sub(b.namesAt).Abs() >= every
	noNames, address := b.noNames, b.row.address
	b.mu.Unlock()
	if names == nil {
		names = map[string]name{}
	}
	began, rewound, again := s.now(), false, false
	late := false
	if o, there, err := b.st.open(ctx, EventSilent); err != nil {
		return &hereError{err}
	} else if there {
		late = began.Sub(when(o.at)) > shortGap
	}
	for turn := 0; ; turn++ {
		a, off, err := s.readOnce(ctx, host, k, ask)
		if err != nil {
			return err
		}
		now := s.now()
		if a.asked || a.refused {
			ask, noNames = false, a.refused
			b.mu.Lock()
			b.namesAt, b.noNames = now, noNames
			b.mu.Unlock()
			maps.Copy(names, a.names)
		}
		if k.Head != nil && k.Head.Key != "" && a.head.Key != "" && k.Head.Key != a.head.Key && k.Address != "" && k.Address != address {
			return errOther
		}
		if k.Since > a.head.Now.Unix()+60 && !rewound {
			// Its clock was put back: what it has now is before what was
			// asked for.
			k.Since, k.Fine, rewound = 0, 0, true
			continue
		}
		if !a.asked && !noNames && !again && a.strangers(names) {
			ask, again = true, true // a new container: what is it called?
			continue
		}
		next := s.take(&a, &k, names, off, now)
		k.Address = address
		// The cursor is only saved once everybody heard of it.
		held := next
		held.known.Since, held.known.Fine = b.cursors()
		if err := b.st.put(ctx, held, now); err != nil {
			return &hereError{err}
		}
		b.mu.Lock()
		b.known, b.names = held.known, maps.Clone(names)
		b.mu.Unlock()
		// The probe gives what is newer than the last whole minute again: it
		// is told once.
		fresh, err := b.st.untold(ctx, held)
		if err != nil {
			return &hereError{err}
		}
		r := Report{At: now, Head: a.head, Events: []probe.Event{}, Alerts: b.changed(a.alerts), Names: plainNames(names), Late: late}
		for _, i := range fresh {
			r.Events = append(r.Events, held.given[i])
		}
		for _, do := range s.onReport {
			do(host, r)
		}
		b.tell(a.alerts)
		if err := b.st.heard(ctx, held, k); err != nil {
			return &hereError{err}
		}
		b.mu.Lock()
		b.known = k
		b.mu.Unlock()
		if !a.end.More || turn >= mostTurns {
			break
		}
	}
	now := s.now()
	b.mu.Lock()
	prune := now.Sub(b.prunedAt).Abs() >= pruneEvery
	b.mu.Unlock()
	if prune {
		if err := b.st.prune(ctx, now); err != nil {
			return &hereError{err}
		}
		b.mu.Lock()
		b.prunedAt = now
		b.mu.Unlock()
	}
	if err := s.settle(ctx, b, *k.Head, now); err != nil {
		return &hereError{err}
	}
	s.refresh(ctx, b, now)
	if k.Head.Now.Sub(k.Head.Alive) > deadAfter {
		return &stoppedError{s.whyStopped(ctx, host, *k.Head)}
	}
	// Without a seat the figures come all the same.
	var apart error
	if k.Head.Seats && !k.Head.Seat {
		apart = errShared
	}
	if err := s.configure(ctx, b, host, *k.Head); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.log.Warn("monitor: the alert rules could not be left on a server", "host", host, "err", err)
		var e *sshError
		if errors.As(err, &e) && e.code == NoPlace {
			apart = errNoSeat
		}
	}
	b.mu.Lock()
	b.trouble = nil
	if apart != nil {
		t := s.troubleOf(host, apart)
		b.trouble = &t
	}
	b.mu.Unlock()
	return nil
}

// mostTold is how many alerts are remembered as told.
const mostTold = 2000

// changed are the alerts that are not as they were told before.
func (b *box) changed(list []probe.Alert) []probe.Alert {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []probe.Alert{}
	for _, a := range list {
		if t, ok := b.told[a.ID]; !ok || !a.Changed.Equal(t) {
			out = append(out, a)
		}
	}
	return out
}

func (b *box) tell(list []probe.Alert) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.told == nil || len(b.told) > mostTold {
		b.told = map[string]time.Time{}
	}
	for _, a := range list {
		b.told[a.ID] = a.Changed
	}
}

func (b *box) cursors() (since, fine int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.known.Since, b.known.Fine
}

func plainNames(names map[string]name) map[string]string {
	out := make(map[string]string, len(names))
	for id, n := range names {
		out[id] = n.name
	}
	return out
}

// strangers says whether a container runs whose name is not known.
func (a *answer) strangers(names map[string]name) bool {
	var newest *probe.Sample
	for i := range a.samples {
		if newest == nil || a.samples[i].At > newest.At {
			newest = &a.samples[i]
		}
	}
	if newest == nil {
		return false
	}
	for id := range newest.Containers {
		if _, ok := names[id]; !ok {
			return true
		}
	}
	return false
}

// readOnce is one ssh to the probe.
func (s *Service) readOnce(ctx context.Context, host string, k known, names bool) (answer, float64, error) {
	cctx, cancel := context.WithTimeout(ctx, visitFor)
	defer cancel()
	out := &limited{most: mostRaw, mark: readMark}
	err := s.ssh().run(cctx, host, readScript(s.seat, k.Since, k.Fine, names), nil, out)
	var e *sshError
	if errors.As(err, &e) && e.code > 0 && e.code != 255 && bytes.Contains(out.bytes(), readMark) {
		if said := strings.ToLower(e.said); e.code == 2 || strings.Contains(said, "not defined") || strings.Contains(said, "unknown command") {
			return answer{}, 0, errOldProbe
		}
		return answer{}, 0, &probeError{e.said}
	}
	if err != nil {
		return answer{}, 0, err
	}
	here := s.now().Add(-out.age())
	a, err := parseAnswer(out.bytes())
	switch {
	case err != nil:
		return a, 0, err
	case a.missing:
		return a, 0, errMissing
	case a.head.Protocol < 1:
		return a, 0, errOldProbe
	}
	return a, offBy(a.head.Now, here, k.Offset), nil
}

// take makes of an answer what is stored, and moves k on to it.
func (s *Service) take(a *answer, k *known, names map[string]name, off float64, now time.Time) batch {
	raw := make([]int64, len(a.events))
	for i, e := range a.events {
		raw[i] = e.At.UnixMilli()
	}
	server := a.head.Now.Unix()
	a.shift(off)
	next := a.batchOf(names, off, now, raw)
	head := a.head
	k.Head, k.Offset = &head, off
	if head.Now.Sub(head.Alive) <= deadAfter {
		k.Heard = now.Unix()
	} else {
		k.Heard = min(now.Unix(), max(k.Heard, head.Alive.Unix()))
	}
	last := int64(0)
	if k.Last != nil && k.Last.At <= now.Unix()+60 {
		last = k.Last.At
	}
	minute := int64(0)
	for i := range a.samples {
		x := &a.samples[i]
		at := x.At - int64(off)
		if x.At > server+60 || at > now.Unix()+60 {
			continue // or the cursor would be in the future too
		}
		if x.Step == 60 {
			minute = max(minute, x.At)
		} else {
			k.Fine = max(k.Fine, x.At)
		}
		// Of two that end at the same time, the finer one is newer.
		if at > last || at == last && x.Step < 60 {
			last = at
			k.Last = &lastSample{At: at, Sample: x}
		}
	}
	if n := a.end.Next; n > 0 && n <= server+60 {
		k.Since = max(k.Since, n)
	} else {
		k.Since = max(k.Since, minute)
	}
	next.known = *k
	return next
}

// settle ends what was wrong until now, as far as it is over.
func (s *Service) settle(ctx context.Context, b *box, h probe.Head, now time.Time) error {
	if o, there, err := b.st.open(ctx, EventSilent); err != nil {
		return err
	} else if there {
		kind := EventSilent
		n, err := b.st.measured(ctx, o.at, now.Unix())
		if err != nil {
			return err
		}
		gap := now.Unix() - o.at
		switch {
		case gap < int64(shortGap/time.Second):
			kind = "" // a hiccup
		case int64(n)*60 >= gap/2:
			kind = EventLater
		case h.Boot.Unix() > o.at:
			kind = "" // it was off: the probe tells that itself
		}
		if err := b.st.end(ctx, o, kind, now); err != nil {
			return err
		}
	}
	if h.Now.Sub(h.Alive) > deadAfter {
		return b.st.begin(ctx, EventStopped, h.Alive)
	}
	o, there, err := b.st.open(ctx, EventStopped)
	if err != nil || !there {
		return err
	}
	kind, end := EventStopped, now
	if h.Started.Unix() > o.at && h.Started.Before(now) {
		end = h.Started
	}
	if h.Boot.Unix() > o.at || end.Unix()-o.at < int64(shortGap/time.Second) {
		kind = ""
	}
	return b.st.end(ctx, o, kind, end)
}

// whyStopped asks systemd, which any user may, why the probe does not run.
func (s *Service) whyStopped(ctx context.Context, host string, h probe.Head) string {
	why := host + " answers, but the probe there stopped measuring."
	cctx, cancel := context.WithTimeout(ctx, lookFor)
	defer cancel()
	out, err := s.ssh().text(cctx, host, "echo; systemctl show "+probe.Unit+" -p ActiveState -p Result -p ExecMainStatus 2>/dev/null </dev/null", nil)
	if err != nil {
		return why
	}
	kv := map[string]string{}
	for line := range strings.Lines(out) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		kv[k] = clean(v, 40)
	}
	switch {
	case kv["Result"] == "oom-kill":
		why += " The system ended it because memory ran out. That is meant to be: it goes first, before your programs."
	case kv["ActiveState"] == "failed":
		why += " It failed (exit code " + kv["ExecMainStatus"] + ")."
	case kv["ActiveState"] == "inactive":
		why += " Somebody stopped it."
	case kv["ActiveState"] == "active" || kv["ActiveState"] == "activating":
		why += " systemd says that it runs."
	}
	return why
}

// configure leaves a new Config for the probe, when there is one.
func (s *Service) configure(ctx context.Context, b *box, host string, h probe.Head) error {
	if s.config == nil || s.Seal == nil || s.Scripts == nil || h.Key == "" {
		return nil
	}
	c, err := s.config(host)
	if err != nil || c == nil {
		return err
	}
	now := s.now()
	b.mu.Lock()
	if c.ID == h.Config {
		b.sentID = ""
		b.mu.Unlock()
		return nil
	}
	every := configEvery
	if h.ConfigError != "" {
		every = refusedEvery
	}
	waits := b.sentID == c.ID && now.Sub(b.sentAt).Abs() < every
	b.mu.Unlock()
	if waits {
		return nil
	}
	mine := *c
	if mine.Protocol == 0 {
		mine.Protocol = probe.Protocol
	}
	if mine.Made.IsZero() {
		mine.Made = now.UTC()
	}
	seat := ""
	if h.Seat {
		seat = s.seat
	}
	sealed, err := s.Seal(h.Key, mine)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, lookFor)
	defer cancel()
	if _, err := s.ssh().text(cctx, host, s.Scripts.PutConfig(seat), bytes.NewReader(sealed)); err != nil {
		return err
	}
	b.mu.Lock()
	b.sentID, b.sentAt = c.ID, now
	b.mu.Unlock()
	s.log.Info("monitor: left new alert rules on a server", "host", host)
	return nil
}

// shares says whether the Config that a probe has of those without a seat is
// this ferrybox's own.
func (s *Service) shares(host string, h *probe.Head) bool {
	if h == nil || h.Seat || h.Config == "" || s.config == nil {
		return false
	}
	if b := s.box(host); b != nil {
		b.mu.Lock()
		sent := b.sentID
		b.mu.Unlock()
		if sent == h.Config {
			return true
		}
	}
	c, err := s.config(host)
	return err == nil && c != nil && c.ID == h.Config
}

// outdated says whether this ferrybox brings a newer probe than the one there.
func (s *Service) outdated(h *probe.Head, sum string) bool {
	if h.Protocol < probe.Protocol {
		return true
	}
	if _, mine, ok := s.binary(h.Arch); !ok || mine == sum {
		return false // nothing better, or the very same
	}
	return selfupdate.Newer(s.Version, h.Version)
}
