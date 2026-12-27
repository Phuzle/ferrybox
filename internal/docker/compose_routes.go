package docker

import (
	"net/http"
	"os"

	"github.com/Phuzle/ferrybox/internal/api"
)

// Routes implements daemon.Router: on the socket and, behind the dashboard's
// session, on HTTP.
//
//	GET    /v1/docker/compose                          ComposeList
//	POST   /v1/docker/compose/check                    ComposeRequest: ComposePlan. It makes nothing
//	POST   /v1/docker/compose/up?confirm=              ComposeRequest: 202 with a ComposeJob, or 409
//	                                                   "confirm_stale" when it is not what was checked
//	GET    /v1/docker/compose/projects/{name}          ComposeProject; ?show=1 with every value
//	POST   /v1/docker/compose/projects/{name}/update   202 with a ComposeJob; also …/start
//	DELETE /v1/docker/compose/projects/{name}          ?volume=: 409 with a ConfirmComposeRemove, then
//	                                                   with ?confirm= too 202 with a ComposeJob
//	GET    /v1/docker/compose/jobs/{id}                ComposeJob
//	POST   /v1/docker/compose/jobs/{id}/cancel         ComposeJob
//
// Errors are a Refusal; "no_compose" is that docker compose is missing here.
func (x *Compose) Routes() []api.Route {
	on := func(pattern string, code int, h func(r *http.Request, w http.ResponseWriter) (any, error)) api.Route {
		return api.Route{Pattern: pattern, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			v, err := h(r, w)
			if err != nil {
				x.Control.answer(w, err)
				return
			}
			if ask, ok := v.(*ConfirmComposeRemove); ok {
				api.WriteJSON(w, http.StatusConflict, ask)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			api.WriteJSON(w, code, v)
		})}
	}
	// open: the password was typed, or it comes from the command line.
	open := func(r *http.Request) bool {
		return !api.ViaHTTP(r.Context()) || x.Control.Unlocked != nil && x.Control.Unlocked(r)
	}
	again := func(kind string) api.Route {
		return on("POST /v1/docker/compose/projects/{name}/"+kind, http.StatusAccepted, func(r *http.Request, _ http.ResponseWriter) (any, error) {
			return x.again(r.Context(), r.PathValue("name"), kind, asker(r))
		})
	}
	return []api.Route{
		on("GET /v1/docker/compose", http.StatusOK, func(r *http.Request, _ http.ResponseWriter) (any, error) {
			return x.list(r.Context()), nil
		}),
		on("POST /v1/docker/compose/check", http.StatusOK, func(r *http.Request, w http.ResponseWriter) (any, error) {
			var q ComposeRequest
			if err := readControl(w, r, &q); err != nil {
				return nil, err
			}
			k, err := x.check(r.Context(), q, open(r))
			if err != nil {
				return nil, err
			}
			os.RemoveAll(k.dir)
			if k.plan.OK {
				token, expires := x.tokens.Issue(x.Control.Now(), k.mark)
				k.plan.Confirm, k.plan.Expires = token, &expires
			}
			return k.plan, nil
		}),
		on("POST /v1/docker/compose/up", http.StatusAccepted, func(r *http.Request, w http.ResponseWriter) (any, error) {
			var q ComposeRequest
			if err := readControl(w, r, &q); err != nil {
				return nil, err
			}
			k, err := x.check(r.Context(), q, open(r))
			if err != nil {
				return nil, err
			}
			ok, err := x.tokens.Take(x.Control.Now(), r.URL.Query().Get("confirm"), k.mark)
			switch {
			case k.plan.Locked:
				err = errRunLocked(x.Server)
			case err != nil:
			case !k.plan.OK:
				err = k.whyNot()
			case !ok:
				err = ctlRefuse(http.StatusConflict, "confirm_needed", "Check it first, and send the token of that along (?confirm=).")
			}
			if err != nil {
				os.RemoveAll(k.dir)
				return nil, err
			}
			return x.up(k, asker(r))
		}),
		on("GET /v1/docker/compose/projects/{name}", http.StatusOK, func(r *http.Request, _ http.ResponseWriter) (any, error) {
			show := r.URL.Query().Get("show") == "1"
			if show && !open(r) {
				return nil, ctlRefuse(http.StatusLocked, "locked", "To see passwords and keys, type your dashboard password.")
			}
			return x.project(r.PathValue("name"), show)
		}),
		again(ComposeUpdate), again(ComposeStart),
		on("DELETE /v1/docker/compose/projects/{name}", http.StatusAccepted, func(r *http.Request, _ http.ResponseWriter) (any, error) {
			q := r.URL.Query()
			ask, job, err := x.remove(r.Context(), r.PathValue("name"), q["volume"], q.Get("confirm"), asker(r))
			if err != nil {
				return nil, err
			}
			if ask != nil {
				return ask, nil
			}
			return job, nil
		}),
		on("GET /v1/docker/compose/jobs/{id}", http.StatusOK, func(r *http.Request, _ http.ResponseWriter) (any, error) {
			return x.job(r.PathValue("id"))
		}),
		on("POST /v1/docker/compose/jobs/{id}/cancel", http.StatusOK, func(r *http.Request, _ http.ResponseWriter) (any, error) {
			return x.cancel(r.PathValue("id"))
		}),
	}
}
