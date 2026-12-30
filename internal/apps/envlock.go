package apps

import "sync"

// EnvLocks is one lock per environment in the daemon: a deployment is made
// and its launch (with Caddy's site) built under it, and every change of an
// environment's site holds it from "is a deployment running" to its load.
// So a site change and a deployment never take turns half way.
type EnvLocks struct {
	mu sync.Mutex
	m  map[string]*sync.Mutex
}

// Lock locks app/env and gives the unlock.
func (l *EnvLocks) Lock(app, env string) (unlock func()) {
	if l == nil {
		return func() {}
	}
	l.mu.Lock()
	if l.m == nil {
		l.m = map[string]*sync.Mutex{}
	}
	m := l.m[app+"/"+env]
	if m == nil {
		m = &sync.Mutex{}
		l.m[app+"/"+env] = m
	}
	l.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// LockEnvironment is the daemon's EnvLocks, for Caddy's site changes.
func (s *Daemon) LockEnvironment(app, env string) (unlock func()) {
	return s.envLocks.Lock(app, env)
}
