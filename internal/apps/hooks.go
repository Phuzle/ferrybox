package apps

import (
	"context"
	"errors"
	"sync"
)

// The parts that are services of their own start after the Daemon and give
// it, at their Start, what the engine and the reading routes need of them:
// Caddy's site file and domain checks (part 5), sources (part 6), reading a
// host's containers and the pruning of secret revisions (part 8).
type hooks struct {
	mu      sync.Mutex
	site    SiteMaker
	domains DomainChecker
	sources []Source
	found   func(ctx context.Context, host string) ([]Found, error)
	prune   func(ctx context.Context, app, env string) error
}

// UseCaddy gives the engine Caddy's site files and domain checks.
func (s *Daemon) UseCaddy(site SiteMaker, domains DomainChecker) {
	s.hooks.mu.Lock()
	defer s.hooks.mu.Unlock()
	s.hooks.site, s.hooks.domains = site, domains
}

// AddSource gives the engine a source of apps (templates).
func (s *Daemon) AddSource(src Source) {
	s.hooks.mu.Lock()
	s.hooks.sources = append(s.hooks.sources, src)
	e := s.engine
	s.hooks.mu.Unlock()
	if e != nil {
		e.AddSource(src)
	}
}

// UseFound gives the way to read a host's containers (part 8's), for the
// apps that GET /v1/apps and GET A answer.
func (s *Daemon) UseFound(found func(ctx context.Context, host string) ([]Found, error)) {
	s.hooks.mu.Lock()
	defer s.hooks.mu.Unlock()
	s.hooks.found = found
}

// UsePrune drops the secret revisions an environment no longer needs,
// after a version left a host (part 8's Prune).
func (s *Daemon) UsePrune(prune func(ctx context.Context, app, env string) error) {
	s.hooks.mu.Lock()
	defer s.hooks.mu.Unlock()
	s.hooks.prune = prune
}

// siteFile is the engine's Site: Caddy's when part 5 gave it, else none.
func (s *Daemon) siteFile(ctx context.Context, app, env string, v Version) ([]byte, error) {
	s.hooks.mu.Lock()
	f := s.hooks.site
	s.hooks.mu.Unlock()
	if f == nil {
		return nil, nil
	}
	return f(ctx, app, env, v)
}

// checkDomains is the engine's Domains.
func (s *Daemon) checkDomains(ctx context.Context, host string, ds []Domain, web []string) ([]Domain, error) {
	s.hooks.mu.Lock()
	f := s.hooks.domains
	s.hooks.mu.Unlock()
	if f == nil {
		return nil, errNoCaddy
	}
	return f(ctx, host, ds, web)
}

// found reads host's containers, when part 8 gave a way.
func (s *Daemon) found(ctx context.Context, host string) ([]Found, error) {
	s.hooks.mu.Lock()
	f := s.hooks.found
	s.hooks.mu.Unlock()
	if f == nil {
		return nil, errNoFound
	}
	return f(ctx, host)
}

var errNoFound = errors.New("nothing reads the hosts' containers yet")

// RemoveVersion records that a version left host (versionsLeft), then drops the secret
// revisions the environment no longer needs.
func (s *Daemon) RemoveVersion(ctx context.Context, app, env string, version int64, host string) error {
	if err := s.store.RemoveVersion(ctx, version, host); err != nil {
		return err
	}
	s.hooks.mu.Lock()
	f := s.hooks.prune
	s.hooks.mu.Unlock()
	if f == nil {
		return nil
	}
	return f(ctx, app, env)
}
