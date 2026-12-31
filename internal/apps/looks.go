package apps

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

const (
	// lookTimeout is how long one look at a host may take.
	lookTimeout = 20 * time.Second
	// lookEvery: a look that ended less long ago is new enough for a list.
	lookEvery = 15 * time.Second
)

// Found is a container of ferrybox's on a host, with the app and service it
// is of.
type Found struct {
	App, Service string
	Container
}

// Looks is what the hosts last said of their containers. A list is filled
// from it at once; the looks run behind it, one per host at a time, so a
// slow or dead host holds nothing up. Changed is told when a look brought
// something new. Nothing is asked while nobody asks for a list.
type Looks struct {
	// Read reads the containers of one host.
	Read    func(ctx context.Context, host string) ([]Found, error)
	Changed func()
	Now     func() time.Time

	mu    sync.Mutex
	ctx   context.Context // the daemon's; nil: not started, or ended
	wg    sync.WaitGroup
	hosts map[string]*look
}

type look struct {
	found []Found
	seen  time.Time     // the host last said which containers it has
	tried time.Time     // the last look ended
	away  time.Time     // it does not answer, since the first look that said so
	stale bool          // something changed since the last look began
	again bool          // asked for while a look that is stale already runs
	done  chan struct{} // closed when the look that runs ends; nil: none runs
}

func (l *Looks) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// Start lets looks run until ctx ends.
func (l *Looks) Start(ctx context.Context) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ctx = ctx
}

// Stop starts no more looks and waits for those that run (their context has
// ended).
func (l *Looks) Stop() {
	l.mu.Lock()
	l.ctx = nil
	l.mu.Unlock()
	l.wg.Wait()
}

// Fill puts the containers last seen into the services of list, says when
// (Environment.Seen), and has the hosts looked at again when that is long
// ago.
func (l *Looks) Fill(list []App) {
	for i := range list {
		a := &list[i]
		for j := range a.Services {
			a.Services[j].Containers = nil
		}
		for j := range a.Environments {
			e := &a.Environments[j]
			e.Seen = nil
			for _, h := range e.Hosts {
				l.Ask(h.Host)
				found, seen := l.of(h.Host)
				// Older than the environment: what an app removed before
				// left, under the same name.
				if seen.IsZero() || seen.Before(e.Created) {
					continue
				}
				if e.Seen == nil || seen.Before(*e.Seen) {
					e.Seen = &seen
				}
				for _, f := range found {
					if f.App != a.Name || f.Environment != e.Name {
						continue
					}
					if k := slices.IndexFunc(a.Services, func(s Service) bool { return s.Name == f.Service }); k >= 0 {
						a.Services[k].Containers = append(a.Services[k].Containers, f.Container)
					}
				}
			}
		}
	}
}

func (l *Looks) of(host string) ([]Found, time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.hosts[host]
	if h == nil {
		return nil, time.Time{}
	}
	return h.found, h.seen
}

// Away says, as a sentence, that host did not answer the last look; "" when
// it did, or was not looked at yet.
func (l *Looks) Away(host string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.hosts[host]
	if h == nil || h.away.IsZero() {
		return ""
	}
	n, unit := int(l.now().Sub(h.away).Minutes()), "minute"
	switch {
	case n < 1:
		return host + " did not answer."
	case n >= 48*60:
		n, unit = n/(24*60), "day"
	case n >= 120:
		n, unit = n/60, "hour"
	}
	if n > 1 {
		unit += "s"
	}
	return fmt.Sprintf("%s has not answered for %d %s.", host, n, unit)
}

// Stale: what runs may have changed, on any host; the next Ask looks again.
func (l *Looks) Stale() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, h := range l.hosts {
		h.stale = true
	}
}

// Ask has host looked at behind the caller's back, unless the last look is
// new enough.
func (l *Looks) Ask(host string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.host(host)
	if h.done == nil && !h.stale && !h.tried.IsZero() && l.now().Sub(h.tried) < lookEvery {
		return
	}
	l.start(host, h)
}

// Look looks at host now, or waits for the look that runs, until ctx ends.
func (l *Looks) Look(ctx context.Context, host string) {
	l.mu.Lock()
	h := l.host(host)
	l.start(host, h)
	done := h.done
	l.mu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (l *Looks) host(name string) *look {
	if l.hosts == nil {
		l.hosts = map[string]*look{}
	}
	h := l.hosts[name]
	if h == nil {
		h = &look{}
		l.hosts[name] = h
	}
	return h
}

// start runs a look at host, or notes that the one that runs began too
// early. l.mu is held.
func (l *Looks) start(name string, h *look) {
	if h.done != nil {
		h.again = h.again || h.stale
		return
	}
	if l.ctx == nil || l.Read == nil {
		return
	}
	ctx := l.ctx
	h.done, h.stale = make(chan struct{}), false
	l.wg.Go(func() {
		for {
			lctx, cancel := context.WithTimeout(ctx, lookTimeout)
			found, err := l.Read(lctx, name)
			away := errors.Is(err, ErrNoAnswer) || errors.Is(err, ErrLost) || err != nil && lctx.Err() != nil
			cancel()
			// ferrybox stops: that says nothing of the host.
			if ctx.Err() == nil && l.keep(h, found, err, away) && l.Changed != nil {
				l.Changed()
			}
			l.mu.Lock()
			if !h.again || ctx.Err() != nil {
				close(h.done)
				h.done = nil
				l.mu.Unlock()
				return
			}
			h.again, h.stale = false, false
			l.mu.Unlock()
		}
	})
}

// keep notes what a look brought and says whether it is new. A look that
// failed leaves the containers as they were last seen.
func (l *Looks) keep(h *look, found []Found, err error, away bool) (changed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	h.tried = now
	was := !h.away.IsZero()
	switch {
	case err == nil:
		changed = was || h.seen.IsZero() || !slices.EqualFunc(h.found, found, sameFound)
		h.found, h.seen, h.away = found, now, time.Time{}
	case away:
		changed = !was
		if !was {
			h.away = now
		}
	default: // it answers, but Docker there does not
		changed = was
		h.away = time.Time{}
	}
	return changed
}

func sameFound(a, b Found) bool {
	at, bt := a.Started, b.Started
	a.Started, b.Started = time.Time{}, time.Time{}
	return a == b && at.Equal(bt)
}

// LookAt looks at host now and gives HostAway's sentence; "" when it
// answered.
func (s *Daemon) LookAt(ctx context.Context, host string) string {
	s.looks.Look(ctx, host)
	return s.looks.Away(host)
}

// HostAway says, as a sentence, that host did not answer the last look, and
// has it looked at again when that is long ago.
func (s *Daemon) HostAway(host string) string {
	s.looks.Ask(host)
	return s.looks.Away(host)
}
