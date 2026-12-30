package apps

import (
	"sync"
	"time"
)

// EnvLocks is one lock per environment in the daemon: a deployment is made
// and its launch (with Caddy's site) built and sent under it, and every
// change of an environment's site holds it from "is a deployment running"
// to its load. So a site change and a deployment never take turns half way.
type EnvLocks struct {
	mu sync.Mutex
	m  map[string]chan struct{}
}

func (l *EnvLocks) ch(app, env string) chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string]chan struct{}{}
	}
	c := l.m[app+"/"+env]
	if c == nil {
		c = make(chan struct{}, 1)
		l.m[app+"/"+env] = c
	}
	return c
}

// Lock locks app/env and gives the unlock.
func (l *EnvLocks) Lock(app, env string) (unlock func()) {
	if l == nil {
		return func() {}
	}
	c := l.ch(app, env)
	c <- struct{}{}
	return func() { <-c }
}

// TryLock is Lock that waits at most wait; ok false: it is held.
func (l *EnvLocks) TryLock(app, env string, wait time.Duration) (unlock func(), ok bool) {
	if l == nil {
		return func() {}, true
	}
	c := l.ch(app, env)
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case c <- struct{}{}:
		return func() { <-c }, true
	case <-t.C:
		return nil, false
	}
}

// LockEnvironment is the daemon's EnvLocks, for Caddy's site changes: false
// when a deployment of it is being made or launched (wait at most wait).
func (s *Daemon) LockEnvironment(app, env string, wait time.Duration) (unlock func(), ok bool) {
	return s.envLocks.TryLock(app, env, wait)
}
