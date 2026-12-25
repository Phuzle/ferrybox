package web

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"time"
)

// SessionRef names the dashboard session a request came with, for a service
// that keeps something for that session alone. It is not the session's token
// and signs nobody in.
type SessionRef struct {
	// ID is the token's hash, which is what the database has too.
	ID string

	auth *Auth
	sum  []byte
}

// SessionOf is the session r came with. False for a request on the unix
// socket, which has none.
func SessionOf(r *http.Request) (SessionRef, bool) {
	a, ok := r.Context().Value(authKey{}).(*Auth)
	if !ok {
		return SessionRef{}, false
	}
	sum, ok := tokenHash(sessionToken(r))
	if !ok {
		return SessionRef{}, false
	}
	return SessionRef{ID: hex.EncodeToString(sum), auth: a, sum: sum}, true
}

// Live says whether the session still exists. Unlike a request, asking does
// not make it last longer.
func (s SessionRef) Live(ctx context.Context) (bool, error) {
	var created, seen int64
	err := s.auth.db.QueryRowContext(ctx, `SELECT created_at, seen_at FROM dashboard_sessions WHERE token_hash = ?`, s.sum).Scan(&created, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	now := s.auth.Now()
	return now.Sub(time.Unix(created, 0)) <= SessionMax && now.Sub(time.Unix(seen, 0)) <= SessionIdle, nil
}
