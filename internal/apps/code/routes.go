package code

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// listGHRepos: the repos of the gh account of this Mac. Nothing in the
// request says where to look.
func (s *Service) listGHRepos(w http.ResponseWriter, r *http.Request) {
	repos, more, err := s.src.ghRepos(r.Context())
	switch {
	case errors.Is(err, errNoGH):
		apps.WriteError(w, http.StatusConflict, "no_gh", err.Error())
	case errors.Is(err, errGHLogin):
		apps.WriteError(w, http.StatusConflict, "gh_login", err.Error())
	case err != nil:
		apps.WriteError(w, http.StatusBadGateway, "no_answer", err.Error())
	default:
		apps.WriteJSON(w, http.StatusOK, struct {
			Repos []Repo `json:"repos"`
			More  bool   `json:"more,omitempty"`
		}{repos, more})
	}
}

const unlockForCode = "To pick code, type your dashboard password: ferrybox reads it with your keys and logins."

// Checked is what was found at a source.
type Checked struct {
	// Source is what to keep: with its branch.
	Source   apps.SourceRef `json:"source"`
	Revision string         `json:"revision"`
	Subject  string         `json:"subject,omitempty"` // the commit's first line
	File     string         `json:"file"`
}

// checkCode reads what a source has. It keeps nothing.
func (s *Service) checkCode(w http.ResponseWriter, r *http.Request) {
	if !s.unlocked(w, r, unlockForCode) {
		return
	}
	var ref apps.SourceRef
	if !readBody(w, r, &ref) {
		return
	}
	f, file, _, err := s.src.read(r.Context(), ref)
	if err != nil {
		apps.WriteError(w, http.StatusBadRequest, "source", err.Error())
		return
	}
	defer f.done()
	ref, _ = Clean(ref)
	ref.Branch = f.branch
	apps.WriteJSON(w, http.StatusOK, Checked{Source: ref, Revision: f.commit, Subject: f.subject(r.Context()), File: file})
}

// setSource changes where the next versions of an app come from. It is read
// first; what runs stays.
func (s *Service) setSource(w http.ResponseWriter, r *http.Request) {
	if !s.unlocked(w, r, unlockForCode) {
		return
	}
	st := s.store(w)
	if st == nil {
		return
	}
	var ref apps.SourceRef
	if !readBody(w, r, &ref) {
		return
	}
	a, err := st.App(r.Context(), r.PathValue("app"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if a.Source.Kind != apps.SourceCode && a.Source.Kind != apps.SourceCompose {
		apps.WriteError(w, http.StatusConflict, "wrong_kind", fmt.Sprintf("%s was not made from code or a compose file: make a new app from the code.", a.Name))
		return
	}
	f, _, _, err := s.src.read(r.Context(), ref)
	if err != nil {
		apps.WriteError(w, http.StatusBadRequest, "source", err.Error())
		return
	}
	defer f.done()
	ref, _ = Clean(ref)
	ref.Branch = f.branch
	// "Deploy by itself" was a yes to the old source: it ends first.
	for _, e := range a.Environments {
		if e.Updates == apps.UpdateDeploy {
			if err := st.UpdateEnvironment(r.Context(), e.ID, apps.UpdateTell, e.Rehearsal); err != nil {
				writeErr(w, err)
				return
			}
		}
	}
	if err := st.SetSource(r.Context(), a.Name, ref); err != nil {
		writeErr(w, err)
		return
	}
	s.lookNow()
	s.Apps.Changed(apps.ChangeApps, 0)
	if a, err = st.App(r.Context(), a.Name); err != nil {
		writeErr(w, err)
		return
	}
	apps.WriteJSON(w, http.StatusOK, a)
}

func writeErr(w http.ResponseWriter, err error) {
	if errors.Is(err, apps.ErrNotFound) {
		apps.WriteError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	apps.WriteError(w, http.StatusInternalServerError, "", err.Error())
}
