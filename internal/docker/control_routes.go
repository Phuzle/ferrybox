package docker

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/Phuzle/ferrybox/internal/api"
)

const maxControlBody = 256 << 10

// Routes implements daemon.Router: on the socket and, behind the dashboard's
// session, on HTTP.
//
//	POST   /v1/docker/containers/{name}/start     Acted; also …/stop and …/restart
//	DELETE /v1/docker/containers/{name}           204; a stopped one only, and over HTTP
//	                                              409 with a ConfirmRemove first
//	PATCH  /v1/docker/containers/{name}/limits    LimitsRequest: Limited
//	GET    /v1/docker/containers/{name}/logs      ?tail=, ?since=: Logs
//	GET    …/logs/stream                          the same as server-sent events, and on
//	GET    /v1/docker/images                      Images
//	POST   /v1/docker/run                         RunRequest: 202 with a Run
//	GET    /v1/docker/runs/{id}                   Run
//	POST   /v1/docker/runs/{id}/cancel            Run; only while it downloads
//	POST   /v1/docker/reconnect                   Reconnected; only while Docker is unreachable
//
// Errors are a Refusal. When Docker cannot be used that is a 503 with code
// "unavailable" and why.
func (c *Control) Routes() []api.Route {
	on := func(pattern string, h func(http.ResponseWriter, *http.Request) error) api.Route {
		return api.Route{Pattern: pattern, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := h(w, r); err != nil {
				c.answer(w, err)
			}
		})}
	}
	act := func(v ctlVerb) api.Route {
		return on("POST /v1/docker/containers/{name}/"+v.path, func(w http.ResponseWriter, r *http.Request) error {
			a, err := c.act(r.Context(), r.PathValue("name"), v, asker(r))
			if err == nil {
				api.WriteJSON(w, http.StatusOK, a)
			}
			return err
		})
	}
	return []api.Route{
		act(verbStart), act(verbStop), act(verbRestart),
		on("DELETE /v1/docker/containers/{name}", func(w http.ResponseWriter, r *http.Request) error {
			ask, err := c.remove(r.Context(), r.PathValue("name"), api.ViaHTTP(r.Context()), r.URL.Query().Get("confirm"), asker(r))
			switch {
			case err != nil:
				return err
			case ask != nil:
				api.WriteJSON(w, http.StatusConflict, ask)
			default:
				w.WriteHeader(http.StatusNoContent)
			}
			return nil
		}),
		on("PATCH /v1/docker/containers/{name}/limits", func(w http.ResponseWriter, r *http.Request) error {
			var q LimitsRequest
			if err := readControl(w, r, &q); err != nil {
				return err
			}
			l, err := c.setLimits(r.Context(), r.PathValue("name"), q, asker(r))
			if err == nil {
				api.WriteJSON(w, http.StatusOK, l)
			}
			return err
		}),
		on("GET /v1/docker/containers/{name}/logs", c.serveLogs),
		on("GET /v1/docker/containers/{name}/logs/stream", c.serveLogStream),
		on("GET /v1/docker/images", func(w http.ResponseWriter, r *http.Request) error {
			list, err := c.images(r.Context())
			if err == nil {
				api.WriteJSON(w, http.StatusOK, list)
			}
			return err
		}),
		on("POST /v1/docker/run", func(w http.ResponseWriter, r *http.Request) error {
			var q RunRequest
			if err := readControl(w, r, &q); err != nil {
				return err
			}
			open := !api.ViaHTTP(r.Context()) || c.Unlocked != nil && c.Unlocked(r)
			run, err := c.run(r.Context(), q, open, asker(r))
			if err == nil {
				api.WriteJSON(w, http.StatusAccepted, run)
			}
			return err
		}),
		on("GET /v1/docker/runs/{id}", func(w http.ResponseWriter, r *http.Request) error {
			run, err := c.getRun(r.PathValue("id"))
			if err == nil {
				api.WriteJSON(w, http.StatusOK, run)
			}
			return err
		}),
		on("POST /v1/docker/reconnect", func(w http.ResponseWriter, r *http.Request) error {
			did, err := c.repair(r.Context(), asker(r))
			if err == nil {
				api.WriteJSON(w, http.StatusOK, did)
			}
			return err
		}),
		on("POST /v1/docker/runs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) error {
			run, err := c.cancelRun(r.PathValue("id"))
			if err == nil {
				api.WriteJSON(w, http.StatusOK, run)
			}
			return err
		}),
	}
}

func (c *Control) answer(w http.ResponseWriter, err error) {
	e := c.explain(err)
	if e.status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "5")
	}
	api.WriteJSON(w, e.status, e.Refusal)
}

func (c *Control) serveLogs(w http.ResponseWriter, r *http.Request) error {
	q, err := c.parseLogsQuery(r.URL.Query())
	if err != nil {
		return err
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	b, err := c.findSoon(r.Context(), cl, r.PathValue("name"))
	if err != nil {
		return err
	}
	logs, err := c.lastLines(r.Context(), cl, b, q)
	if err != nil {
		return err
	}
	api.WriteJSON(w, http.StatusOK, logs)
	return nil
}

// refusedFields are what docker run has and ferrybox never does.
var refusedFields = map[string]bool{"privileged": true, "pid": true, "pid_mode": true, "cap_add": true, "devices": true, "device": true,
	"security_opt": true, "ipc": true, "userns": true, "uts": true, "volumes_from": true, "cgroupns": true}

// readControl reads a JSON body. Its errors do not quote values, which can be
// passwords.
func readControl(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxControlBody))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		if _, more := dec.Token(); more != io.EOF {
			return ctlBad("The body must be one JSON object.")
		}
		return nil
	}
	var tooBig *http.MaxBytesError
	var wrong *json.UnmarshalTypeError
	switch {
	case errors.As(err, &tooBig):
		return ctlRefuse(http.StatusRequestEntityTooLarge, "too_big", "That is too much.")
	case errors.As(err, &wrong) && wrong.Field != "":
		return ctlBad("%s has a value of the wrong kind.", wrong.Field)
	}
	if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		name = strings.Trim(name, `"`)
		if refusedFields[strings.ToLower(name)] {
			return ctlRefuse(http.StatusForbidden, "refused", "ferrybox never runs a container with %s: it could take over the computer that Docker runs on.", name)
		}
		return ctlBad("ferrybox does not know %q, so nothing was done.", short60(name))
	}
	return ctlBad("The body must be a JSON object.")
}

// short60 keeps an unknown field's name short.
func short60(name string) string {
	name, _ = cutText(name, 60)
	return name
}
