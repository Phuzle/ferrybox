package serversetup

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/web"
)

const maxBody = 64 << 10

// Routes implements daemon.Router. They are on HTTP behind the dashboard
// session.
//
//	GET  /v1/plugins                      {"plugins": [...]}
//	POST /v1/hosts/{name}/setup/look      logs in, changes nothing -> Look
//	GET  /v1/hosts/{name}/setup           {"look": Look or null, "runs": [...]}
//	POST /v1/hosts/{name}/setup/plan      PlanRequest -> Plan; logs in nowhere
//	POST /v1/hosts/{name}/setup/runs      PlanRequest: 409 with an Ask, then with ?confirm=<token> 202 Run.
//	                                      Over HTTP, the confirmed one has "password" too: the dashboard's, again
//	GET  /v1/setup-runs/{id}              Run
//	GET  /v1/setup-runs/{id}/log          ?step=&after= -> {"text","next","done"}
//	POST /v1/setup-runs/{id}/resume       202 Run; no token: it does only what was confirmed
//	POST /v1/setup-runs/{id}/cancel       202 Run
func (s *Service) Routes() []api.Route {
	on := func(pattern string, f func(w http.ResponseWriter, r *http.Request) (int, any, error)) api.Route {
		return api.Route{Pattern: pattern, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			code, body, err := f(w, r)
			if err != nil {
				fail(w, err)
				return
			}
			if code == 0 { // f has answered
				return
			}
			api.WriteJSON(w, code, body)
		})}
	}
	return []api.Route{
		on("GET /v1/plugins", func(http.ResponseWriter, *http.Request) (int, any, error) {
			return http.StatusOK, map[string]catalog{"plugins": append(catalog{}, s.catalog...)}, nil
		}),
		on("POST /v1/hosts/{name}/setup/look", func(_ http.ResponseWriter, r *http.Request) (int, any, error) {
			l, err := s.Look(r.Context(), r.PathValue("name"))
			return http.StatusOK, l, err
		}),
		on("GET /v1/hosts/{name}/setup", func(_ http.ResponseWriter, r *http.Request) (int, any, error) {
			l, runs, err := s.Of(r.Context(), r.PathValue("name"))
			return http.StatusOK, struct {
				Look *Look `json:"look"`
				Runs []Run `json:"runs"`
			}{l, runs}, err
		}),
		on("POST /v1/hosts/{name}/setup/plan", func(w http.ResponseWriter, r *http.Request) (int, any, error) {
			var req PlanRequest
			if err := decode(w, r, &req); err != nil {
				return 0, nil, err
			}
			p, err := s.plan(r.Context(), r.PathValue("name"), req)
			return http.StatusOK, p, err
		}),
		on("POST /v1/hosts/{name}/setup/runs", func(w http.ResponseWriter, r *http.Request) (int, any, error) {
			// The password stays here: Begin and all behind it never see it.
			var req struct {
				PlanRequest
				Password string `json:"password"`
			}
			if err := decode(w, r, &req); err != nil {
				return 0, nil, err
			}
			token := r.URL.Query().Get("confirm")
			// Before the token is spent, so that a typing error costs no new one.
			if token != "" && !web.PasswordAgain(w, r, req.Password) {
				return 0, nil, nil
			}
			run, ask, err := s.Begin(r.Context(), r.PathValue("name"), req.PlanRequest, token)
			if ask != nil {
				return http.StatusConflict, ask, nil
			}
			return http.StatusAccepted, run, err
		}),
		on("GET /v1/setup-runs/{id}", func(_ http.ResponseWriter, r *http.Request) (int, any, error) {
			run, err := s.Get(r.Context(), r.PathValue("id"))
			return http.StatusOK, run, err
		}),
		on("GET /v1/setup-runs/{id}/log", func(_ http.ResponseWriter, r *http.Request) (int, any, error) {
			q := r.URL.Query()
			after := int64(0)
			if v := q.Get("after"); v != "" {
				var err error
				if after, err = strconv.ParseInt(v, 10, 64); err != nil || after < 0 {
					return 0, nil, fmt.Errorf("%w: after is a number of bytes", errBad)
				}
			}
			text, next, done, err := s.Log(r.Context(), r.PathValue("id"), q.Get("step"), after)
			return http.StatusOK, struct {
				Text string `json:"text"`
				Next int64  `json:"next"`
				Done bool   `json:"done"`
			}{text, next, done}, err
		}),
		on("POST /v1/setup-runs/{id}/resume", func(_ http.ResponseWriter, r *http.Request) (int, any, error) {
			run, err := s.Resume(r.Context(), r.PathValue("id"))
			return http.StatusAccepted, run, err
		}),
		on("POST /v1/setup-runs/{id}/cancel", func(_ http.ResponseWriter, r *http.Request) (int, any, error) {
			run, err := s.Cancel(r.Context(), r.PathValue("id"))
			return http.StatusAccepted, run, err
		}),
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: the body is not the JSON this route takes", errBad)
	}
	return nil
}

func fail(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, errConflict):
		code = http.StatusConflict
	case errors.Is(err, errTooMany):
		code = http.StatusTooManyRequests
	case errors.Is(err, errBad), errors.Is(err, keys.ErrBadDestination):
		code = http.StatusBadRequest
	}
	api.WriteJSON(w, code, api.Error{Error: err.Error()})
}
