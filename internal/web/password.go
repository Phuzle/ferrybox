package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

// PasswordRequest is the body of POST /v1/auth/password.
type PasswordRequest struct {
	Current string `json:"current"`
	New     string `json:"new"`
}

// SignedOut is the answer of the routes that sign other browsers out.
type SignedOut struct {
	SignedOut int `json:"signed_out"`
}

// OtherSessions is the body of GET /v1/auth/sessions.
type OtherSessions struct {
	// Others is how many other browsers are signed in.
	Others int `json:"others"`
}

// maxPasswordBody fits two of the longest passwords, each character written
// as two \u escapes.
const maxPasswordBody = 16 << 10

// passwordRoutes are the dashboard's own password and sessions. Handler serves
// them to a signed-in browser only; the socket does not have them, as
// `ferrybox password` works without the daemon.
//
//   - POST /v1/auth/password changes the password. It asks for the current one,
//     with sign-in's one count of wrong tries, and cannot set a first one.
//     Every session ends; this browser gets a new one.
//   - GET /v1/auth/sessions counts the other browsers that are signed in, and
//     DELETE signs them out.
func passwordRoutes(a *Auth) *http.ServeMux {
	mux := http.NewServeMux()
	fail := func(w http.ResponseWriter, code int, err error) {
		api.WriteJSON(w, code, api.Error{Error: err.Error()})
	}
	mux.HandleFunc("POST /v1/auth/password", func(w http.ResponseWriter, r *http.Request) {
		var req PasswordRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxPasswordBody))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			// Not err itself: it can quote what was sent.
			fail(w, http.StatusBadRequest, errors.New(`the body must be {"current": "…", "new": "…"}`))
			return
		}
		// Before the current password is checked, so a new one that is too
		// short does not cost a try.
		if err := CheckPassword(req.New); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		old, ok := a.again(w, r, req.Current)
		if !ok {
			return
		}
		token, others, err := a.changePassword(r.Context(), old, req.New, sessionToken(r))
		if errors.Is(err, ErrPasswordMoved) {
			fail(w, http.StatusConflict, err)
			return
		}
		if err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		a.Log.Info("dashboard password changed from the dashboard", "client", r.RemoteAddr, "signed_out", others)
		http.SetCookie(w, sessionCookie(r, token, int(SessionMax/time.Second)))
		api.WriteJSON(w, http.StatusOK, SignedOut{others})
	})
	mux.HandleFunc("GET /v1/auth/sessions", func(w http.ResponseWriter, r *http.Request) {
		n, err := a.Others(r.Context(), sessionToken(r))
		if err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		api.WriteJSON(w, http.StatusOK, OtherSessions{n})
	})
	mux.HandleFunc("DELETE /v1/auth/sessions", func(w http.ResponseWriter, r *http.Request) {
		n, err := a.EndOthers(r.Context(), sessionToken(r))
		if err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		a.Log.Info("other browsers signed out of the dashboard", "client", r.RemoteAddr, "signed_out", n)
		api.WriteJSON(w, http.StatusOK, SignedOut{n})
	})
	return mux
}

// sessionToken is the session token r's cookie holds, "" without one.
func sessionToken(r *http.Request) string {
	if c, err := r.Cookie(cookieName(r)); err == nil {
		return c.Value
	}
	return ""
}
