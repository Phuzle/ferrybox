package pull

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

// Routes implements daemon.Router. What is pulled, and from where, is
// changed on the socket only: with "this machine" as a connection it says
// which of the user's own files are read. The dashboard can look, run and
// cancel.
//
//	GET    /v1/sync/connections               where backups are pulled from
//	POST   /v1/sync/connections               {"name", "host"}; socket only
//	DELETE /v1/sync/connections/{name}        socket only
//	GET    /v1/sync/pulls                     the pulled apps, jobs and last runs
//	PUT    /v1/sync/pulls/{tenant}            {"connection", "runtime", "target", "node"}; socket only
//	DELETE /v1/sync/pulls/{tenant}            stop pulling it (its backups stay); socket only
//	PUT    …/{tenant}/jobs/{job}              {"sources", "maxBytes"}; socket only
//	DELETE …/{tenant}/jobs/{job}              its backups stay; socket only
//	POST   …/{tenant}/check                   CheckResult; socket only
//	POST   …/{tenant}/jobs/{job}/run          202 with the Run
//	GET    /v1/sync/runs                      ?tenant=&job=&before=&limit=, newest first
//	GET    /v1/sync/runs/{id}                 one
//	GET    /v1/sync/runs/{id}/log             ?since=<line id>
//	POST   /v1/sync/runs/{id}/cancel          answers when it has ended
//	GET    /v1/sync/schedules                 every Schedule
//	PUT    /v1/sync/schedules/{tenant}/{job}  Timing; answers the Schedule
//	DELETE /v1/sync/schedules/{tenant}/{job}
//	POST   …/schedules/{tenant}/{job}/pause, …/resume
//
// Drafts of all of these for a job to come, made in the browser and
// approved on the socket, are in draft_routes.go.
//
// A schedule only decides when a job that is set up runs, as Run now does,
// so the dashboard can change it.
func (p *Puller) Routes() []api.Route {
	const app = "/v1/sync/pulls/{tenant}"
	const schedule = "/v1/sync/schedules/{tenant}/{job}"
	route := func(pattern string, socketOnly bool, h func(*pullStore, *http.Request) (int, any, error)) api.Route {
		return api.Route{Pattern: pattern, SocketOnly: socketOnly, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			st, err := p.store()
			if err == nil {
				var status int
				var body any
				if status, body, err = h(st, r); err == nil {
					api.WriteJSON(w, status, body)
					return
				}
			}
			p.fail(w, err)
		})}
	}
	ok := func(err error) (int, any, error) { return http.StatusOK, struct{}{}, err }
	return append(p.draftRoutes(route), []api.Route{
		route("GET /v1/sync/connections", false, func(st *pullStore, r *http.Request) (int, any, error) {
			list, err := st.Connections(r.Context())
			return http.StatusOK, map[string]any{"connections": list}, err
		}),
		route("POST /v1/sync/connections", true, func(st *pullStore, r *http.Request) (int, any, error) {
			var in struct{ Name, Host string }
			if err := decode(r, &in); err != nil {
				return 0, nil, err
			}
			return ok(st.AddConnection(r.Context(), in.Name, in.Host))
		}),
		route("DELETE /v1/sync/connections/{name}", true, func(st *pullStore, r *http.Request) (int, any, error) {
			return ok(st.RemoveConnection(r.Context(), r.PathValue("name")))
		}),
		route("GET /v1/sync/pulls", false, func(st *pullStore, r *http.Request) (int, any, error) {
			list, err := st.Apps(r.Context())
			if err != nil {
				return 0, nil, err
			}
			plans, err := p.Schedules(r.Context())
			byJob := map[string]*Schedule{}
			for i := range plans {
				byJob[plans[i].Tenant+"/"+plans[i].Job] = &plans[i]
			}
			for i := range list {
				for k := range list[i].Jobs {
					list[i].Jobs[k].Schedule = byJob[list[i].Tenant+"/"+list[i].Jobs[k].Job]
					if run := list[i].Jobs[k].LastRun; run != nil {
						p.live(run)
					}
				}
			}
			return http.StatusOK, map[string]any{"apps": list}, err
		}),
		route("PUT "+app, true, func(st *pullStore, r *http.Request) (int, any, error) {
			var in struct{ Connection, Runtime, Target, Node string }
			if err := decode(r, &in); err != nil {
				return 0, nil, err
			}
			a := App{Tenant: r.PathValue("tenant"), Connection: in.Connection, Runtime: in.Runtime, Target: in.Target, Node: in.Node}
			if err := checkApp(a); err != nil {
				return 0, nil, err
			}
			if list, err := st.Connections(r.Context()); err != nil {
				return 0, nil, err
			} else if !hasConnection(list, a.Connection) {
				return 0, nil, invalid("there is no connection named %q", a.Connection)
			}
			if err := p.addTenant(r.Context(), a.Tenant); err != nil {
				return 0, nil, err
			}
			return ok(st.SetApp(r.Context(), a))
		}),
		route("DELETE "+app, true, func(st *pullStore, r *http.Request) (int, any, error) {
			return ok(st.RemoveApp(r.Context(), r.PathValue("tenant")))
		}),
		route("PUT "+app+"/jobs/{job}", true, func(st *pullStore, r *http.Request) (int, any, error) {
			var in struct {
				Sources  []Source
				MaxBytes int64
			}
			if err := decode(r, &in); err != nil {
				return 0, nil, err
			}
			return ok(st.SetJob(r.Context(), r.PathValue("tenant"), Job{Job: r.PathValue("job"), Sources: in.Sources, MaxBytes: in.MaxBytes}))
		}),
		route("DELETE "+app+"/jobs/{job}", true, func(st *pullStore, r *http.Request) (int, any, error) {
			return ok(st.RemoveJob(r.Context(), r.PathValue("tenant"), r.PathValue("job")))
		}),
		route("POST "+app+"/check", true, func(_ *pullStore, r *http.Request) (int, any, error) {
			res, err := p.Check(r.Context(), r.PathValue("tenant"))
			return http.StatusOK, res, err
		}),
		route("POST "+app+"/jobs/{job}/run", false, func(_ *pullStore, r *http.Request) (int, any, error) {
			run, err := p.StartRun(r.Context(), r.PathValue("tenant"), r.PathValue("job"), TriggerManual, 1)
			return http.StatusAccepted, run, err
		}),
		route("GET /v1/sync/runs", false, func(st *pullStore, r *http.Request) (int, any, error) {
			before, err := number(r, "before", 0, 1<<62)
			if err != nil {
				return 0, nil, err
			}
			limit, err := number(r, "limit", 50, 500)
			if err != nil {
				return 0, nil, err
			}
			list, err := st.Runs(r.Context(), r.URL.Query().Get("tenant"), r.URL.Query().Get("job"), before, int(limit))
			for i := range list {
				p.live(&list[i])
			}
			return http.StatusOK, map[string]any{"runs": list}, err
		}),
		route("GET /v1/sync/runs/{id}", false, func(st *pullStore, r *http.Request) (int, any, error) {
			run, err := runOf(st, r)
			p.live(&run)
			return http.StatusOK, run, err
		}),
		route("GET /v1/sync/runs/{id}/log", false, func(st *pullStore, r *http.Request) (int, any, error) {
			// The state first: a run seen as ended has all its lines.
			run, err := runOf(st, r)
			if err != nil {
				return 0, nil, err
			}
			p.live(&run)
			since, err := number(r, "since", 0, 1<<62)
			if err != nil {
				return 0, nil, err
			}
			lines, err := st.Log(r.Context(), run.ID, since)
			return http.StatusOK, map[string]any{"run": run, "lines": lines}, err
		}),
		route("POST /v1/sync/runs/{id}/cancel", false, func(st *pullStore, r *http.Request) (int, any, error) {
			run, err := runOf(st, r)
			if err != nil {
				return 0, nil, err
			}
			if err := p.Cancel(r.Context(), run.ID); err != nil {
				return 0, nil, err
			}
			run, err = runOf(st, r)
			return http.StatusOK, run, err
		}),
		route("GET /v1/sync/schedules", false, func(_ *pullStore, r *http.Request) (int, any, error) {
			list, err := p.Schedules(r.Context())
			return http.StatusOK, map[string]any{"schedules": list}, err
		}),
		route("PUT "+schedule, false, func(_ *pullStore, r *http.Request) (int, any, error) {
			var t Timing
			if err := decode(r, &t); err != nil {
				return 0, nil, err
			}
			s, err := p.SetSchedule(r.Context(), r.PathValue("tenant"), r.PathValue("job"), t)
			return http.StatusOK, s, err
		}),
		route("DELETE "+schedule, false, func(st *pullStore, r *http.Request) (int, any, error) {
			err := st.RemoveSchedule(r.Context(), r.PathValue("tenant"), r.PathValue("job"))
			if err == nil {
				p.emitSchedules()
			}
			return ok(err)
		}),
		route("POST "+schedule+"/pause", false, func(_ *pullStore, r *http.Request) (int, any, error) {
			s, err := p.Pause(r.Context(), r.PathValue("tenant"), r.PathValue("job"), true)
			return http.StatusOK, s, err
		}),
		route("POST "+schedule+"/resume", false, func(_ *pullStore, r *http.Request) (int, any, error) {
			s, err := p.Pause(r.Context(), r.PathValue("tenant"), r.PathValue("job"), false)
			return http.StatusOK, s, err
		}),
	}...)
}

