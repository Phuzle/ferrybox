package apps

import (
	"context"
	"sync"
	"time"
)

// fillTimeout is how long a list waits for the hosts' containers.
const fillTimeout = 10 * time.Second

// The parts that are services of their own start after the Daemon and give
// it, at their Start, what the engine and the reading routes need of them:
// Caddy's site file and domain checks (part 5), sources (part 6), the
// containers of a list and the pruning of secret revisions (part 8).
type hooks struct {
	mu      sync.Mutex
	site    SiteMaker
	domains DomainChecker
	sources []Source
	fill    func(ctx context.Context, list []App) error
	prune   func(ctx context.Context, app, env string) error
	logins  func(ctx context.Context, registry string) (Login, bool, error)
	ended   func(Deployment)
}

// UseEnded tells f of each deployment that ended (part 12's commit
// statuses). f returns at once.
func (s *Daemon) UseEnded(f func(Deployment)) {
	s.hooks.mu.Lock()
	defer s.hooks.mu.Unlock()
	s.hooks.ended = f
}

// UseLogins gives the engine the image logins (part 12).
func (s *Daemon) UseLogins(f func(ctx context.Context, registry string) (Login, bool, error)) {
	s.hooks.mu.Lock()
	defer s.hooks.mu.Unlock()
	s.hooks.logins = f
}

func (s *Daemon) imageLogin(ctx context.Context, registry string) (Login, bool, error) {
	s.hooks.mu.Lock()
	f := s.hooks.logins
	s.hooks.mu.Unlock()
	if f == nil {
		return Login{}, false, nil
	}
	return f(ctx, registry)
}

// Images is where the engine looks up images; made at the first call when
// the daemon was given none.
func (s *Daemon) Images() *Registry {
	s.hooks.mu.Lock()
	defer s.hooks.mu.Unlock()
	if s.Registry == nil {
		s.Registry = &Registry{}
	}
	return s.Registry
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

// UseFill fills the containers of the apps that GET /v1/apps and GET A
// answer (part 8 reads them from the hosts).
func (s *Daemon) UseFill(fill func(ctx context.Context, list []App) error) {
	s.hooks.mu.Lock()
	defer s.hooks.mu.Unlock()
	s.hooks.fill = fill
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

// fill fills containers when part 8 gave a way; a host that does not
// answer leaves them empty (the list still answers).
func (s *Daemon) fill(ctx context.Context, list []App) {
	s.hooks.mu.Lock()
	f := s.hooks.fill
	s.hooks.mu.Unlock()
	if f != nil {
		ctx, cancel := context.WithTimeout(ctx, fillTimeout)
		defer cancel()
		_ = f(ctx, list)
	}
}

// RemoveVersion records that a version left host, then drops the secret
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
