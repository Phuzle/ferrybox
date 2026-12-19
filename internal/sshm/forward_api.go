package sshm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

var _ daemon.Router = (*Forwards)(nil)

// AddForwardRequest is the body of POST /v1/forwards.
type AddForwardRequest struct {
	Host string `json:"host"`
	Kind string `json:"kind"` // L, R or D
	Spec string `json:"spec"` // ssh's syntax, e.g. 8080:localhost:80
	// Off saves it switched off.
	Off bool `json:"off,omitempty"`
	// Public allows a bind address other machines can reach (Forward.Public).
	Public bool `json:"public,omitempty"`
	// Via "ssm" runs it through AWS Session Manager: Host is the AWS
	// profile, Instance the instance, Kind L.
	Via      string `json:"via,omitempty"`
	Instance string `json:"instance,omitempty"`
	// Region is the AWS region an SSM forward runs in ("" = the profile's).
	Region string `json:"region,omitempty"`
}

// Parse turns the request into a Forward (not yet saved).
func (req AddForwardRequest) Parse() (Forward, error) {
	var f Forward
	var err error
	switch req.Via {
	case "":
		if req.Instance != "" || req.Region != "" {
			return f, errors.New("an instance and a region are only for SSM forwards (via ssm)")
		}
		f, err = ParseForward(req.Host, req.Kind, req.Spec)
	case ViaSSM:
		if k := strings.ToUpper(strings.TrimPrefix(req.Kind, "-")); k != "" && k != "L" {
			return f, fmt.Errorf("SSM forwards are -L only (not -%s)", k)
		}
		f, err = ParseSSMForward(req.Host, req.Instance, req.Spec)
		if err == nil && req.Region != "" {
			f.Region = req.Region
			err = f.validate()
		}
	default:
		return f, fmt.Errorf("forward via %q: ssh or ssm", req.Via)
	}
	f.Enabled, f.Public = !req.Off, req.Public
	return f, err
}

// AddForwardResponse is the answer to POST /v1/forwards.
type AddForwardResponse struct {
	Forward ForwardStatus `json:"forward"`
	// Warning says when the local port is taken by another program now.
	Warning string `json:"warning,omitempty"`
}

// ForwardsResponse is the answer to GET /v1/forwards.
type ForwardsResponse struct {
	Forwards []ForwardStatus `json:"forwards"`
}

// Routes implements daemon.Router. Every forwards route is on the socket
// only: forwards open ports and run ssh.
//
//	GET    /v1/forwards           every saved forward with its state
//	POST   /v1/forwards           save one (AddForwardRequest)
//	DELETE /v1/forwards/{id}      stop and delete one
//	POST   /v1/forwards/{id}/on   switch one on
//	POST   /v1/forwards/{id}/off  switch one off
func (s *Forwards) Routes() []api.Route {
	route := func(pattern string, h http.HandlerFunc) api.Route {
		return api.Route{Pattern: pattern, Handler: h, SocketOnly: true}
	}
	return []api.Route{
		route("GET /v1/forwards", s.handleList),
		route("POST /v1/forwards", s.handleAdd),
		route("DELETE /v1/forwards/{id}", s.handleRemove),
		route("POST /v1/forwards/{id}/on", func(w http.ResponseWriter, r *http.Request) { s.handleSwitch(w, r, true) }),
		route("POST /v1/forwards/{id}/off", func(w http.ResponseWriter, r *http.Request) { s.handleSwitch(w, r, false) }),
	}
}

func writeAPI(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func apiError(w http.ResponseWriter, code int, err error) {
	writeAPI(w, code, map[string]string{"error": err.Error()})
}

// storeOr503 returns the store, or answers 503 before the service starts.
func (s *Forwards) storeOr503(w http.ResponseWriter) (*ForwardStore, bool) {
	st, ok := s.started()
	if !ok {
		apiError(w, http.StatusServiceUnavailable, errors.New("forwards are not running yet"))
	}
	return st, ok
}

func (s *Forwards) handleList(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.storeOr503(w); !ok {
		return
	}
	list, err := s.Status(r.Context())
	if err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	writeAPI(w, http.StatusOK, ForwardsResponse{list})
}

func (s *Forwards) statusOf(r *http.Request, id int64) (ForwardStatus, error) {
	list, err := s.Status(r.Context())
	if err != nil {
		return ForwardStatus{}, err
	}
	for _, f := range list {
		if f.ID == id {
			return f, nil
		}
	}
	return ForwardStatus{}, ErrForwardUnknown
}

func (s *Forwards) handleAdd(w http.ResponseWriter, r *http.Request) {
	st, ok := s.storeOr503(w)
	if !ok {
		return
	}
	var req AddForwardRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	f, err := req.Parse()
	if err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	if f, err = st.Add(r.Context(), f); err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, ErrForwardConflict):
			code = http.StatusConflict
		case errors.Is(err, ErrNotPublic):
			code = http.StatusBadRequest
		}
		apiError(w, code, err)
		return
	}
	var resp AddForwardResponse
	if perr := s.PortFree(f); perr != nil {
		resp.Warning = perr.Error()
	}
	if err := s.Reload(r.Context()); err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	if resp.Forward, err = s.statusOf(r, f.ID); err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	writeAPI(w, http.StatusCreated, resp)
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		apiError(w, http.StatusBadRequest, errors.New("a forward id is a positive number"))
		return 0, false
	}
	return id, true
}

func (s *Forwards) handleRemove(w http.ResponseWriter, r *http.Request) {
	st, ok := s.storeOr503(w)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := st.Remove(r.Context(), id); err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, ErrForwardUnknown) {
			code = http.StatusNotFound
		}
		apiError(w, code, err)
		return
	}
	if err := s.Reload(r.Context()); err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	writeAPI(w, http.StatusOK, struct{}{})
}

func (s *Forwards) handleSwitch(w http.ResponseWriter, r *http.Request, on bool) {
	st, ok := s.storeOr503(w)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, err := st.SetEnabled(r.Context(), id, on); err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, ErrForwardUnknown) {
			code = http.StatusNotFound
		}
		apiError(w, code, err)
		return
	}
	if err := s.Reload(r.Context()); err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	f, err := s.statusOf(r, id)
	if err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	writeAPI(w, http.StatusOK, f)
}