func hasConnection(list []Connection, name string) bool {
	for _, c := range list {
		if c.Name == name {
			return true
		}
	}
	return false
}

func runOf(st *pullStore, r *http.Request) (Run, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return Run{}, ErrUnknown
	}
	return st.Run(r.Context(), id)
}

func number(r *http.Request, name string, def, max int64) (int64, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 || n > max {
		return 0, invalid("%s is a number up to %d", name, max)
	}
	return n, nil
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 256<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return invalid("the body is not the JSON this route takes")
	}
	return nil
}

func (p *Puller) fail(w http.ResponseWriter, err error) {
	out := func(status int, code string) {
		api.WriteJSON(w, status, map[string]string{"error": err.Error(), "code": code})
	}
	var inv invalidError
	switch {
	case errors.As(err, &inv):
		out(http.StatusBadRequest, "bad_request")
	case errors.Is(err, ErrUnknown), errors.Is(err, store.ErrTenantUnknown):
		out(http.StatusNotFound, "not_found")
	case errors.Is(err, ErrRunning):
		out(http.StatusConflict, "running")
	case errors.Is(err, ErrInUse):
		out(http.StatusConflict, "in_use")
	case errors.Is(err, errDraftsFull):
		out(http.StatusTooManyRequests, "too_many")
	case errors.As(err, new(conflictError)):
		out(http.StatusConflict, "conflict")
	case errors.Is(err, ErrExists):
		out(http.StatusConflict, "exists")
	case errors.Is(err, errOff), errors.Is(err, errStopping):
		out(http.StatusServiceUnavailable, "unavailable")
	default:
		if p.log != nil {
			p.log.Error("sync: pull API", "err", err)
		}
		out(http.StatusInternalServerError, "internal")
	}
}
