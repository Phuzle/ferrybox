package apps

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// Daemon is Apps in the daemon: it opens the Store and serves the routes
// that read. The engine (part 4) adds its routes and work here; other parts
// are services of their own that get the Store from Store().
type Daemon struct {
	// Notify and Changes are set by the daemon (cmd/ferrybox/notify.go).
	Notify  notify.Poster
	Changes notify.Changer
	// OpenSecrets opens the secret store for the workspace; nil is
	// keys.OpenStore.
	OpenSecrets func(dir string) (store.Store, error)
	// Remote is the ssh for hosts; nil is the system ssh with BatchMode
	// (part 4's engine and HostLinks).
	Remote *keys.Remote
	// Links gives the login on a host; nil is ssh (SSHHost over Remote).
	// The engine runs its scripts through it too (LinkRunner). Tests give
	// appstest hosts.
	Links func(host string) HostLink
	// Registry is where images are looked up and pinned; nil is the
	// registries themselves.
	Registry *Registry
	// Unlocked says whether a request from the dashboard comes from a page
	// the password unlocked (webterm's); routes that take secret values
	// answer 423 otherwise. nil: none is.
	Unlocked func(*http.Request) bool

	envLocks EnvLocks

	store  *Store
	engine *Engine
	tokens confirm.Tokens
	hooks  hooks
	looks  Looks
}

// Name is the service's name in the daemon's log.
func (s *Daemon) Name() string { return "apps" }

// Start opens the store and starts the engine, which first reads every
// deployment that did not end.
func (s *Daemon) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	open := s.OpenSecrets
	if open == nil {
		open = keys.OpenStore
	}
	sec, err := open(h.Workspace().Dir)
	if err != nil {
		return nil, fmt.Errorf("apps: secret store: %w", err)
	}
	s.store = &Store{DB: h.DB().DB, Secrets: sec}
	return s.startEngine(ctx)
}

// Store is the apps record; nil before Start.
func (s *Daemon) Store() *Store { return s.store }

// Changed tells open dashboards that kind (a Change* constant) id changed.
func (s *Daemon) Changed(kind string, id int64) {
	if kind == ChangeApps {
		// A deployment ended, a stop, a start, a restart: other containers.
		s.looks.Stale()
	}
	s.tell(kind, id)
}

func (s *Daemon) tell(kind string, id int64) {
	if s.Changes != nil {
		s.Changes.Changed(notify.Change{Kind: kind, ID: id})
	}
}

// Lists in answers.
type (
	AppList struct {
		Apps []App `json:"apps"`
	}
	VersionList struct {
		Versions []Version `json:"versions"`
	}
	DeploymentList struct {
		Deployments []Deployment `json:"deployments"`
	}
)

// Routes are those that only read. All are on HTTP (behind the dashboard
// session); none gives a secret value.
func (s *Daemon) Routes() []api.Route {
	return append([]api.Route{
		{Pattern: "GET /v1/apps", Handler: http.HandlerFunc(s.listApps)},
		{Pattern: "GET /v1/apps/{app}", Handler: http.HandlerFunc(s.getApp)},
		{Pattern: "GET /v1/apps/{app}/environments/{env}/versions", Handler: http.HandlerFunc(s.listVersions)},
		{Pattern: "GET /v1/apps/{app}/environments/{env}/versions/{n}", Handler: http.HandlerFunc(s.getVersion)},
		{Pattern: "GET /v1/apps/deployments", Handler: http.HandlerFunc(s.listDeployments)},
		{Pattern: "GET /v1/apps/deployments/{id}", Handler: http.HandlerFunc(s.getDeployment)},
	}, s.engineRoutes()...)
}

// writeErr answers err: 404 for ErrNotFound, 400 for a bad name or number,
// else 500.
func writeErr(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, ErrBadName):
		code = http.StatusBadRequest
	}
	WriteError(w, code, map[int]string{404: "not_found", 400: "bad_name"}[code], err.Error())
}

func badRequest(w http.ResponseWriter, msg string) {
	WriteError(w, http.StatusBadRequest, "bad_request", msg)
}

func (s *Daemon) listApps(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.Apps(r.Context(), r.URL.Query().Get("host"))
	if err != nil {
		writeErr(w, err)
		return
	}
	s.looks.Fill(list)
	WriteJSON(w, http.StatusOK, AppList{list})
}

func (s *Daemon) getApp(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.App(r.Context(), r.PathValue("app"))
	if err != nil {
		writeErr(w, err)
		return
	}
	list := []App{a}
	s.looks.Fill(list)
	WriteJSON(w, http.StatusOK, list[0])
}

func (s *Daemon) environment(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := s.store.EnvironmentID(r.Context(), r.PathValue("app"), r.PathValue("env"))
	if err != nil {
		writeErr(w, err)
		return 0, false
	}
	return id, true
}

func (s *Daemon) listVersions(w http.ResponseWriter, r *http.Request) {
	env, ok := s.environment(w, r)
	if !ok {
		return
	}
	list, err := s.store.Versions(r.Context(), env)
	if err != nil {
		writeErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, VersionList{list})
}

func (s *Daemon) getVersion(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 {
		badRequest(w, "a version is a number from 1")
		return
	}
	env, ok := s.environment(w, r)
	if !ok {
		return
	}
	v, err := s.store.Version(r.Context(), env, n)
	if err != nil {
		writeErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, v)
}

func (s *Daemon) listDeployments(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := DeploymentFilter{App: q.Get("app"), Environment: q.Get("env")}
	if l := q.Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 || n > MaxLimit {
			badRequest(w, fmt.Sprintf("limit must be 1 to %d", MaxLimit))
			return
		}
		f.Limit = n
	}
	list, err := s.store.Deployments(r.Context(), f)
	if err != nil {
		writeErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, DeploymentList{list})
}

func (s *Daemon) getDeployment(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		badRequest(w, "a deployment is a number from 1")
		return
	}
	d, err := s.store.Deployment(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, d)
}
