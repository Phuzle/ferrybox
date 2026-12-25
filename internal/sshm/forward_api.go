package sshm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/cli"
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
	// Via "kubectl" runs it as kubectl port-forward: Host is the
	// kubeconfig context, Resource svc/<name> or pod/<name> in Namespace
	// ("" = the context's), Spec LOCAL:REMOTE.
	Namespace string `json:"namespace,omitempty"`
	Resource  string `json:"resource,omitempty"`
}

// Parse turns the request into a Forward (not yet saved).
func (req AddForwardRequest) Parse() (Forward, error) {
	var f Forward
	var err error
	if req.Via != ViaKubectl && (req.Namespace != "" || req.Resource != "") {
		return f, errors.New("a namespace and a resource are only for kubectl forwards (via kubectl)")
	}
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
	case ViaKubectl:
		if k := strings.ToUpper(strings.TrimPrefix(req.Kind, "-")); k != "" && k != "L" {
			return f, fmt.Errorf("kubectl forwards are -L only (not -%s)", k)
		}
		if req.Instance != "" || req.Region != "" {
			return f, errors.New("an instance and a region are only for SSM forwards (via ssm)")
		}
		f, err = ParseKubectlForward(req.Host, req.Namespace, req.Resource, req.Spec)
	default:
		return f, fmt.Errorf("forward via %q: ssh, ssm or kubectl", req.Via)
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

// Routes implements daemon.Router. They are on HTTP behind the dashboard
// session too (the Databases screen opens SSM tunnels), with the
// dashboard's stricter rules (api.ViaHTTP): a forward it adds or switches
// on listens on loopback only (dashboardForward), and a DELETE answers 409
// with a confirm token first (RemoveForwardConfirm). The socket (the CLI)
// is unchanged.
//
//	GET    /v1/forwards           every saved forward with its state
//	POST   /v1/forwards           save one (AddForwardRequest)
//	DELETE /v1/forwards/{id}      stop and delete one
//	POST   /v1/forwards/{id}/on   switch one on
//	POST   /v1/forwards/{id}/off  switch one off
//	POST   /v1/forwards/{id}/profile  run an SSM forward as another AWS
//	                              profile ({"profile": "name"})
//	GET    /v1/forwards/{id}/log  its log, oldest first (LogResponse):
//	                              ?since=<line id> for the lines after it,
//	                              ?limit=N (default and most LogKeep);
//	                              enabled says whether it is switched on
//	GET    /v1/forwards/{id}/history  its connection history, newest
//	                              first (HistoryResponse); ?limit=N
//
// The log and history only read the database. Each line and entry also
// sends a "change" down the notification stream (Forwards.Changes).
func (s *Forwards) Routes() []api.Route {
	route := func(pattern string, h http.HandlerFunc) api.Route {
		return api.Route{Pattern: pattern, Handler: h}
	}
	return []api.Route{
		route("GET /v1/forwards", s.handleList),
		route("POST /v1/forwards", s.handleAdd),
		route("DELETE /v1/forwards/{id}", s.handleRemove),
		route("POST /v1/forwards/{id}/on", func(w http.ResponseWriter, r *http.Request) { s.handleSwitch(w, r, true) }),
		route("POST /v1/forwards/{id}/off", func(w http.ResponseWriter, r *http.Request) { s.handleSwitch(w, r, false) }),
		route("POST /v1/forwards/{id}/profile", s.handleProfile),
		route("GET /v1/forwards/{id}/log", s.handleLog),
		route("GET /v1/forwards/{id}/history", s.handleHistory),
	}
}

// errDashboardForward: the dashboard asked for a forward that listens
// where it may not open one.
var errDashboardForward = errors.New("the dashboard opens forwards on loopback only")

// dashboardForward checks a forward the dashboard adds or switches on: it
// must listen on this machine's loopback (no bind address, 127.0.0.1,
// localhost or ::1) and not be Public. -R is refused: it listens on the
// server, where sshd's GatewayPorts, not ferrybox, decides the address.
// The CLI (`fbx forwards add`) can still do all of these.
func dashboardForward(f Forward) error {
	if f.Kind == "R" {
		return fmt.Errorf("%w: a -R forward listens on the server; add it with %s", errDashboardForward, cli.Command("forwards", "add"))
	}
	if f.Public {
		return fmt.Errorf("%w: %s is public; use %s for that", errDashboardForward, f, cli.Command("forwards"))
	}
	switch strings.ToLower(f.BindAddr) {
	case "", "127.0.0.1", "localhost", "::1":
		return nil
	}
	return fmt.Errorf("%w (127.0.0.1, localhost or ::1), not %s", errDashboardForward, f.BindAddr)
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
	if err == nil && api.ViaHTTP(r.Context()) {
		err = dashboardForward(f)
	}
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

// RemoveForwardConfirm is the 409 body of a first DELETE
// /v1/forwards/{id} from the dashboard: the forward that would go, and the
// token that confirms it.
type RemoveForwardConfirm struct {
	Error   string        `json:"error"`
	Confirm string        `json:"confirm"`
	Expires time.Time     `json:"expires"`
	Forward ForwardStatus `json:"forward"`
}

// handleRemove stops and deletes a forward. From the dashboard the first
// request changes nothing and answers 409 with a token; sending it again
// with ?confirm=<token> (one use, ConfirmFor, for this forward as it is
// now) deletes it. The socket deletes at once, as `fbx forwards rm`.
func (s *Forwards) handleRemove(w http.ResponseWriter, r *http.Request) {
	st, ok := s.storeOr503(w)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if api.ViaHTTP(r.Context()) && !s.removeConfirmed(w, r, id) {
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

// removeConfirmed reports whether r carries a token for deleting forward
// id. If not, it has answered: 409 with a new token (no token sent), 409
// (a token that is not good for it) or 404. The token is bound to the
// forward's id and what it is, so a new forward that gets the id of a
// deleted one needs its own.
func (s *Forwards) removeConfirmed(w http.ResponseWriter, r *http.Request, id int64) bool {
	f, err := s.statusOf(r, id)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, ErrForwardUnknown) {
			code = http.StatusNotFound
		}
		apiError(w, code, err)
		return false
	}
	target := fmt.Sprintf("forward:%d:%s %s", f.ID, f.Host, f.Forward)
	token := r.URL.Query().Get("confirm")
	ok, err := s.confirms.take(s.now(), token, target)
	switch {
	case err != nil:
		apiError(w, http.StatusConflict, err)
	case !ok:
		token, expires := s.confirms.issue(s.now(), target)
		writeAPI(w, http.StatusConflict, RemoveForwardConfirm{
			Error:   fmt.Sprintf("this stops and deletes the forward %s through %s. Send the request again with ?confirm=<token>.", f.Forward, f.Host),
			Confirm: token, Expires: expires, Forward: f,
		})
	}
	return ok
}

func (s *Forwards) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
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
	if on && s.AWSProfileExists != nil {
		if f, err := st.Get(r.Context(), id); err == nil && f.Via == ViaSSM && !s.AWSProfileExists(f.Host) {
			apiError(w, http.StatusConflict, fmt.Errorf("AWS profile %s is no longer in the AWS config: pick another profile for this tunnel first", f.Host))
			return
		}
	}
	if on && api.ViaHTTP(r.Context()) {
		f, err := st.Get(r.Context(), id)
		if err == nil {
			err = dashboardForward(f)
		}
		if err != nil {
			code := http.StatusInternalServerError
			switch {
			case errors.Is(err, ErrForwardUnknown):
				code = http.StatusNotFound
			case errors.Is(err, errDashboardForward):
				code = http.StatusForbidden
			}
			apiError(w, code, err)
			return
		}
	}
	if on {
		s.retry(id, "switched on again "+by(r.Context())) // AWS refused it: switching it on tries again
	} else {
		s.stopFor(id, HistoryEntry{Event: HistStopped, Reason: "switched off " + by(r.Context())}, false)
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

// SetProfileRequest is the body of POST /v1/forwards/{id}/profile.
type SetProfileRequest struct {
	Profile string `json:"profile"`
}

// handleProfile changes the AWS profile of an SSM forward (e.g. after AWS
// refused the one it had): it starts again as the new profile if it is on.
func (s *Forwards) handleProfile(w http.ResponseWriter, r *http.Request) {
	st, ok := s.storeOr503(w)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req SetProfileRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	f, err := st.Get(r.Context(), id)
	if err == nil && api.ViaHTTP(r.Context()) {
		if derr := dashboardForward(f); derr != nil {
			apiError(w, http.StatusForbidden, derr)
			return
		}
	}
	if err == nil {
		_, err = st.SetProfile(r.Context(), id, req.Profile)
	}
	if err == nil && f.Host != req.Profile {
		s.stopFor(id, HistoryEntry{Event: HistProfileChanged, Profile: req.Profile,
			Reason: fmt.Sprintf("from %s to %s, %s", f.Host, req.Profile, by(r.Context()))}, true)
	}
	if err != nil {
		code := http.StatusBadRequest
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
	out, err := s.statusOf(r, id)
	if err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	writeAPI(w, http.StatusOK, out)
}

// queryInt reads a non-negative integer query parameter; "" is def.
func queryInt(r *http.Request, name string, def, max int64) (int64, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 || (max > 0 && n > max) {
		if max > 0 {
			return 0, fmt.Errorf("%s must be a number from 0 to %d", name, max)
		}
		return 0, fmt.Errorf("%s must be a number, 0 or more", name)
	}
	return n, nil
}

// forwardFor answers 404 (or 500) unless forward id is saved.
func forwardFor(w http.ResponseWriter, r *http.Request, st *ForwardStore, id int64) (Forward, bool) {
	f, err := st.Get(r.Context(), id)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, ErrForwardUnknown) {
			code = http.StatusNotFound
		}
		apiError(w, code, err)
		return f, false
	}
	return f, true
}

func (s *Forwards) handleLog(w http.ResponseWriter, r *http.Request) {
	st, ok := s.storeOr503(w)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	since, err := queryInt(r, "since", 0, 0)
	if err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	limit, err := queryInt(r, "limit", LogKeep, LogKeep)
	if err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	f, ok := forwardFor(w, r, st, id)
	if !ok {
		return
	}
	out, err := st.Log(r.Context(), id, since, int(limit))
	if err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	out.Enabled = &f.Enabled
	writeAPI(w, http.StatusOK, out)
}

func (s *Forwards) handleHistory(w http.ResponseWriter, r *http.Request) {
	st, ok := s.storeOr503(w)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	limit, err := queryInt(r, "limit", HistoryKeep, HistoryKeep)
	if err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	if _, ok := forwardFor(w, r, st, id); !ok {
		return
	}
	list, err := st.History(r.Context(), id, int(limit))
	if err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	writeAPI(w, http.StatusOK, HistoryResponse{Entries: list})
}
