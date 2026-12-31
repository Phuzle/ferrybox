// Package code is part 12 of Apps: the logins of image registries, and the
// sources that read an app's code (a repo or a folder on this Mac).
package code

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// Service is part 12 in the daemon. Make it with New.
type Service struct {
	Apps *apps.Daemon
	// Notify is set by the daemon (cmd/ferrybox/notify.go).
	Notify notify.Poster
	// Unlocked says whether a request from the dashboard comes from a page
	// the password unlocked (webterm's). nil: none is.
	Unlocked func(*http.Request) bool
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	src    *Source
	tokens confirm.Tokens
	quiet  bool // tests: Start starts no loop
	lookMu sync.Mutex
	looks  map[string]*wait // by app; under lookMu
	kick   chan struct{}
}

// New gives the service, and gives d's engine the image logins and the code:
// before the engine starts, for it goes on at once with what a restart cut
// off. tool finds a program (git, gh, ssh); nil looks on the PATH.
func New(d *apps.Daemon, tool func(name string) (string, error)) *Service {
	if tool == nil {
		tool = exec.LookPath
	}
	s := &Service{Apps: d, src: &Source{git: &git{tool: tool}}, looks: map[string]*wait{}, kick: make(chan struct{}, 1)}
	d.UseLogins(s.Login)
	d.AddSource(s.src)
	return s
}

// UseApp gives the sources ferrybox's own GitHub App, before Start.
func (s *Service) UseApp(a App) { s.src.app = a }

// Name is the service's name in the daemon's log.
func (s *Service) Name() string { return "apps-code" }

// Start clears what a killed ferrybox left, and starts the looks at the
// logins' end dates and for new commits.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	s.src.git.tmp = filepath.Join(h.Workspace().Dir, "tmp", "apps-code")
	s.src.git.sweep()
	if s.quiet {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			if err := s.tellEnds(ctx); err != nil && ctx.Err() == nil {
				h.Logger().Warn("apps: image logins", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Hour):
			}
		}
	})
	wg.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.kick:
			case <-time.After(lookEvery):
			}
			if err := s.Look(ctx); err != nil && ctx.Err() == nil {
				h.Logger().Warn("apps: look for new commits", "error", err)
			}
		}
	})
	return func(context.Context) error {
		cancel()
		wg.Wait()
		return nil
	}, nil
}

// Routes are on HTTP, behind the dashboard session; none gives a secret.
func (s *Service) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/apps/registry-logins", Handler: http.HandlerFunc(s.listLogins)},
		{Pattern: "POST /v1/apps/registry-logins", Handler: http.HandlerFunc(s.addLogin)},
		{Pattern: "DELETE /v1/apps/registry-logins/{id}", Handler: http.HandlerFunc(s.removeLogin)},
		{Pattern: "GET /v1/apps/code/gh/repos", Handler: http.HandlerFunc(s.listGHRepos)},
		{Pattern: "POST /v1/apps/code/check", Handler: http.HandlerFunc(s.checkCode)},
		{Pattern: "PUT /v1/apps/{app}/source", Handler: http.HandlerFunc(s.setSource)},
		{Pattern: "GET /v1/apps/{app}/environments/{env}/source", Handler: http.HandlerFunc(s.getSeen)},
		{Pattern: "PATCH /v1/apps/{app}/environments/{env}", Handler: http.HandlerFunc(s.setUpdates)},
	}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// store is the apps record; it answers 503 while there is none.
func (s *Service) store(w http.ResponseWriter) *apps.Store {
	st := s.Apps.Store()
	if st == nil {
		apps.WriteError(w, http.StatusServiceUnavailable, "starting", "ferrybox is still starting: try again")
	}
	return st
}

// unlocked answers 423 unless r comes from an unlocked page or the socket.
func (s *Service) unlocked(w http.ResponseWriter, r *http.Request, why string) bool {
	if !api.ViaHTTP(r.Context()) || s.Unlocked != nil && s.Unlocked(r) {
		return true
	}
	apps.WriteError(w, http.StatusLocked, "locked", why)
	return false
}

// confirmed takes the request's one-use token for target, or answers 409 with
// one and with what it would do.
func (s *Service) confirmed(w http.ResponseWriter, r *http.Request, target, what string) bool {
	tok := r.URL.Query().Get("confirm")
	if tok != "" {
		if ok, err := s.tokens.Take(s.now(), tok, target); ok && err == nil {
			return true
		}
		apps.WriteError(w, http.StatusConflict, "confirm_stale", "That token is not for this, or it is used or old: ask again.")
		return false
	}
	t, exp := s.tokens.Issue(s.now(), target)
	apps.WriteJSON(w, http.StatusConflict, apps.ErrorAnswer{Error: what, Code: "confirm_needed", Confirm: t, Expires: &exp})
	return false
}

// readBody reads a request's JSON. The error never repeats what was sent: it
// may be a token.
func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		apps.WriteError(w, http.StatusBadRequest, "bad_request", "the request makes no sense")
		return false
	}
	return true
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		return 0, fmt.Errorf("%w: %q", apps.ErrNotFound, r.PathValue("id"))
	}
	return id, nil
}
