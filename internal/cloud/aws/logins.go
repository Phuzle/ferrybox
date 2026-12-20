package aws

import (
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

// The sign-ins (`aws sso login`) the daemon runs, as a list and with a
// way to stop one: what the dashboard needs to find a sign-in again after
// it hid its dialog or the page reloaded, and what a list of background
// work can show and cancel (Logins, CancelLogin).

// LoginJSON is one sign-in without its output: GET /v1/aws/sso/logins
// lists them, and each SSO session in GET /v1/aws/sso carries its own.
type LoginJSON struct {
	Session   string      `json:"session"`
	Running   bool        `json:"running"`
	Error     string      `json:"error,omitempty"`
	Started   time.Time   `json:"started"`
	Ended     time.Time   `json:"ended,omitzero"`
	Cancelled bool        `json:"cancelled,omitempty"`
	Token     TokenStatus `json:"token"`
}

// summary is l without its output; w.mu is held.
func (l *loginState) summary() LoginJSON {
	return LoginJSON{
		Session: l.Session, Running: l.Running, Error: l.Error,
		Started: l.Started, Ended: l.Ended, Cancelled: l.Cancelled, Token: l.Token,
	}
}

// Logins lists the sign-ins the daemon has run since it started, running
// or ended (the last one of each SSO session), newest first.
func (w *Watcher) Logins() []LoginJSON {
	w.mu.Lock()
	out := make([]LoginJSON, 0, len(w.logins))
	for name, l := range w.logins {
		v := l.summary()
		if v.Session == "" {
			v.Session = name
		}
		out = append(out, v)
	}
	w.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Started.Equal(out[j].Started) {
			return out[i].Started.After(out[j].Started)
		}
		return out[i].Session < out[j].Session
	})
	return out
}

var (
	// ErrNoLogin means no sign-in of that SSO session was started.
	ErrNoLogin = errors.New("no sign-in started")
	// ErrLoginEnded means the sign-in already ended: there is nothing to
	// cancel.
	ErrLoginEnded = errors.New("the sign-in is not running")
)

// cancelWait bounds how long CancelLogin waits for aws to exit.
var cancelWait = 5 * time.Second

// CancelLogin stops session's running sign-in: aws and anything it
// started are killed (its own process group), and the sign-in ends with
// the error "sign-in cancelled". It waits a little for aws to exit, and
// returns the sign-in as it is then.
func (w *Watcher) CancelLogin(session string) (LoginJSON, error) {
	w.mu.Lock()
	l := w.logins[session]
	if l == nil {
		w.mu.Unlock()
		return LoginJSON{}, ErrNoLogin
	}
	if !l.Running || l.cancel == nil {
		v := l.summary()
		w.mu.Unlock()
		return v, ErrLoginEnded
	}
	l.Cancelled = true
	cancel, done := l.cancel, l.done
	w.mu.Unlock()
	cancel()
	if done != nil {
		select {
		case <-done:
		case <-time.After(cancelWait):
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return l.summary(), nil
}

func (w *Watcher) handleLogins(rw http.ResponseWriter, r *http.Request) {
	api.WriteJSON(rw, http.StatusOK, map[string]any{"logins": w.Logins()})
}

// handleCancelLogin: 200 with the sign-in once stopped; 404 when none was
// started; 409 (with the sign-in) when it already ended.
func (w *Watcher) handleCancelLogin(rw http.ResponseWriter, r *http.Request) {
	l, err := w.CancelLogin(r.PathValue("name"))
	switch {
	case errors.Is(err, ErrNoLogin):
		apiErr(rw, http.StatusNotFound, err)
	case errors.Is(err, ErrLoginEnded):
		api.WriteJSON(rw, http.StatusConflict, map[string]any{"error": err.Error(), "login": l})
	default:
		api.WriteJSON(rw, http.StatusOK, map[string]any{"cancelled": true, "login": l})
	}
}
