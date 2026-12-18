package aws

import (
	"errors"
	"net/http"

	"github.com/Phuzle/ferrybox/internal/api"
)

// Routes implements daemon.Router. Reading the status is on HTTP and runs
// nothing (it reports the identities the service last asked aws for);
// asking again and changing the settings are socket-only, like the other
// routes that run aws or write a file.
func (s *Sessions) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/aws/status", Handler: http.HandlerFunc(s.handleStatus)},
		{Pattern: "POST /v1/aws/status/refresh", Handler: http.HandlerFunc(s.handleRefresh), SocketOnly: true},
		{Pattern: "GET /v1/aws/settings", Handler: http.HandlerFunc(s.handleSettings)},
		{Pattern: "PUT /v1/aws/settings", Handler: http.HandlerFunc(s.handleSetSettings), SocketOnly: true},
	}
}

func (s *Sessions) handleStatus(rw http.ResponseWriter, r *http.Request) {
	st, err := s.Status(r.Context(), r.URL.Query().Get("profile"), Cached)
	s.writeStatus(rw, st, err)
}

// RefreshRequest names the profile to check again; "" is all of them.
type RefreshRequest struct {
	Profile string `json:"profile"`
}

func (s *Sessions) handleRefresh(rw http.ResponseWriter, r *http.Request) {
	var req RefreshRequest
	if !decode(rw, r, &req) {
		return
	}
	st, err := s.Status(r.Context(), req.Profile, Refresh)
	s.writeStatus(rw, st, err)
}

func (s *Sessions) writeStatus(rw http.ResponseWriter, st Status, err error) {
	if err != nil {
		apiErr(rw, http.StatusBadRequest, err)
		return
	}
	if st.Profiles == nil {
		st.Profiles = []ProfileStatus{}
	}
	api.WriteJSON(rw, http.StatusOK, st)
}

func (s *Sessions) handleSettings(rw http.ResponseWriter, r *http.Request) {
	set, err := s.Paths.LoadSettings()
	if err != nil {
		apiErr(rw, http.StatusInternalServerError, err)
		return
	}
	api.WriteJSON(rw, http.StatusOK, set)
}

func (s *Sessions) handleSetSettings(rw http.ResponseWriter, r *http.Request) {
	var set Settings
	if !decode(rw, r, &set) {
		return
	}
	if set.DefaultProfile != "" {
		c, err := Load(s.Paths)
		if err != nil {
			apiErr(rw, http.StatusInternalServerError, err)
			return
		}
		if _, ok := c.Profile(set.DefaultProfile); !ok {
			apiErr(rw, http.StatusBadRequest, errors.New("no AWS profile "+set.DefaultProfile))
			return
		}
	}
	if err := s.Paths.SaveSettings(set); err != nil {
		apiErr(rw, http.StatusBadRequest, err)
		return
	}
	api.WriteJSON(rw, http.StatusOK, set)
}
