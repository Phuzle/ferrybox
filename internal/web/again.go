package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

type authKey struct{}

// AgainError is the body of PasswordAgain's refusals.
type AgainError struct {
	Error string `json:"error"`
	// Code is password_wrong, password_wait or password_not_set.
	Code string `json:"code"`
}

// PasswordAgain is for a route that does so much that a dashboard session
// alone is not enough: it checks pw, the dashboard password typed again, with
// sign-in's own check and its one count of wrong tries. If it returns false,
// it has answered the request. The unix socket, which only the user can open,
// does not ask.
//
// Call it before anything that the request uses up. pw goes nowhere else: not
// into the answer, not into the log.
func PasswordAgain(w http.ResponseWriter, r *http.Request, pw string) bool {
	if !api.ViaHTTP(r.Context()) {
		return true
	}
	a, ok := r.Context().Value(authKey{}).(*Auth)
	if !ok { // served without Handler: nobody can say who asks
		api.WriteJSON(w, http.StatusInternalServerError, api.Error{Error: "the dashboard password cannot be checked"})
		return false
	}
	_, ok = a.again(w, r, pw)
	return ok
}

// again is PasswordAgain for a request that came over HTTP for sure. hash is
// the stored hash that pw matched.
func (a *Auth) again(w http.ResponseWriter, r *http.Request, pw string) (hash string, ok bool) {
	hash, ok, err := a.check(WithClient(r.Context(), r.RemoteAddr), pw)
	switch {
	case errors.Is(err, ErrTooManyTries):
		w.Header().Set("Retry-After", strconv.Itoa(int(failWindow/time.Second)))
		api.WriteJSON(w, http.StatusTooManyRequests, AgainError{err.Error(), "password_wait"})
	case errors.Is(err, ErrNoPassword):
		api.WriteJSON(w, http.StatusForbidden, AgainError{err.Error(), "password_not_set"})
	case err != nil:
		api.WriteJSON(w, http.StatusInternalServerError, api.Error{Error: err.Error()})
	case !ok:
		api.WriteJSON(w, http.StatusForbidden, AgainError{ErrWrongPassword.Error(), "password_wrong"})
	default:
		return hash, true
	}
	return "", false
}

func withAuth(ctx context.Context, a *Auth) context.Context {
	return context.WithValue(ctx, authKey{}, a)
}
