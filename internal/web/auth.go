// Package web serves the dashboard on the daemon's loopback HTTP address: the
// built React app at /, and the API under /v1 behind a password.
//
// The password is stored as an argon2id hash in the workspace database. A
// sign-in gets a random session token in an HttpOnly, SameSite=Strict cookie;
// the database keeps only the token's SHA-256, so a copy of the database does
// not sign anyone in. The unix socket (the CLI, the menu bar app) is not
// behind the password: only the user can open it.
package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/Phuzle/ferrybox/internal/cli"
	"github.com/Phuzle/ferrybox/internal/db"
)

// Domain is the dashboard's migration domain in the metadata database.
const Domain = "dashboard"

// Never edit a pushed migration: add a new version (see db.Migration).
var migrations = []db.Migration{
	{Version: 1, Name: "create dashboard password and sessions", SQL: `
		CREATE TABLE dashboard_password (
			id     INTEGER NOT NULL PRIMARY KEY CHECK (id = 1),
			hash   TEXT NOT NULL,
			set_at INTEGER NOT NULL
		) STRICT;
		CREATE TABLE dashboard_sessions (
			token_hash BLOB NOT NULL PRIMARY KEY,
			created_at INTEGER NOT NULL,
			seen_at    INTEGER NOT NULL
		) STRICT`},
}

func init() { db.Register(Domain, migrations...) }

// RegisterMigrations adds the dashboard migrations to r, for tests that open
// a database with their own registry.
func RegisterMigrations(r *db.Registry) { r.Register(Domain, migrations...) }

const (
	// MinPasswordLength and MaxPasswordLength bound the password, in
	// characters.
	MinPasswordLength = 8
	MaxPasswordLength = 256

	// SessionIdle signs a browser out after a week without a request;
	// SessionMax after 30 days whatever it does.
	SessionIdle = 7 * 24 * time.Hour
	SessionMax  = 30 * 24 * time.Hour

	// seenEvery is how often a session's seen_at is written: not on every
	// request.
	seenEvery = time.Minute

	// After maxFails wrong passwords in failWindow, Login refuses for the
	// rest of the window. The count is checked and updated while holding
	// the verify slot, so parallel requests cannot get past it.
	maxFails   = 5
	failWindow = time.Minute
)

// argon2id parameters for new hashes: RFC 9106's second recommended option.
// Verify reads them from the stored hash, so they can change later.
const (
	argonTime    = 3
	argonMemory  = 64 * 1024 // KiB
	argonThreads = 4
	argonKeyLen  = 32
	argonSaltLen = 16

	// maxArgonMemory caps the memory a stored hash may ask for: 1 GiB.
	maxArgonMemory = 1 << 20 // KiB
)

var (
	// ErrNoPassword is returned by Login before a password is set.
	ErrNoPassword = cli.Error("no dashboard password yet: run `%[1]s password`")
	// ErrWrongPassword is returned by Login for a wrong password.
	ErrWrongPassword = errors.New("wrong password")
	// ErrTooManyTries is returned by Login after too many wrong passwords.
	ErrTooManyTries = errors.New("too many wrong passwords: wait a minute")
	// ErrPasswordMoved is returned by changePassword when the password is not
	// the one that was checked any more.
	ErrPasswordMoved = errors.New("the password was changed somewhere else meanwhile: nothing was changed here")
)

// Auth checks the dashboard password and keeps sessions.
type Auth struct {
	db *sql.DB
	// Now is the clock; tests set it.
	Now func() time.Time

	// Log gets a warning for each wrong password and when the lockout
	// starts, so the user can see who keeps the dashboard locked. NewAuth
	// sets one that discards.
	Log *slog.Logger

	// verify lets one password check run at a time: one argon2 hash
	// (64 MiB), and the lockout's check-then-record. It must hold one.
	verify chan struct{}

	mu    sync.Mutex
	fails []time.Time // wrong passwords in the last failWindow, oldest first
}

// NewAuth returns an Auth on the workspace database.
func NewAuth(d *sql.DB) *Auth {
	return &Auth{db: d, Now: time.Now, Log: slog.New(slog.DiscardHandler), verify: make(chan struct{}, 1)}
}

type clientKey struct{}

// WithClient names who is signing in (the browser's address, say) for the
// failed-login log lines.
func WithClient(ctx context.Context, client string) context.Context {
	return context.WithValue(ctx, clientKey{}, client)
}

// CheckPassword says why a new password is not accepted, or nil.
func CheckPassword(pw string) error {
	n := utf8.RuneCountInString(pw)
	switch {
	case !utf8.ValidString(pw):
		return errors.New("the password is not valid UTF-8")
	case n < MinPasswordLength:
		return fmt.Errorf("the password needs at least %d characters", MinPasswordLength)
	case n > MaxPasswordLength:
		return fmt.Errorf("the password can have at most %d characters", MaxPasswordLength)
	}
	return nil
}

