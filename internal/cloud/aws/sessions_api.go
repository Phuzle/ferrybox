package aws

import (
	"errors"
	"net/http"

	"github.com/Phuzle/ferrybox/internal/api"
)

// Routes implements daemon.Router, all on HTTP behind the dashboard
// session. Reading the status runs nothing (it reports the identities the
// service last asked aws for); a refresh asks aws again (one call per
// profile at a time, at most every RecheckAfter); settings writes only
// ~/.aws/ferrybox/settings.json.
func (s *Sessions) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/aws/status", Handler: http.HandlerFunc(s.handleStatus)},
		{Pattern: "POST /v1/aws/status/refresh", Handler: http.HandlerFunc(s.handleRefresh)},
		{Pattern: "GET /v1/aws/settings", Handler: http.HandlerFunc(s.handleSettings)},
		{Pattern: "PUT /v1/aws/settings", Handler: http.HandlerFunc(s.handleSetSettings)},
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

// SettingsChange changes only the fields it has (PUT /v1/aws/settings):
// the default-profile picker does not reset the alert time.
type SettingsChange struct {
	DefaultProfile *string `json:"default_profile"`
	WarnMinutes    *int    `json:"warn_minutes"`
}

func (s *Sessions) handleSetSettings(rw http.ResponseWriter, r *http.Request) {
	var ch SettingsChange
	if !decode(rw, r, &ch) {
		return
	}
	s.setMu.Lock()
	defer s.setMu.Unlock()
	set, err := s.Paths.LoadSettings()
	if err != nil {
		apiErr(rw, http.StatusInternalServerError, err)
		return
	}
	if ch.DefaultProfile != nil {
		set.DefaultProfile = *ch.DefaultProfile
	}
	if ch.WarnMinutes != nil {
		set.WarnMinutes = *ch.WarnMinutes
	}
	if ch.DefaultProfile != nil && set.DefaultProfile != "" {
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
