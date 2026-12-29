package templates

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
)

// Routes are part 6's routes (apps-api sections 1 and 10). The apps daemon
// (part 3) mounts them on its mux with Register.
type Routes struct {
	Source Source
	// Dir is the workspace's folder of saved templates.
	Dir string
	// Store is the apps store; nil until the daemon has one (then saving
	// answers 503).
	Store Store
}

// NewRoutes gives the routes for a workspace: saved templates live in
// <workspace>/templates.
func NewRoutes(workspace string, st Store) *Routes {
	dir := filepath.Join(workspace, "templates")
	return &Routes{Dir: dir, Store: st, Source: Source{Saved: func() ([]Template, error) { return LoadDir(dir) }}}
}

// Patterns are the route patterns, for apps.CheckRoutes.
var Patterns = []string{
	"GET /v1/apps/templates",
	"GET /v1/apps/templates/{name}",
	"POST /v1/apps/{app}/environments/{env}/save-template",
}

// Register mounts the routes.
func (r *Routes) Register(mux *http.ServeMux) {
	mux.HandleFunc(Patterns[0], r.list)
	mux.HandleFunc(Patterns[1], r.get)
	mux.HandleFunc(Patterns[2], r.save)
}

func (r *Routes) list(w http.ResponseWriter, _ *http.Request) {
	list, err := r.Source.List()
	if err != nil {
		answerError(w, http.StatusInternalServerError, err)
		return
	}
	answer(w, http.StatusOK, map[string]any{"templates": list})
}

func (r *Routes) get(w http.ResponseWriter, req *http.Request) {
	t, err := r.Source.Find(req.PathValue("name"))
	if err != nil {
		answerError(w, status(err), err)
		return
	}
	answer(w, http.StatusOK, t)
}

// save never takes a secret value: see FromVersion.
func (r *Routes) save(w http.ResponseWriter, req *http.Request) {
	if r.Store == nil {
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
	t, err := Save(req.Context(), r.Store, r.Dir, req.PathValue("app"), req.PathValue("env"), body)
	if err != nil {
		answerError(w, status(err), err)
		return
	}
	answer(w, http.StatusCreated, t.Summary())
}

// status: not found is 404; any other refusal is the request's (400).
// Once the store is merged, its ErrNotFound joins ErrNotFound here.
func status(err error) int {
	if errors.Is(err, ErrNotFound) {
		return http.StatusNotFound
	}
	return http.StatusBadRequest
}

func answer(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func answerError(w http.ResponseWriter, code int, err error) {
	answer(w, code, map[string]string{"error": err.Error()})
}