// SetPassword sets or changes the password and signs out every session.
func (a *Auth) SetPassword(ctx context.Context, pw string) error {
	if err := CheckPassword(pw); err != nil {
		return err
	}
	hash, err := hashPassword(pw)
	if err != nil {
		return err
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO dashboard_password (id, hash, set_at) VALUES (1, ?, ?)
		ON CONFLICT (id) DO UPDATE SET hash = excluded.hash, set_at = excluded.set_at`, hash, a.Now().Unix()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM dashboard_sessions`); err != nil {
		return err
	}
	return tx.Commit()
}

// PasswordSet says whether a password has been set.
func (a *Auth) PasswordSet(ctx context.Context) (bool, error) {
	_, err := a.storedHash(ctx)
	if errors.Is(err, ErrNoPassword) {
		return false, nil
	}
	return err == nil, err
}

func (a *Auth) storedHash(ctx context.Context) (string, error) {
	var hash string
	err := a.db.QueryRowContext(ctx, `SELECT hash FROM dashboard_password WHERE id = 1`).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNoPassword
	}
	return hash, err
}

// Login checks pw and returns a new session token.
func (a *Auth) Login(ctx context.Context, pw string) (string, error) {
	hash, ok, err := a.check(ctx, pw)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrWrongPassword
	}

	token, sum, err := newToken()
	if err != nil {
		return "", err
	}
	now := a.Now()
	// Drop sessions that have run out, so the table does not grow.
	if _, err := a.db.ExecContext(ctx, `DELETE FROM dashboard_sessions WHERE created_at < ? OR seen_at < ?`,
		now.Add(-SessionMax).Unix(), now.Add(-SessionIdle).Unix()); err != nil {
		return "", err
	}
	// Only while the password is still the one just checked: a sign-in that
	// overlaps a change of the password must not outlive the change.
	res, err := a.db.ExecContext(ctx, `INSERT INTO dashboard_sessions (token_hash, created_at, seen_at)
		SELECT ?, ?, ? WHERE EXISTS (SELECT 1 FROM dashboard_password WHERE hash = ?)`,
		sum, now.Unix(), now.Unix(), hash)
	if err != nil {
		return "", err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return "", errors.Join(err, ErrWrongPassword)
	}
	return token, nil
}

