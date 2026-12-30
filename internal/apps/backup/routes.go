package backup

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/confirm"
)

// Data is a data service of an app's environment, as the routes need it.
type Data struct {
	// Scope is whose restores these are: "app:<environment id>".
	Scope string
	// Env is the environment's id.
	Env     int64
	Service string
	Target  Target
}

// Resolver finds what a route names. Part 4's store answers it (wired once
// T-113 is in): the environment's data services, from the current version,
// with their containers (apps.DataContainer) and host.
type Resolver interface {
	// Data gives a data service; ErrNotFound if there is none.
	Data(ctx context.Context, app, env, service string) (Data, error)
	// DataServices gives all of an environment's data services.
	DataServices(ctx context.Context, app, env string) ([]Data, error)
	// Snapshot opens the dump of d in one of its Sync snapshots (tag).
	Snapshot(ctx context.Context, d Data, tag string) (Opener, error)
}

// Routes are part 9's restore routes under /v1/apps/ (apps-api sections 1
// and 10). All are HTTP routes; the ones that change what is in use need a
// confirm token.
type Routes struct {
	M *Manager
	R Resolver
	// TempDir is a private folder for dumps while they load (fill-from).
	TempDir string
}

const prefix = "/v1/apps/{app}/environments/{env}"

// Patterns are the routes, for apps.CheckRoutes.
var Patterns = []string{
	"POST " + prefix + "/databases/{service}/restore",
	"GET " + prefix + "/databases/{service}/restore",
	"GET " + prefix + "/databases/{service}/restore/{id}",
	"DELETE " + prefix + "/databases/{service}/restore/{id}",
	"POST " + prefix + "/databases/{service}/restore/{id}/swap",
	"POST " + prefix + "/databases/{service}/restore/{id}/back",
	"POST " + prefix + "/databases/{service}/restore/{id}/remove-old",
	"POST " + prefix + "/fill-from/{from}",
	// A swap whose end is not known, on a host that does not answer: the
	// user says how it ended (a yes, as every step).
	"POST " + prefix + "/databases/{service}/restore/{id}/took-place",
	"POST " + prefix + "/databases/{service}/restore/{id}/did-not-take-place",
}

// handlers are Patterns' handlers, in their order.
func (rt *Routes) handlers() []http.HandlerFunc {
	return []http.HandlerFunc{rt.begin, rt.list, rt.get, rt.throwAway, rt.swap, rt.back, rt.removeOld, rt.fill, rt.tookPlace, rt.didNot}
}

// Register adds the routes to mux.
func (rt *Routes) Register(mux *http.ServeMux) {
	for i, h := range rt.handlers() {
		mux.HandleFunc(Patterns[i], h)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(apps.Lists(v)) // [] for nil lists, as every Apps answer
}

// fail answers an error as {"code": a machine word, "error": a sentence for
// people}: 409 confirm_needed (with the token and the plan), 409 deploying
// (the host is busy), 409 confirm_stale, 409 wrong_state, 400 refused, 404 not_found, else 500
// failed.
func fail(w http.ResponseWriter, err error) {
	var need *ConfirmNeeded
	switch {
	case errors.As(err, &need):
		body := map[string]any{"code": "confirm_needed", "error": "This needs a yes: read the plan and send the request again with the confirm token.",
			"confirm": need.Token, "expires": need.Expires, "plan": need.Plan, "warning": need.Warning}
		if need.Plan != nil && len(need.Plan.Warnings) > 0 {
			body["warnings"] = need.Plan.Warnings // the screens show them before the yes
		}
		writeJSON(w, http.StatusConflict, body)
	case errors.Is(err, ErrBusy):
		writeErr(w, http.StatusConflict, "deploying", err)
	case errors.Is(err, confirm.ErrStale):
		writeErr(w, http.StatusConflict, "confirm_stale", err)
	case errors.Is(err, ErrState):
		writeErr(w, http.StatusConflict, "wrong_state", err)
	case errors.Is(err, ErrRefused):
		writeErr(w, http.StatusBadRequest, "refused", err)
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, "not_found", err)
	default:
		writeErr(w, http.StatusInternalServerError, "failed", err)
	}
}

// ErrorBody is an error answer.
type ErrorBody struct {
	Code  string `json:"code"`
	Error string `json:"error"`
}

func writeErr(w http.ResponseWriter, status int, code string, err error) {
	writeJSON(w, status, ErrorBody{Code: code, Error: sentence(err.Error())})
}

