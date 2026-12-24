package drill

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

// Routes implements daemon.Router. They are on the socket and, behind the
// session and the origin check, on the dashboard's address: a test changes
// no backup, and what it may read is what ferrybox stores already.
//
//	GET  /v1/sync/tests                    ?tenant=&job=&before=&limit=, newest first
//	POST /v1/sync/tests                    {"tenant", "job", "tag"}; 202 with the Test
//	GET  /v1/sync/tests/{id}               one, with its databases
//	POST /v1/sync/tests/{id}/cancel        answers when it has ended
//	GET  /v1/sync/test-schedules           every App, and the test that runs
//	PUT  /v1/sync/test-schedules/{tenant}  {"often"}; answers the App
func (r *Tester) Routes() []api.Route {
	route := func(pattern string, h func(*http.Request) (int, any, error)) api.Route {
		return api.Route{Pattern: pattern, Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			status, body, err := h(req)
			if err != nil {
				r.fail(w, err)
				return
			}
			api.WriteJSON(w, status, body)
		})}
	}
	one := func(status int, t Test, err error) (int, any, error) {
		return status, map[string]any{"test": t}, err
	}
	return []api.Route{
		route("GET /v1/sync/tests", func(req *http.Request) (int, any, error) {
			before, err := queryNumber(req, "before", 0, 1<<62)
			if err != nil {
				return 0, nil, err
			}
			limit, err := queryNumber(req, "limit", 50, 200)
			if err != nil {
				return 0, nil, err
			}
			list, next, err := r.Tests(req.Context(), req.URL.Query().Get("tenant"), req.URL.Query().Get("job"), before, int(max(limit, 1)))
			return http.StatusOK, map[string]any{"tests": list, "next": next}, err
		}),
		route("POST /v1/sync/tests", func(req *http.Request) (int, any, error) {
			var in struct{ Tenant, Job, Tag string }
			if err := decode(req, &in); err != nil {
				return 0, nil, err
			}
			t, err := r.StartTest(req.Context(), in.Tenant, in.Job, in.Tag, Manual)
			return one(http.StatusAccepted, t, err)
		}),
		route("GET /v1/sync/tests/{id}", func(req *http.Request) (int, any, error) {
			id, err := pathID(req)
			if err != nil {
				return 0, nil, err
			}
			t, err := r.Test(req.Context(), id)
			return one(http.StatusOK, t, err)
		}),
		route("POST /v1/sync/tests/{id}/cancel", func(req *http.Request) (int, any, error) {
			id, err := pathID(req)
			if err != nil {
				return 0, nil, err
			}
			if _, err := r.Test(req.Context(), id); err != nil {
				return 0, nil, err
			}
			if err := r.Cancel(req.Context(), id); err != nil {
				return 0, nil, err
			}
			t, err := r.Test(req.Context(), id)
			return one(http.StatusOK, t, err)
		}),
		route("GET /v1/sync/test-schedules", func(req *http.Request) (int, any, error) {
			apps, err := r.Apps(req.Context())
			run := r.Running()
			if run != nil {
				*run = run.brief()
			}
			return http.StatusOK, map[string]any{"apps": apps, "running": run}, err
		}),
		route("PUT /v1/sync/test-schedules/{tenant}", func(req *http.Request) (int, any, error) {
			var in struct{ Often string }
			if err := decode(req, &in); err != nil {
				return 0, nil, err
			}
			a, err := r.SetOften(req.Context(), req.PathValue("tenant"), in.Often)
			return http.StatusOK, a, err
		}),
	}
}

// Tests lists tests, newest first and without their databases; next is the
// before of the next page, 0 on the last.
func (r *Tester) Tests(ctx context.Context, tenant, job string, before int64, limit int) (list []Test, next int64, err error) {
	st, _, err := r.store()
	if err != nil {
		return nil, 0, err
	}
	if list, err = st.tests(ctx, tenant, job, before, limit+1); err != nil {
		return nil, 0, err
	}
	if len(list) > limit {
		list = list[:limit]
		next = list[limit-1].ID
	}
	run := r.Running()
	for i := range list {
		if run != nil && run.ID == list[i].ID {
			list[i] = *run
		}
		list[i] = list[i].brief()
	}
	return list, next, nil
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, ErrUnknown
	}
	return id, nil
}

func queryNumber(r *http.Request, name string, def, most int64) (int64, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 || n > most {
		return 0, invalid("%s is a number up to %d", name, most)
	}
	return n, nil
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return invalid("the body is not the JSON this route takes")
	}
	return nil
}

func (r *Tester) fail(w http.ResponseWriter, err error) {
	out := func(status int, code string, more map[string]any) {
		body := map[string]any{"error": err.Error(), "code": code}
		for k, v := range more {
			body[k] = v
		}
		api.WriteJSON(w, status, body)
	}
	var inv invalidError
	var run runningError
	var space noSpaceError
	var bad damagedError
	known, isKnown := store.AsError(err)
	switch {
	case errors.As(err, &inv):
		out(http.StatusBadRequest, "bad_request", nil)
	case errors.As(err, &run):
		more := map[string]any{"running": nil}
		if run.test.ID != 0 {
			more["running"] = run.test
		}
		out(http.StatusConflict, "test_running", more)
	case errors.Is(err, errBackup):
		out(http.StatusConflict, "backup_running", nil)
	case errors.Is(err, errRemoved):
		out(http.StatusConflict, "in_use", nil)
	case errors.Is(err, errNotRunning):
		out(http.StatusConflict, "not_running", nil)
	case errors.As(err, &space):
		out(http.StatusConflict, "no_space", map[string]any{"needBytes": space.need, "freeBytes": space.free})
	case errors.As(err, &bad):
		out(http.StatusUnprocessableEntity, "snapshot_damaged", nil)
	case errors.Is(err, ErrUnknown), errors.Is(err, store.ErrTenantUnknown):
		out(http.StatusNotFound, "not_found", nil)
	case isKnown && known.Status == http.StatusNotFound:
		err = errors.New(known.Message)
		out(http.StatusNotFound, "not_found", nil)
	case isKnown && known.Status == http.StatusBadRequest:
		err = errors.New(known.Message)
		out(http.StatusBadRequest, "bad_request", nil)
	case errors.Is(err, errOff), errors.Is(err, errStopping):
		out(http.StatusServiceUnavailable, "unavailable", nil)
	default:
		if r.log != nil {
			r.log.Error("sync: tests API", "err", plain(err))
		}
		err = plain(err)
		out(http.StatusInternalServerError, "internal", nil)
	}
}
