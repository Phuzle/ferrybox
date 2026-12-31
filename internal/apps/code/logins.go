package code

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// Login is the record of a registry's login, as the routes give it: never
// with its token.
type Login struct {
	ID       int64  `json:"id"`
	Registry string `json:"registry"`
	Username string `json:"username"`
	// Expires is the token's last day (2027-03-01); "" when not told.
	Expires string    `json:"expires,omitempty"`
	Added   time.Time `json:"added"`
	State   string    `json:"state"` // ok, soon (EndsSoon) or ended
}

// Login states.
const (
	LoginOK    = "ok"
	LoginSoon  = "soon"
	LoginEnded = "ended"
)

// EndsSoon is how long before its end a login is told of.
const EndsSoon = 14 * 24 * time.Hour

// LoginSecretID is the secret store id of login id's token.
func LoginSecretID(installation string, id int64) string {
	return fmt.Sprintf("app-login:%s:%d", installation, id)
}

// loginState: a token works through its last day.
func loginState(expires string, now time.Time) string {
	day, err := time.ParseInLocation(time.DateOnly, expires, now.Location())
	switch end := day.AddDate(0, 0, 1); {
	case err != nil:
		return LoginOK
	case !now.Before(end):
		return LoginEnded
	case !now.Before(end.Add(-EndsSoon)):
		return LoginSoon
	}
	return LoginOK
}

const loginColumns = `id, registry, username, expires, added_at`

func (s *Service) scanLogin(row interface{ Scan(...any) error }) (Login, error) {
	var l Login
	var added string
	if err := row.Scan(&l.ID, &l.Registry, &l.Username, &l.Expires, &added); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = apps.ErrNotFound
		}
		return Login{}, err
	}
	l.Added, _ = time.Parse(time.RFC3339Nano, added)
	l.State = loginState(l.Expires, s.now())
	return l, nil
}