// changePassword replaces the password whose hash is old (from check) with pw.
// In the same step it ends every session and starts a new one for the browser
// that asked, which had session token mine: a copy of its old cookie is worth
// nothing afterwards either. others is how many other browsers it signed out.
// It never sets a first password: without old, it changes nothing.
func (a *Auth) changePassword(ctx context.Context, old, pw, mine string) (token string, others int, err error) {
	if err := CheckPassword(pw); err != nil {
		return "", 0, err
	}
	hash, err := hashPassword(pw)
	if err != nil {
		return "", 0, err
	}
	token, sum, err := newToken()
	if err != nil {
		return "", 0, err
	}
	now := a.Now()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE dashboard_password SET hash = ?, set_at = ? WHERE id = 1 AND hash = ?`, hash, now.Unix(), old)
	if err != nil {
		return "", 0, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return "", 0, errors.Join(err, ErrPasswordMoved)
	}
	if others, err = a.countOthers(ctx, tx, mine); err != nil {
		return "", 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM dashboard_sessions`); err != nil {
		return "", 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO dashboard_sessions (token_hash, created_at, seen_at) VALUES (?, ?, ?)`,
		sum, now.Unix(), now.Unix()); err != nil {
		return "", 0, err
	}
	return token, others, tx.Commit()
}

// Others is how many live sessions there are besides mine's.
func (a *Auth) Others(ctx context.Context, mine string) (int, error) {
	return a.countOthers(ctx, a.db, mine)
}

func (a *Auth) countOthers(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, mine string) (n int, err error) {
	sum, _ := tokenHash(mine)
	now := a.Now()
	err = q.QueryRowContext(ctx, `SELECT count(*) FROM dashboard_sessions WHERE token_hash IS NOT ? AND created_at >= ? AND seen_at >= ?`,
		sum, now.Add(-SessionMax).Unix(), now.Add(-SessionIdle).Unix()).Scan(&n)
	return n, err
}

// EndOthers ends every session but mine's, and says how many were live.
func (a *Auth) EndOthers(ctx context.Context, mine string) (int, error) {
	sum, ok := tokenHash(mine)
	if !ok {
		return 0, errors.New("no session to keep")
	}
	n, err := a.Others(ctx, mine)
	if err != nil {
		return 0, err
	}
	_, err = a.db.ExecContext(ctx, `DELETE FROM dashboard_sessions WHERE token_hash IS NOT ?`, sum)
	return n, err
}

// Session says whether token is a live session, and marks it as seen.
func (a *Auth) Session(ctx context.Context, token string) (bool, error) {
	sum, ok := tokenHash(token)
	if !ok {
		return false, nil
	}
	var created, seen int64
	err := a.db.QueryRowContext(ctx, `SELECT created_at, seen_at FROM dashboard_sessions WHERE token_hash = ?`, sum).Scan(&created, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	now := a.Now()
	if now.Sub(time.Unix(created, 0)) > SessionMax || now.Sub(time.Unix(seen, 0)) > SessionIdle {
		_, err := a.db.ExecContext(ctx, `DELETE FROM dashboard_sessions WHERE token_hash = ?`, sum)
		return false, err
	}
	if now.Sub(time.Unix(seen, 0)) >= seenEvery {
		if _, err := a.db.ExecContext(ctx, `UPDATE dashboard_sessions SET seen_at = ? WHERE token_hash = ?`, now.Unix(), sum); err != nil {
			return false, err
		}
	}
	return true, nil
}

// Logout ends the session token names. An unknown token is not an error.
func (a *Auth) Logout(ctx context.Context, token string) error {
	sum, ok := tokenHash(token)
	if !ok {
		return nil
	}
	_, err := a.db.ExecContext(ctx, `DELETE FROM dashboard_sessions WHERE token_hash = ?`, sum)
	return err
}

// check says whether pw is the password, or ErrTooManyTries. hash is the stored
// hash it was checked against.
//
// The lockout is checked again after taking the verify slot, and a wrong
// password is recorded before giving it back. With one slot, the checks run
// one after another, so at most maxFails are checked in any failWindow
// however many requests arrive at once. The check before waiting only spares
// requests a wait that would end in a refusal.
func (a *Auth) check(ctx context.Context, pw string) (hash string, ok bool, err error) {
	if a.locked() {
		return "", false, ErrTooManyTries
	}
	if hash, err = a.storedHash(ctx); err != nil {
		return "", false, err
	}
	if len(pw) > 4*MaxPasswordLength {
		pw = "" // no need to hash a huge string to know it is wrong
	}
	select {
	case a.verify <- struct{}{}:
	case <-ctx.Done():
		return "", false, ctx.Err()
	}
	defer func() { <-a.verify }()
	if a.locked() {
		return "", false, ErrTooManyTries
	}
	ok, err = verifyPassword(hash, pw)
	if err == nil && !ok {
		a.addFail(ctx)
	}
	return hash, ok, err
}

// locked says whether the window has had maxFails wrong passwords.
func (a *Auth) locked() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	cut := a.Now().Add(-failWindow)
	i := 0
	for i < len(a.fails) && a.fails[i].Before(cut) {
		i++
	}
	a.fails = a.fails[i:]
	return len(a.fails) >= maxFails
}

// addFail records a wrong password and logs it, and the lockout once when
// it starts. Refused requests are not logged, so a flood of them cannot fill
// the log.
func (a *Auth) addFail(ctx context.Context) {
	a.mu.Lock()
	a.fails = append(a.fails, a.Now())
	n := len(a.fails)
	a.mu.Unlock()
	client, _ := ctx.Value(clientKey{}).(string)
	a.Log.Warn("dashboard sign-in: wrong password", "client", client, "fails", n, "window", failWindow.String())
	if n == maxFails {
		a.Log.Warn("dashboard sign-in locked: too many wrong passwords", "client", client, "for", failWindow.String())
	}
}

// tokenBytes is the size of a session token before base64.
const tokenBytes = 32

func newToken() (token string, sum []byte, err error) {
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	s := sha256.Sum256([]byte(token))
	return token, s[:], nil
}

// tokenHash is what the database keeps of a token. Strings that cannot be a
// token are refused without a query.
func tokenHash(token string) ([]byte, bool) {
	if b, err := base64.RawURLEncoding.DecodeString(token); err != nil || len(b) != tokenBytes {
		return nil, false
	}
	s := sha256.Sum256([]byte(token))
	return s[:], true
}

// hashPassword returns pw's argon2id hash in the PHC string format:
// $argon2id$v=19$m=65536,t=3,p=4$<salt>$<hash>.
func hashPassword(pw string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// verifyPassword checks pw against a hash from hashPassword.
func verifyPassword(hash, pw string) (bool, error) {
	bad := cli.Error("the stored dashboard password hash is damaged: set it again with `%[1]s password`")
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != "v="+strconv.Itoa(argon2.Version) {
		return false, bad
	}
	var m, t uint32
	var p uint8
	if n, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || n != 3 || t == 0 || p == 0 || m < 8*uint32(p) || m > maxArgonMemory || t > 64 {
		return false, bad
	}
	b64 := base64.RawStdEncoding
	salt, err1 := b64.DecodeString(parts[4])
	want, err2 := b64.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(salt) < 8 || len(want) < 16 || len(want) > 64 {
		return false, bad
	}
	got := argon2.IDKey([]byte(pw), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}