// sentence starts msg with a capital and ends it with a full stop.
func sentence(msg string) string {
	if msg == "" {
		return "Something went wrong."
	}
	if c := msg[0]; c >= 'a' && c <= 'z' {
		msg = string(c-32) + msg[1:]
	}
	if !strings.HasSuffix(msg, ".") && !strings.HasSuffix(msg, "?") && !strings.HasSuffix(msg, "!") {
		msg += "."
	}
	return msg
}

func (rt *Routes) data(r *http.Request) (Data, error) {
	return rt.R.Data(r.Context(), r.PathValue("app"), r.PathValue("env"), r.PathValue("service"))
}

// restore gives the restore in the path, if it is this data service's.
func (rt *Routes) restore(r *http.Request) (Restore, error) {
	d, err := rt.data(r)
	if err != nil {
		return Restore{}, err
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return Restore{}, ErrNotFound
	}
	res, err := rt.M.Get(r.Context(), id)
	if err == nil && (res.Scope != d.Scope || res.Service != d.Service) {
		err = ErrNotFound
	}
	return res, err
}

func (rt *Routes) begin(w http.ResponseWriter, r *http.Request) {
	d, err := rt.data(r)
	if err != nil {
		fail(w, err)
		return
	}
	tag := r.URL.Query().Get("snapshot")
	if tag == "" {
		fail(w, refuse("name the snapshot to load"))
		return
	}
	open, err := rt.R.Snapshot(r.Context(), d, tag)
	if err != nil {
		fail(w, err)
		return
	}
	res, err := rt.M.Begin(r.Context(), d.Scope, d.Service, tag, d.Target, open, r.URL.Query().Get("confirm"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (rt *Routes) list(w http.ResponseWriter, r *http.Request) {
	d, err := rt.data(r)
	if err != nil {
		fail(w, err)
		return
	}
	all, err := rt.M.List(r.Context(), d.Scope)
	if err != nil {
		fail(w, err)
		return
	}
	out := []Restore{}
	for _, res := range all {
		if res.Service == d.Service {
			out = append(out, res)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"restores": out})
}

func (rt *Routes) get(w http.ResponseWriter, r *http.Request) {
	res, err := rt.restore(r)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// act runs one step on the restore in the path.
func (rt *Routes) act(w http.ResponseWriter, r *http.Request, f func(ctx context.Context, id int64, token string) (Restore, error)) {
	res, err := rt.restore(r)
	if err == nil {
		res, err = f(r.Context(), res.ID, r.URL.Query().Get("confirm"))
	}
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (rt *Routes) throwAway(w http.ResponseWriter, r *http.Request) {
	rt.act(w, r, rt.M.ThrowAway)
}
func (rt *Routes) swap(w http.ResponseWriter, r *http.Request)      { rt.act(w, r, rt.M.Swap) }
func (rt *Routes) back(w http.ResponseWriter, r *http.Request)      { rt.act(w, r, rt.M.Back) }
func (rt *Routes) removeOld(w http.ResponseWriter, r *http.Request) { rt.act(w, r, rt.M.RemoveOld) }
func (rt *Routes) tookPlace(w http.ResponseWriter, r *http.Request) {
	rt.act(w, r, func(ctx context.Context, id int64, token string) (Restore, error) {
		return rt.M.Decide(ctx, id, true, token)
	})
}
func (rt *Routes) didNot(w http.ResponseWriter, r *http.Request) {
	rt.act(w, r, func(ctx context.Context, id int64, token string) (Restore, error) {
		return rt.M.Decide(ctx, id, false, token)
	})
}

// fill fills one data service of the environment from the same service of
// environment {from}. ?service= names it; it may be left out when there is
// only one.
func (rt *Routes) fill(w http.ResponseWriter, r *http.Request) {
	ctx, app, env, from := r.Context(), r.PathValue("app"), r.PathValue("env"), r.PathValue("from")
	service := r.URL.Query().Get("service")
	if service == "" {
		all, err := rt.R.DataServices(ctx, app, env)
		if err != nil {
			fail(w, err)
			return
		}
		if len(all) != 1 {
			fail(w, refuse("the environment has %d data services: name one with ?service=", len(all)))
			return
		}
		service = all[0].Service
	}
	to, err := rt.R.Data(ctx, app, env, service)
	if err != nil {
		fail(w, err)
		return
	}
	src, err := rt.R.Data(ctx, app, from, service)
	if err != nil {
		fail(w, err)
		return
	}
	res, err := rt.M.FillFrom(ctx, to.Scope, to.Service, "from "+from, src.Target, to.Target, rt.TempDir, r.URL.Query().Get("confirm"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}
