package templates

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

// Service is part 6 in the daemon: its routes, with the store of the apps
// daemon (part 3) and saved templates in <workspace>/templates.
type Service struct {
	Apps *apps.Daemon
	Handlers
}

// Name is the service's name in the daemon's log.
func (s *Service) Name() string { return "apps-templates" }

// Start sets the folder of saved templates and the store.
func (s *Service) Start(_ context.Context, h daemon.Host) (func(context.Context) error, error) {
	s.Handlers = *NewHandlers(h.Workspace().Dir, nil)
	s.Handlers.Store = func() Store {
		if st := s.Apps.Store(); st != nil {
			return st
		}
		return nil
	}
	s.Apps.AddSource(s.Handlers.Source) // new apps from templates (part 4)
	return nil, nil
}

// Routes are on HTTP, behind the dashboard session; none gives a secret.
func (s *Service) Routes() []api.Route {
	return []api.Route{
		{Pattern: Patterns[0], Handler: http.HandlerFunc(s.list)},
		{Pattern: Patterns[1], Handler: http.HandlerFunc(s.get)},
		{Pattern: Patterns[2], Handler: http.HandlerFunc(s.save)},
	}
}

// Handlers are part 6's routes (apps-api sections 1 and 10).
type Handlers struct {
	Source Source
	// Dir is the workspace's folder of saved templates.
	Dir string
	// Store gives the apps store, or nil before it is open (then saving
	// answers 503).
	Store func() Store
}

// NewHandlers gives the routes for a workspace: saved templates live in
// <workspace>/templates.
func NewHandlers(workspace string, st Store) *Handlers {
	dir := filepath.Join(workspace, "templates")
	return &Handlers{Dir: dir, Store: func() Store { return st }, Source: Source{Saved: func() ([]Template, error) { return LoadDir(dir) }}}
}

// Patterns are the route patterns, for apps.CheckRoutes.
var Patterns = []string{
	"GET /v1/apps/templates",
	"GET /v1/apps/templates/{name}",
	"POST /v1/apps/{app}/environments/{env}/save-template",
}

// Register mounts the routes.
func (r *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc(Patterns[0], r.list)
	mux.HandleFunc(Patterns[1], r.get)
	mux.HandleFunc(Patterns[2], r.save)
}

func (r *Handlers) list(w http.ResponseWriter, _ *http.Request) {
	list, err := r.Source.List()
	var broken *BrokenError
	if errors.As(err, &broken) {
		answer(w, http.StatusOK, map[string]any{"templates": list, "broken": broken.Broken})
		return
	}
	if err != nil {
		answerError(w, http.StatusInternalServerError, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"templates": list})
}

func (r *Handlers) get(w http.ResponseWriter, req *http.Request) {
	t, err := r.Source.Find(req.PathValue("name"))
	if err != nil {
		answerError(w, status(err), err)
		return
	}
	answer(w, http.StatusOK, t)
}

// save never takes a secret value: see FromVersion.
func (r *Handlers) save(w http.ResponseWriter, req *http.Request) {
	st := r.Store()
	if st == nil {
		answerError(w, http.StatusServiceUnavailable, errors.New("the apps store is not open yet"))
		return
	}
	var body SaveRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, req.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		answerError(w, http.StatusBadRequest, err)
		return
	}
	// The secrets ferrybox made up for the app, from its template: only
	// those are made up anew in the saved one.
	if as, ok := st.(interface {
		App(context.Context, string) (apps.App, error)
	}); ok {
		if a, err := as.App(req.Context(), req.PathValue("app")); err == nil && a.Source.Kind == apps.SourceTemplate {
			if from, err := r.Source.Find(a.Source.Template); err == nil {
				for _, q := range from.Questions {
					if q.MadeUp {
						body.madeUp = append(body.madeUp, q.Name)
					}
				}
			}
		}
	}
	t, err := Save(req.Context(), st, r.Dir, req.PathValue("app"), req.PathValue("env"), body)
	if errors.As(err, new(TakenError)) {
		answer(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": "name_taken"})
		return
	}
	if err != nil {
		answerError(w, status(err), err)
		return
	}
	if body.Preview {
		answer(w, http.StatusOK, t)
		return
	}
	answer(w, http.StatusCreated, t.Summary())
}

// status: not found is 404; any other refusal is the request's (400).
func status(err error) int {
	if errors.Is(err, ErrNotFound) {
		return http.StatusNotFound
	}
	return http.StatusBadRequest
}

func answer(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(apps.Lists(v)) // [] for nil lists, as every Apps answer
}

func answerError(w http.ResponseWriter, code int, err error) {
	word := map[int]string{http.StatusNotFound: "not_found", http.StatusBadRequest: "bad_request", http.StatusServiceUnavailable: "not_ready"}[code]
	apps.WriteError(w, code, word, err.Error())
}
