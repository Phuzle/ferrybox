package rotate

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/keys"
)

const maxBody = 32 << 10

// Routes implements daemon.Router. They are on HTTP behind the dashboard
// session, like the other key routes.
//
//	POST /v1/keys/{ref}/rotation/preview   Request -> 202 the Preview, running
//	GET  /v1/key-rotation-previews/{id}    the Preview; once done, with a one-use token
//	POST /v1/keys/{ref}/rotation           {"preview", "confirm"} -> 202 the Rotation
//	GET  /v1/key-rotations                 {"rotations": [...]}
//	GET  /v1/key-rotations/{id}
//	POST /v1/key-rotations/{id}/resume     no token: it does only what was confirmed
//	POST /v1/key-rotations/{id}/cancel
//	POST /v1/key-rotations/{id}/skip       {"server"}: 409 with a token, then with ?confirm=<token>
//	POST /v1/key-rotations/{id}/undo       the same
func (s *Service) Routes() []api.Route {
	on := func(pattern string, f func(w http.ResponseWriter, r *http.Request) (int, any, error)) api.Route {
		return api.Route{Pattern: pattern, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			code, body, err := f(w, r)
			if err != nil {
				fail(w, err)
				return
			}
			api.WriteJSON(w, code, body)
		})}
	}
	change := func(what string) func(http.ResponseWriter, *http.Request) (int, any, error) {
		return func(w http.ResponseWriter, r *http.Request) (int, any, error) {
			var req struct {
				Server string `json:"server"`
			}
			if err := decode(w, r, &req); err != nil {
				return 0, nil, err
			}
			rot, ask, err := s.change(what, r.PathValue("id"), req.Server, r.URL.Query().Get("confirm"))
			if ask != nil {
				return http.StatusConflict, ask, nil
			}
			return http.StatusAccepted, rot, err
		}
	}
	return []api.Route{
		on("POST /v1/keys/{ref}/rotation/preview", func(w http.ResponseWriter, r *http.Request) (int, any, error) {
			var req Request
			if err := decode(w, r, &req); err != nil {
				return 0, nil, err
			}
			p, err := s.StartPreview(r.PathValue("ref"), req)
			return http.StatusAccepted, p, err
		}),
		on("GET /v1/key-rotation-previews/{id}", func(_ http.ResponseWriter, r *http.Request) (int, any, error) {
			p, err := s.GetPreview(r.PathValue("id"))
			return http.StatusOK, p, err
		}),
		on("POST /v1/keys/{ref}/rotation", func(w http.ResponseWriter, r *http.Request) (int, any, error) {
			var req struct {
				Preview string `json:"preview"`
				Confirm string `json:"confirm"`
			}
			if err := decode(w, r, &req); err != nil {
				return 0, nil, err
			}
			rot, err := s.Begin(r.Context(), r.PathValue("ref"), req.Preview, req.Confirm)
			return http.StatusAccepted, rot, err
		}),
		on("GET /v1/key-rotations", func(http.ResponseWriter, *http.Request) (int, any, error) {
			list, err := s.List()
			return http.StatusOK, map[string][]Rotation{"rotations": list}, err
		}),
		on("GET /v1/key-rotations/{id}", func(_ http.ResponseWriter, r *http.Request) (int, any, error) {
			rot, err := s.Get(r.PathValue("id"))
			return http.StatusOK, rot, err
		}),
		on("POST /v1/key-rotations/{id}/resume", func(_ http.ResponseWriter, r *http.Request) (int, any, error) {
			rot, err := s.Resume(r.PathValue("id"))
			return http.StatusAccepted, rot, err
		}),
		on("POST /v1/key-rotations/{id}/cancel", func(_ http.ResponseWriter, r *http.Request) (int, any, error) {
			rot, err := s.Cancel(r.PathValue("id"))
			return http.StatusAccepted, rot, err
		}),
		on("POST /v1/key-rotations/{id}/skip", change("skip")),
		on("POST /v1/key-rotations/{id}/undo", change("undo")),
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
	case errors.Is(err, ErrNotFound), errors.Is(err, keys.ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, errConflict), errors.Is(err, confirm.ErrStale), errors.Is(err, keys.ErrAmbiguous), errors.Is(err, keys.ErrRotating):
		code = http.StatusConflict
	case errors.Is(err, errBad), errors.Is(err, keys.ErrBadDestination), errors.Is(err, keys.ErrUnsupported):
		code = http.StatusBadRequest
	}
	api.WriteJSON(w, code, api.Error{Error: err.Error()})
}