func (s *Service) logins(ctx context.Context, st *apps.Store) ([]Login, error) {
	rows, err := st.DB.QueryContext(ctx, `SELECT `+loginColumns+` FROM apps_registry_logins ORDER BY registry`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Login
	for rows.Next() {
		l, err := s.scanLogin(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, l)
	}
	return list, rows.Err()
}

// Login gives the login for registry with its token: for the registry itself
// and for a deployment's pulls (apps.Registry.Logins), never for an answer.
func (s *Service) Login(ctx context.Context, registry string) (apps.Login, bool, error) {
	st := s.Apps.Store()
	if st == nil {
		return apps.Login{}, false, nil
	}
	l, err := s.scanLogin(st.DB.QueryRowContext(ctx, `SELECT `+loginColumns+` FROM apps_registry_logins WHERE registry = ?`, registry))
	if errors.Is(err, apps.ErrNotFound) {
		return apps.Login{}, false, nil
	}
	if err != nil {
		return apps.Login{}, false, err
	}
	inst, err := st.Installation(ctx)
	if err != nil {
		return apps.Login{}, false, err
	}
	token, err := st.Secrets.Get(LoginSecretID(inst, l.ID))
	if errors.Is(err, store.ErrNotFound) {
		return apps.Login{}, false, errors.New("its token is not in this Mac's secret store any more: save the login again")
	}
	if err != nil {
		return apps.Login{}, false, err
	}
	defer store.Wipe(token)
	return apps.Login{Username: l.Username, Password: string(token)}, true, nil
}

var errHasLogin = errors.New("there is a login already")

// saveLogin keeps l and its token, in place of the registry's old login when
// replace is set. The old token goes from the secret store.
func (s *Service) saveLogin(ctx context.Context, st *apps.Store, l Login, token string, replace bool) (Login, error) {
	inst, err := st.Installation(ctx)
	if err != nil {
		return Login{}, err
	}
	tx, err := st.DB.BeginTx(ctx, nil)
	if err != nil {
		return Login{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var old int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM apps_registry_logins WHERE registry = ?`, l.Registry).Scan(&old)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return Login{}, err
	case !replace:
		return Login{}, errHasLogin
	default:
		if err := dropLogin(ctx, tx, inst, old); err != nil {
			return Login{}, err
		}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO apps_registry_logins (registry, username, expires, added_at) VALUES (?, ?, ?, ?)`,
		l.Registry, l.Username, l.Expires, s.now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return Login{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Login{}, err
	}
	secret := LoginSecretID(inst, id)
	if err := st.Secrets.Put(secret, []byte(token)); err != nil {
		return Login{}, fmt.Errorf("the secret store did not take the token: %w", err)
	}
	if err := tx.Commit(); err != nil {
		_ = st.Secrets.Delete(secret)
		return Login{}, err
	}
	s.Apps.Images().Forget()
	if err := st.SweepGoneSecrets(ctx); err != nil {
		return Login{}, err
	}
	return s.scanLogin(st.DB.QueryRowContext(ctx, `SELECT `+loginColumns+` FROM apps_registry_logins WHERE id = ?`, id))
}

// dropLogin removes the row and lists its token as gone, for the sweep.
func dropLogin(ctx context.Context, tx *sql.Tx, inst string, id int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM apps_registry_logins WHERE id = ?`, id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO apps_secrets_gone (id) VALUES (?)`, LoginSecretID(inst, id))
	return err
}

func (s *Service) forgetLogin(ctx context.Context, st *apps.Store, id int64) error {
	inst, err := st.Installation(ctx)
	if err != nil {
		return err
	}
	tx, err := st.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := dropLogin(ctx, tx, inst, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.Apps.Images().Forget()
	return st.SweepGoneSecrets(ctx)
}

// tellEnds tells of each login once when its end is near, and once when it
// has ended.
func (s *Service) tellEnds(ctx context.Context) error {
	st := s.Apps.Store()
	if st == nil || s.Notify == nil {
		return nil
	}
	list, err := s.logins(ctx, st)
	if err != nil {
		return err
	}
	for _, l := range list {
		if l.State == LoginOK {
			continue
		}
		var told string
		if err := st.DB.QueryRowContext(ctx, `SELECT told FROM apps_registry_logins WHERE id = ?`, l.ID).Scan(&told); err != nil || told == l.State {
			continue
		}
		ev := notify.Event{Kind: notify.AppsLoginExpiring, Severity: notify.Warning, Key: fmt.Sprintf("login:%d", l.ID), Link: "/apps/code",
			Title: fmt.Sprintf("The image login for %s ends on %s", l.Registry, l.Expires),
			Body:  "Make a new token and save it before then: deployments of private images need it."}
		if l.State == LoginEnded {
			ev.Severity, ev.Title = notify.Error, fmt.Sprintf("The image login for %s has ended", l.Registry)
			ev.Body = "Make a new token and save it: deployments of private images fail until then. What runs goes on running."
		}
		if err := s.Notify.Post(ctx, ev); err != nil {
			return err
		}
		if _, err := st.DB.ExecContext(ctx, `UPDATE apps_registry_logins SET told = ? WHERE id = ?`, l.State, l.ID); err != nil {
			return err
		}
	}
	return nil
}

// ---- Routes

func (s *Service) listLogins(w http.ResponseWriter, r *http.Request) {
	st := s.store(w)
	if st == nil {
		return
	}
	list, err := s.logins(r.Context(), st)
	if err != nil {
		apps.WriteError(w, http.StatusInternalServerError, "", err.Error())
		return
	}
	apps.WriteJSON(w, http.StatusOK, struct {
		Logins []Login `json:"logins"`
	}{list})
}

// newLogin is the body of POST registry-logins.
type newLogin struct {
	Registry string `json:"registry"`
	Username string `json:"username"`
	Token    string `json:"token"`
	Expires  string `json:"expires"`
	Replace  bool   `json:"replace"`
}

// check says what is wrong with n, never with its token in it.
func (n *newLogin) check(now time.Time) error {
	var err error
	if n.Registry, err = apps.NormalRegistry(n.Registry); err != nil {
		return err
	}
	n.Username, n.Token = strings.TrimSpace(n.Username), strings.TrimSpace(n.Token)
	bad := func(s string, most int) bool {
		return s == "" || len(s) > most || strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || r == unicode.ReplacementChar })
	}
	switch {
	case bad(n.Username, 200) || strings.Contains(n.Username, ":"):
		return errors.New("type the user name you sign in to the registry with")
	case bad(n.Token, 4000):
		return errors.New("paste the token: it is one line")
	case n.Expires == "":
		return nil
	}
	if _, err := time.Parse(time.DateOnly, n.Expires); err != nil {
		return errors.New("write the end date like 2027-03-01")
	}
	if loginState(n.Expires, now) == LoginEnded {
		return errors.New("that end date has passed: make a new token")
	}
	return nil
}

func (s *Service) addLogin(w http.ResponseWriter, r *http.Request) {
	if !s.unlocked(w, r, "To save a token, type your dashboard password.") {
		return
	}
	st := s.store(w)
	if st == nil {
		return
	}
	var n newLogin
	if !readBody(w, r, &n) {
		return
	}
	if err := n.check(s.now()); err != nil {
		apps.WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !n.Replace {
		var id int64
		if err := st.DB.QueryRowContext(r.Context(), `SELECT id FROM apps_registry_logins WHERE registry = ?`, n.Registry).Scan(&id); err == nil {
			hasLogin(w, n.Registry)
			return
		}
	}
	// A login that does not work is told now, not in the middle of a
	// deployment.
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	err := s.Apps.Images().CheckLogin(ctx, n.Registry, apps.Login{Username: n.Username, Password: n.Token})
	switch {
	case errors.Is(err, apps.ErrNeedsLogin):
		apps.WriteError(w, http.StatusBadRequest, "login_refused", fmt.Sprintf("%s does not take this user name and token. Nothing was saved.", n.Registry))
		return
	case err != nil:
		apps.WriteError(w, http.StatusBadGateway, "no_answer", fmt.Sprintf("%s could not be asked about this login: %v. Nothing was saved.", n.Registry, err))
		return
	}
	l, err := s.saveLogin(r.Context(), st, Login{Registry: n.Registry, Username: n.Username, Expires: n.Expires}, n.Token, n.Replace)
	switch {
	case errors.Is(err, errHasLogin):
		hasLogin(w, n.Registry)
	case err != nil:
		apps.WriteError(w, http.StatusInternalServerError, "", err.Error())
	default:
		apps.WriteJSON(w, http.StatusCreated, l)
	}
}

func hasLogin(w http.ResponseWriter, registry string) {
	apps.WriteError(w, http.StatusConflict, "exists", fmt.Sprintf("There is a login for %s already. Docker keeps one for each registry: a new one takes its place.", registry))
}

func (s *Service) removeLogin(w http.ResponseWriter, r *http.Request) {
	st := s.store(w)
	if st == nil {
		return
	}
	id, err := pathID(r)
	var l Login
	if err == nil {
		l, err = s.scanLogin(st.DB.QueryRowContext(r.Context(), `SELECT `+loginColumns+` FROM apps_registry_logins WHERE id = ?`, id))
	}
	if errors.Is(err, apps.ErrNotFound) {
		apps.WriteError(w, http.StatusNotFound, "not_found", "There is no such login.")
		return
	}
	if err != nil {
		apps.WriteError(w, http.StatusInternalServerError, "", err.Error())
		return
	}
	if !s.confirmed(w, r, fmt.Sprintf("remove login %d", id), fmt.Sprintf("Remove the login for %s? Its private images can't be deployed until you save another. What runs goes on running.", l.Registry)) {
		return
	}
	if err := s.forgetLogin(r.Context(), st, id); err != nil {
		apps.WriteError(w, http.StatusInternalServerError, "", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
