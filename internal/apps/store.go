package apps

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// Errors of the store, besides those in types.go. Test with errors.Is.
var (
	// ErrNotFound: no such app, environment, version, deployment, domain or
	// host.
	ErrNotFound = errors.New("not found")
	// ErrTaken: an app, environment or domain of that name exists.
	ErrTaken = errors.New("that name is in use")
)

// Store keeps Apps' record in the metadata database (the apps tables) and
// its secrets in the secret store. Every part uses this one; the engine
// writes, the routes read. It is safe for concurrent use.
//
// What it never does: talk to a host. It also never stores a secret value
// in a table, and never gives one out except through Values and Reveal.
type Store struct {
	DB *sql.DB
	// Secrets holds secret variables (EnvSecretID) and the password hashes
	// in front of domains (AuthSecretID, written by part 5).
	Secrets store.Store
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	mu sync.Mutex // around SaveVariables

	instMu sync.Mutex
	inst   string // Installation, once read
}

type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func tsp(t *time.Time) any {
	if t == nil {
		return nil
	}
	return ts(*t)
}

func pt(s string) time.Time { t, _ := time.Parse(time.RFC3339Nano, s); return t }

func ptp(s sql.NullString) *time.Time {
	if !s.Valid {
		return nil
	}
	t := pt(s.String)
	return &t
}

// js is v as JSON; nil slices become [] so that the columns stay arrays.
func js(v any) string {
	b, _ := json.Marshal(v)
	if string(b) == "null" {
		return "[]"
	}
	return string(b)
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func randomRun() string {
	var b [8]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// tx runs f in a write transaction.
func (s *Store) tx(ctx context.Context, f func(tx *sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("apps: %w", err)
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("apps: %w", err)
	}
	return nil
}

func notFound(what string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s", ErrNotFound, what)
	}
	return fmt.Errorf("apps: %s: %w", what, err)
}

// ---- Apps and services

// CreateApp makes app a (Name, Title, Source, BuildOn, Services), its
// DefaultEnvironment on host, and gives it back as stored.
func (s *Store) CreateApp(ctx context.Context, a App, host string) (App, error) {
	if err := CheckAppName(a.Name); err != nil {
		return App{}, err
	}
	if err := checkServices(a.Services); err != nil {
		return App{}, err
	}
	if host == "" {
		return App{}, ErrOneHost
	}
	if a.Title == "" {
		a.Title = a.Name
	}
	now := s.now()
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM apps_apps WHERE name = ?`, a.Name).Scan(new(int)); err == nil {
			return fmt.Errorf("%w: app %q", ErrTaken, a.Name)
		}
		src, _ := json.Marshal(a.Source)
		res, err := tx.ExecContext(ctx, `INSERT INTO apps_apps (name, title, source, build_on, created_at) VALUES (?, ?, ?, ?, ?)`,
			a.Name, a.Title, string(src), a.BuildOn, ts(now))
		if err != nil {
			return fmt.Errorf("apps: %w", err)
		}
		id, _ := res.LastInsertId()
		if err := insertServices(ctx, tx, id, a.Services); err != nil {
			return err
		}
		_, err = insertEnvironment(ctx, tx, id, DefaultEnvironment, host, now)
		return err
	})
	if err != nil {
		return App{}, err
	}
	return s.App(ctx, a.Name)
}

func insertServices(ctx context.Context, q querier, app int64, services []Service) error {
	for _, v := range services {
		_, err := q.ExecContext(ctx, `INSERT INTO apps_services (app_id, name, kind, port, parallel, volumes, runtime, path, env)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			app, v.Name, string(v.Kind), v.Port, b2i(v.Parallel), js(v.Volumes), string(v.Runtime), v.Path, js(v.Env))
		if err != nil {
			return fmt.Errorf("apps: service %q: %w", v.Name, err)
		}
	}
	return nil
}

// Apps gives every app, by name, with its environments (hosts, domains,
// last deployment). host, when not "", keeps the apps with an environment
// there.
func (s *Store) Apps(ctx context.Context, host string) ([]App, error) {
	q := `SELECT name FROM apps_apps ORDER BY name`
	args := []any{}
	if host != "" {
		q = `SELECT DISTINCT a.name FROM apps_apps a
			JOIN apps_environments e ON e.app_id = a.id
			JOIN apps_environment_hosts h ON h.environment_id = e.id
			WHERE h.host = ? ORDER BY a.name`
		args = append(args, host)
	}
	names, err := strings1(ctx, s.DB, q, args...)
	if err != nil {
		return nil, err
	}
	out := []App{}
	for _, n := range names {
		a, err := s.App(ctx, n)
		if errors.Is(err, ErrNotFound) {
			continue // removed meanwhile
		}
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

func strings1(ctx context.Context, q querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("apps: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("apps: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// App gives one app with its services and environments.
func (s *Store) App(ctx context.Context, name string) (App, error) {
	var a App
	var src, created string
	err := s.DB.QueryRowContext(ctx, `SELECT id, name, title, source, build_on, created_at FROM apps_apps WHERE name = ?`, name).
		Scan(&a.ID, &a.Name, &a.Title, &src, &a.BuildOn, &created)
	if err != nil {
		return App{}, notFound("app "+strconv.Quote(name), err)
	}
	json.Unmarshal([]byte(src), &a.Source)
	a.Created = pt(created)
	if a.Services, err = s.services(ctx, a.ID); err != nil {
		return App{}, err
	}
	ids, err := strings1(ctx, s.DB, `SELECT name FROM apps_environments WHERE app_id = ? ORDER BY id`, a.ID)
	if err != nil {
		return App{}, err
	}
	a.Environments = []Environment{}
	for _, e := range ids {
		env, err := s.Environment(ctx, a.Name, e)
		if err != nil {
			return App{}, err
		}
		a.Environments = append(a.Environments, env)
	}
	return a, nil
}

func (s *Store) services(ctx context.Context, app int64) ([]Service, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT name, kind, port, parallel, volumes, runtime, path, env
		FROM apps_services WHERE app_id = ? ORDER BY name`, app)
	if err != nil {
		return nil, fmt.Errorf("apps: %w", err)
	}
	defer rows.Close()
	out := []Service{}
	for rows.Next() {
		var v Service
		var parallel int
		var vols, env string
		if err := rows.Scan(&v.Name, &v.Kind, &v.Port, &parallel, &vols, &v.Runtime, &v.Path, &env); err != nil {
			return nil, fmt.Errorf("apps: %w", err)
		}
		v.Parallel = parallel == 1
		json.Unmarshal([]byte(vols), &v.Volumes)
		json.Unmarshal([]byte(env), &v.Env)
		out = append(out, v)
	}
	return out, rows.Err()
}

// UpdateApp saves a's Title and BuildOn. The name never changes.
func (s *Store) UpdateApp(ctx context.Context, a App) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE apps_apps SET title = ?, build_on = ? WHERE name = ?`, a.Title, a.BuildOn, a.Name)
	return rowsOrNotFound(res, err, "app "+strconv.Quote(a.Name))
}

// SetSource changes where an app's next versions come from. Those there are
// keep what they were made from.
func (s *Store) SetSource(ctx context.Context, app string, ref SourceRef) error {
	b, err := json.Marshal(ref)
	if err != nil {
		return fmt.Errorf("apps: %w", err)
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE apps_apps SET source = ? WHERE name = ?`, string(b), app)
	return rowsOrNotFound(res, err, "app "+strconv.Quote(app))
}

func rowsOrNotFound(res sql.Result, err error, what string) error {
	if err != nil {
		return fmt.Errorf("apps: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: %s", ErrNotFound, what)
	}
	return nil
}

// SetServices replaces an app's services as they are set now. Versions keep
// their own.
func (s *Store) SetServices(ctx context.Context, app string, services []Service) error {
	if err := checkServices(services); err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		id, err := appID(ctx, tx, app)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM apps_services WHERE app_id = ?`, id); err != nil {
			return fmt.Errorf("apps: %w", err)
		}
		return insertServices(ctx, tx, id, services)
	})
}

func appID(ctx context.Context, q querier, app string) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT id FROM apps_apps WHERE name = ?`, app).Scan(&id)
	if err != nil {
		return 0, notFound("app "+strconv.Quote(app), err)
	}
	return id, nil
}

// DeleteApp removes an app's record with all its environments, and their
// secrets. What runs on hosts is the engine's to remove first.
func (s *Store) DeleteApp(ctx context.Context, name string) error {
	inst, err := s.Installation(ctx)
	if err != nil {
		return err
	}
	var gone []string
	err = s.tx(ctx, func(tx *sql.Tx) error {
		var envs, domains []int64
		id, err := appID(ctx, tx, name)
		if err != nil {
			return err
		}
		if envs, err = ints(ctx, tx, `SELECT id FROM apps_environments WHERE app_id = ?`, id); err != nil {
			return err
		}
		if domains, err = ints(ctx, tx, `SELECT d.id FROM apps_domains d JOIN apps_environments e ON e.id = d.environment_id WHERE e.app_id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM apps_certificates WHERE domain IN (SELECT d.name FROM apps_domains d
			JOIN apps_environments e ON e.id = d.environment_id WHERE e.app_id = ?)`, id); err != nil {
			return fmt.Errorf("apps: %w", err)
		}
		if gone, err = markGone(ctx, tx, inst, envs, domains); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM apps_apps WHERE id = ?`, id); err != nil {
			return fmt.Errorf("apps: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.forgetSecrets(ctx, gone)
}

func ints(ctx context.Context, q querier, query string, args ...any) ([]int64, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("apps: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("apps: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// markGone lists in apps_secrets_gone every secret id the environments and
// domains may hold: each revision up to the environment's current one and
// the next (a save that failed after the secret store took it), and each
// domain's password hash. It runs in the transaction that deletes their
// rows, before the delete, and never calls the secret store.
func markGone(ctx context.Context, tx *sql.Tx, inst string, envs, domains []int64) ([]string, error) {
	var ids []string
	for _, e := range envs {
		var rev int
		if err := tx.QueryRowContext(ctx, `SELECT variables_revision FROM apps_environments WHERE id = ?`, e).Scan(&rev); err != nil {
			return nil, fmt.Errorf("apps: %w", err)
		}
		for r := 1; r <= rev+1; r++ {
			ids = append(ids, EnvSecretID(inst, e, r))
		}
	}
	for _, d := range domains {
		ids = append(ids, AuthSecretID(inst, d))
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO apps_secrets_gone (id) VALUES (?)`, id); err != nil {
			return nil, fmt.Errorf("apps: %w", err)
		}
	}
	return ids, nil
}

// forgetSecrets deletes ids from the secret store, after the transaction
// that listed them in apps_secrets_gone, and takes each one deleted (or
// already gone) off that list. What fails stays listed for
// SweepGoneSecrets.
func (s *Store) forgetSecrets(ctx context.Context, ids []string) error {
	var done []string
	var errs []error
	for _, id := range ids {
		if s.Secrets != nil {
			if err := s.Secrets.Delete(id); err != nil && !errors.Is(err, store.ErrNotFound) {
				errs = append(errs, err)
				continue
			}
		}
		done = append(done, id)
	}
	if err := s.ClearGoneSecrets(ctx, done); err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return fmt.Errorf("apps: secrets: %w", errors.Join(errs...))
	}
	return nil
}

// GoneSecrets gives the secret store ids whose rows were removed and that
// the secret store has not yet deleted, sorted.
func (s *Store) GoneSecrets(ctx context.Context) ([]string, error) {
	return strings1(ctx, s.DB, `SELECT id FROM apps_secrets_gone ORDER BY id`)
}

// ClearGoneSecrets takes ids off the list, once the secret store has
// deleted them (or never had them).
func (s *Store) ClearGoneSecrets(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `DELETE FROM apps_secrets_gone WHERE id = ?`, id); err != nil {
				return fmt.Errorf("apps: %w", err)
			}
		}
		return nil
	})
}

// SweepGoneSecrets deletes from the secret store what GoneSecrets lists,
// and nothing else: other workspaces share the secret store.
func (s *Store) SweepGoneSecrets(ctx context.Context) error {
	ids, err := s.GoneSecrets(ctx)
	if err != nil {
		return err
	}
	return s.forgetSecrets(ctx, ids)
}

// ---- Environments

func insertEnvironment(ctx context.Context, q querier, app int64, name, host string, now time.Time) (int64, error) {
	res, err := q.ExecContext(ctx, `INSERT INTO apps_environments (app_id, name, updates, rehearsal, created_at) VALUES (?, ?, ?, '{}', ?)`,
		app, name, string(UpdateTell), ts(now))
	if err != nil {
		return 0, fmt.Errorf("apps: %w", err)
	}
	id, _ := res.LastInsertId()
	if _, err := q.ExecContext(ctx, `INSERT INTO apps_environment_hosts (environment_id, host, position) VALUES (?, ?, 0)`, id, host); err != nil {
		return 0, fmt.Errorf("apps: %w", err)
	}
	return id, nil
}

// AddEnvironment makes environment name of app on host.
func (s *Store) AddEnvironment(ctx context.Context, app, name, host string) (Environment, error) {
	if err := CheckEnvironmentName(name); err != nil {
		return Environment{}, err
	}
	if host == "" {
		return Environment{}, ErrOneHost
	}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		id, err := appID(ctx, tx, app)
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM apps_environments WHERE app_id = ? AND name = ?`, id, name).Scan(new(int)); err == nil {
			return fmt.Errorf("%w: environment %q of %q", ErrTaken, name, app)
		}
		_, err = insertEnvironment(ctx, tx, id, name, host, s.now())
		return err
	})
	if err != nil {
		return Environment{}, err
	}
	return s.Environment(ctx, app, name)
}

// EnvironmentID gives the id of app's environment env.
func (s *Store) EnvironmentID(ctx context.Context, app, env string) (int64, error) {
	var id int64
	err := s.DB.QueryRowContext(ctx, `SELECT e.id FROM apps_environments e JOIN apps_apps a ON a.id = e.app_id
		WHERE a.name = ? AND e.name = ?`, app, env).Scan(&id)
	if err != nil {
		return 0, notFound(fmt.Sprintf("environment %q of %q", env, app), err)
	}
	return id, nil
}

// Environment gives app's environment env with its hosts, domains and last
// deployment.
func (s *Store) Environment(ctx context.Context, app, env string) (Environment, error) {
	var e Environment
	var updates, rehearsal, created string
	var proxyErr, stopped sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT e.id, a.name, e.name, e.current, e.variables_revision, e.updates, e.rehearsal, e.proxy_error, e.stopped_at, e.created_at
		FROM apps_environments e JOIN apps_apps a ON a.id = e.app_id WHERE a.name = ? AND e.name = ?`, app, env).
		Scan(&e.ID, &e.App, &e.Name, &e.Current, &e.Variables, &updates, &rehearsal, &proxyErr, &stopped, &created)
	if err != nil {
		return Environment{}, notFound(fmt.Sprintf("environment %q of %q", env, app), err)
	}
	e.Updates, e.ProxyError, e.Stopped = UpdateMode(updates), proxyErr.String, stopped.Valid
	json.Unmarshal([]byte(rehearsal), &e.Rehearsal)
	e.Created = pt(created)
	hosts, err := strings1(ctx, s.DB, `SELECT host FROM apps_environment_hosts WHERE environment_id = ? ORDER BY position, host`, e.ID)
	if err != nil {
		return Environment{}, err
	}
	e.Hosts = []HostRef{}
	for _, h := range hosts {
		e.Hosts = append(e.Hosts, HostRef{Host: h})
	}
	if e.Domains, err = s.domains(ctx, e.ID); err != nil {
		return Environment{}, err
	}
	var last int64
	switch err := s.DB.QueryRowContext(ctx, `SELECT MAX(id) FROM apps_deployments WHERE environment_id = ?`, e.ID).Scan(&sqlNullInt{&last}); {
	case err != nil:
		return Environment{}, fmt.Errorf("apps: %w", err)
	case last > 0:
		d, err := s.Deployment(ctx, last)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return Environment{}, err
		}
		if err == nil {
			e.Deployment = &d
		}
	}
	return e, nil
}

// sqlNullInt scans a NULL as 0.
type sqlNullInt struct{ p *int64 }

func (n *sqlNullInt) Scan(v any) error {
	var x sql.NullInt64
	if err := x.Scan(v); err != nil {
		return err
	}
	*n.p = x.Int64
	return nil
}

// SetHosts sets the hosts an environment runs on: exactly one for now
// (ErrOneHost otherwise).
func (s *Store) SetHosts(ctx context.Context, environment int64, hosts []HostRef) error {
	if len(hosts) != 1 || hosts[0].Host == "" {
		return ErrOneHost
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM apps_environment_hosts WHERE environment_id = ?`, environment); err != nil {
			return fmt.Errorf("apps: %w", err)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO apps_environment_hosts (environment_id, host, position) VALUES (?, ?, 0)`, environment, hosts[0].Host)
		if err != nil {
			return notFound("environment", err)
		}
		return nil
	})
}

// UpdateEnvironment saves an environment's Updates and Rehearsal.
func (s *Store) UpdateEnvironment(ctx context.Context, environment int64, updates UpdateMode, rehearsal Rehearsal) error {
	switch updates {
	case UpdateTell, UpdateDeploy:
	default:
		return fmt.Errorf("apps: updates must be %q or %q", UpdateTell, UpdateDeploy)
	}
	r, _ := json.Marshal(rehearsal)
	res, err := s.DB.ExecContext(ctx, `UPDATE apps_environments SET updates = ?, rehearsal = ? WHERE id = ?`, string(updates), string(r), environment)
	return rowsOrNotFound(res, err, "environment")
}

// SetProxyError records that loading an environment's sites into Caddy
// failed, in words; "" records that Caddy has them.
func (s *Store) SetProxyError(ctx context.Context, environment int64, msg string) error {
	var v any
	if msg != "" {
		v = msg
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE apps_environments SET proxy_error = ? WHERE id = ?`, v, environment)
	return rowsOrNotFound(res, err, "environment")
}

// SetCurrent records the version that is live on an environment.
// Something runs then (went live, went back, taken): it is no longer
// stopped.
func (s *Store) SetCurrent(ctx context.Context, environment int64, number int) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE apps_environments SET current = ?, stopped_at = NULL WHERE id = ?`, number, environment)
	return rowsOrNotFound(res, err, "environment")
}

// SetStopped records that Stop stopped an environment (true), or that
// Start started it again (false).
func (s *Store) SetStopped(ctx context.Context, environment int64, stopped bool) error {
	var v any
	if stopped {
		v = time.Now().UTC().Format(time.RFC3339Nano)
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE apps_environments SET stopped_at = ? WHERE id = ?`, v, environment)
	return rowsOrNotFound(res, err, "environment")
}

// DeleteEnvironment removes one environment's record and its secrets. Its
// id is never given again.
func (s *Store) DeleteEnvironment(ctx context.Context, app, env string) error {
	inst, err := s.Installation(ctx)
	if err != nil {
		return err
	}
	var id int64
	var gone []string
	err = s.tx(ctx, func(tx *sql.Tx) error {
		var domains []int64
		err := tx.QueryRowContext(ctx, `SELECT e.id FROM apps_environments e JOIN apps_apps a ON a.id = e.app_id
			WHERE a.name = ? AND e.name = ?`, app, env).Scan(&id)
		if err != nil {
			return notFound(fmt.Sprintf("environment %q of %q", env, app), err)
		}
		if domains, err = ints(ctx, tx, `SELECT id FROM apps_domains WHERE environment_id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM apps_certificates WHERE domain IN (SELECT name FROM apps_domains
			WHERE environment_id = ?)`, id); err != nil {
			return fmt.Errorf("apps: %w", err)
		}
		if gone, err = markGone(ctx, tx, inst, []int64{id}, domains); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM apps_environments WHERE id = ?`, id); err != nil {
			return fmt.Errorf("apps: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.forgetSecrets(ctx, gone)
}

// ---- Versions

// VersionSums gives a version's Sum and CodeSum: CodeSum is "sha256:" over
// Compose, Images, Services and Written; Sum over CodeSum and Variables.
func VersionSums(v Version) (sum, codeSum string) {
	// Nil and empty lists sum the same: the tables give [] for both.
	services := slices.Clone(v.Services)
	for i := range services {
		services[i].Containers = nil
		services[i].Volumes = nilIfEmpty(services[i].Volumes)
		services[i].Env = nilIfEmpty(services[i].Env)
	}
	code, _ := json.Marshal(struct {
		Compose  string        `json:"compose"`
		Images   []ImagePin    `json:"images,omitempty"`
		Services []Service     `json:"services,omitempty"`
		Written  []WrittenFile `json:"written,omitempty"`
	}{v.Compose, nilIfEmpty(v.Images), nilIfEmpty(services), nilIfEmpty(v.Written)})
	c := sha256.Sum256(code)
	codeSum = "sha256:" + hex.EncodeToString(c[:])
	all := sha256.Sum256([]byte(codeSum + "\n" + strconv.Itoa(v.Variables)))
	return "sha256:" + hex.EncodeToString(all[:]), codeSum
}

func nilIfEmpty[T any](l []T) []T {
	if len(l) == 0 {
		return nil
	}
	return l
}

// AddVersion makes the environment's next version from v (Compose,
// Changed, Images, Services, Written, Variables, From); the store sets
// Number, Sum, CodeSum and Made. Making the same version twice gives the
// one that exists. There is no way to change a version afterwards.
func (s *Store) AddVersion(ctx context.Context, environment int64, v Version) (Version, error) {
	v.Sum, v.CodeSum = VersionSums(v)
	v.Services = slices.Clone(v.Services) // the caller's own list stays as it is
	for i := range v.Services {
		v.Services[i].Containers = nil
	}
	var number int
	err := s.tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT number FROM apps_versions WHERE environment_id = ? AND sum = ?`, environment, v.Sum).Scan(&number)
		if err == nil {
			return nil
		}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM apps_versions WHERE environment_id = ?`, environment).Scan(&number); err != nil {
			return fmt.Errorf("apps: %w", err)
		}
		from, _ := json.Marshal(v.From)
		_, err = tx.ExecContext(ctx, `INSERT INTO apps_versions (environment_id, number, sum, code_sum, compose, changed, images, services, written,
			variables_revision, source, made_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			environment, number, v.Sum, v.CodeSum, v.Compose, js(v.Changed), js(v.Images), js(v.Services), js(v.Written),
			v.Variables, string(from), ts(s.now()))
		if err != nil {
			return notFound("environment", err)
		}
		return nil
	})
	if err != nil {
		return Version{}, err
	}
	return s.Version(ctx, environment, number)
}

const versionCols = `v.id, a.name, e.name, v.number, v.sum, v.code_sum, v.changed, v.images, v.services, v.written,
	v.variables_revision, v.source, v.made_at`

const versionFrom = ` FROM apps_versions v JOIN apps_environments e ON e.id = v.environment_id JOIN apps_apps a ON a.id = e.app_id `

func scanVersion(sc interface{ Scan(...any) error }, extra ...any) (Version, error) {
	var v Version
	var changed, images, services, written, from, made string
	dest := append([]any{&v.ID, &v.App, &v.Environment, &v.Number, &v.Sum, &v.CodeSum, &changed, &images, &services, &written,
		&v.Variables, &from, &made}, extra...)
	if err := sc.Scan(dest...); err != nil {
		return Version{}, err
	}
	json.Unmarshal([]byte(changed), &v.Changed)
	json.Unmarshal([]byte(images), &v.Images)
	json.Unmarshal([]byte(services), &v.Services)
	json.Unmarshal([]byte(written), &v.Written)
	json.Unmarshal([]byte(from), &v.From)
	v.Made = pt(made)
	return v, nil
}

// Versions gives an environment's versions, newest first, without their
// compose text.
func (s *Store) Versions(ctx context.Context, environment int64) ([]Version, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+versionCols+versionFrom+`WHERE v.environment_id = ? ORDER BY v.number DESC`, environment)
	if err != nil {
		return nil, fmt.Errorf("apps: %w", err)
	}
	defer rows.Close()
	out := []Version{}
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, fmt.Errorf("apps: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Version gives version number of an environment, with its compose text.
func (s *Store) Version(ctx context.Context, environment int64, number int) (Version, error) {
	row := s.DB.QueryRowContext(ctx, `SELECT `+versionCols+`, v.compose`+versionFrom+`WHERE v.environment_id = ? AND v.number = ?`, environment, number)
	var compose string
	v, err := scanVersion(row, &compose)
	if err != nil {
		return Version{}, notFound(fmt.Sprintf("version %d", number), err)
	}
	v.Compose = compose
	return v, nil
}

// PlaceVersion records that a version's folder and images are on host.
func (s *Store) PlaceVersion(ctx context.Context, version int64, host string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO apps_version_hosts (version_id, host, placed_at) VALUES (?, ?, ?)
		ON CONFLICT (version_id, host) DO UPDATE SET placed_at = excluded.placed_at, removed_at = NULL`, version, host, ts(s.now()))
	if err != nil {
		return notFound("version", err)
	}
	return nil
}

// RemoveVersion records that a version is no longer on host.
func (s *Store) RemoveVersion(ctx context.Context, version int64, host string) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE apps_version_hosts SET removed_at = ? WHERE version_id = ? AND host = ?`, ts(s.now()), version, host)
	return rowsOrNotFound(res, err, "version on "+host)
}

// VersionsOn gives the numbers of an environment's versions still on host,
// newest first.
func (s *Store) VersionsOn(ctx context.Context, environment int64, host string) ([]int, error) {
	ns, err := ints(ctx, s.DB, `SELECT v.number FROM apps_versions v JOIN apps_version_hosts h ON h.version_id = v.id
		WHERE v.environment_id = ? AND h.host = ? AND h.removed_at IS NULL ORDER BY v.number DESC`, environment, host)
	out := make([]int, len(ns))
	for i, n := range ns {
		out[i] = int(n)
	}
	return out, err
}

// ---- Deployments

// AddDeployment records a new deployment of an environment from d (Host,
// From, To, Why, and State, Steps and Started if not the defaults:
// waiting, none, now). Run is made here when "".
func (s *Store) AddDeployment(ctx context.Context, environment int64, d Deployment) (Deployment, error) {
	if d.Host == "" {
		return Deployment{}, ErrOneHost
	}
	if d.Run == "" {
		d.Run = randomRun()
	}
	if d.State == "" {
		d.State = StateWaiting
	}
	if d.Started.IsZero() {
		d.Started = s.now()
	}
	var id int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO apps_deployments (run, environment_id, host, from_version, to_version, state, known,
			why, code, error, started_at, ended_at, heard_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			d.Run, environment, d.Host, d.From, d.To, string(d.State), string(d.Known), d.Why, d.Code, d.Error,
			ts(d.Started), tsp(d.Ended), tsp(d.Heard))
		if err != nil {
			return notFound("environment", err)
		}
		id, _ = res.LastInsertId()
		return insertSteps(ctx, tx, id, d.Steps)
	})
	if err != nil {
		return Deployment{}, err
	}
	return s.Deployment(ctx, id)
}

func insertSteps(ctx context.Context, q querier, deployment int64, steps []Step) error {
	for i, st := range steps {
		_, err := q.ExecContext(ctx, `INSERT INTO apps_deployment_steps (deployment_id, n, state, service, started_at, ended_at, note)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, deployment, i, string(st.State), st.Service, ts(st.Started), tsp(st.Ended), st.Note)
		if err != nil {
			return fmt.Errorf("apps: %w", err)
		}
	}
	return nil
}

// SaveDeployment saves how a deployment goes: State, Known, Code, Error,
// Ended, Heard and Steps (all of them). Its environment, host, run and
// versions never change.
func (s *Store) SaveDeployment(ctx context.Context, d Deployment) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE apps_deployments SET state = ?, known = ?, code = ?, error = ?, ended_at = ?, heard_at = ?
			WHERE id = ?`, string(d.State), string(d.Known), d.Code, d.Error, tsp(d.Ended), tsp(d.Heard), d.ID)
		if err := rowsOrNotFound(res, err, fmt.Sprintf("deployment %d", d.ID)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM apps_deployment_steps WHERE deployment_id = ?`, d.ID); err != nil {
			return fmt.Errorf("apps: %w", err)
		}
		return insertSteps(ctx, tx, d.ID, d.Steps)
	})
}

const deploymentCols = `SELECT d.id, d.run, a.name, e.name, d.host, d.from_version, d.to_version, d.state, d.known, d.why, d.code,
	d.error, d.started_at, d.ended_at, d.heard_at FROM apps_deployments d
	JOIN apps_environments e ON e.id = d.environment_id JOIN apps_apps a ON a.id = e.app_id `

func (s *Store) scanDeployments(ctx context.Context, query string, args ...any) ([]Deployment, error) {
	rows, err := s.DB.QueryContext(ctx, deploymentCols+query, args...)
	if err != nil {
		return nil, fmt.Errorf("apps: %w", err)
	}
	out := []Deployment{}
	for rows.Next() {
		var d Deployment
		var started string
		var ended, heard sql.NullString
		if err := rows.Scan(&d.ID, &d.Run, &d.App, &d.Environment, &d.Host, &d.From, &d.To, &d.State, &d.Known, &d.Why, &d.Code,
			&d.Error, &started, &ended, &heard); err != nil {
			rows.Close()
			return nil, fmt.Errorf("apps: %w", err)
		}
		d.Started, d.Ended, d.Heard = pt(started), ptp(ended), ptp(heard)
		out = append(out, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("apps: %w", err)
	}
	for i := range out {
		if out[i].Steps, err = s.steps(ctx, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) steps(ctx context.Context, deployment int64) ([]Step, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT state, service, started_at, ended_at, note FROM apps_deployment_steps
		WHERE deployment_id = ? ORDER BY n`, deployment)
	if err != nil {
		return nil, fmt.Errorf("apps: %w", err)
	}
	defer rows.Close()
	out := []Step{}
	for rows.Next() {
		var st Step
		var started string
		var ended sql.NullString
		if err := rows.Scan(&st.State, &st.Service, &started, &ended, &st.Note); err != nil {
			return nil, fmt.Errorf("apps: %w", err)
		}
		st.Started, st.Ended = pt(started), ptp(ended)
		out = append(out, st)
	}
	return out, rows.Err()
}

// Deployment gives one deployment with its steps.
func (s *Store) Deployment(ctx context.Context, id int64) (Deployment, error) {
	list, err := s.scanDeployments(ctx, `WHERE d.id = ?`, id)
	if err != nil {
		return Deployment{}, err
	}
	if len(list) == 0 {
		return Deployment{}, fmt.Errorf("%w: deployment %d", ErrNotFound, id)
	}
	return list[0], nil
}

// DeploymentFilter picks deployments: of an app, of one of its
// environments, at most Limit (DefaultLimit when 0, at most MaxLimit).
type DeploymentFilter struct {
	App, Environment string
	Limit            int
}

// Limits of a list of deployments.
const (
	DefaultLimit = 50
	MaxLimit     = 500
)

// Deployments gives deployments, newest first.
func (s *Store) Deployments(ctx context.Context, f DeploymentFilter) ([]Deployment, error) {
	if f.Limit <= 0 {
		f.Limit = DefaultLimit
	}
	f.Limit = min(f.Limit, MaxLimit)
	q, args := `WHERE 1 = 1`, []any{}
	if f.App != "" {
		q, args = q+` AND a.name = ?`, append(args, f.App)
	}
	if f.Environment != "" {
		q, args = q+` AND e.name = ?`, append(args, f.Environment)
	}
	return s.scanDeployments(ctx, q+` ORDER BY d.id DESC LIMIT ?`, append(args, f.Limit)...)
}

// ---- Variables

var varNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// Variables gives an environment's variables, by name, and the revision
// they are at. A secret's value is never in them.
func (s *Store) Variables(ctx context.Context, environment int64) ([]Variable, int, error) {
	var rev int
	if err := s.DB.QueryRowContext(ctx, `SELECT variables_revision FROM apps_environments WHERE id = ?`, environment).Scan(&rev); err != nil {
		return nil, 0, notFound("environment", err)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT name, secret, value, revision, changed_at FROM apps_variables
		WHERE environment_id = ? ORDER BY name`, environment)
	if err != nil {
		return nil, 0, fmt.Errorf("apps: %w", err)
	}
	defer rows.Close()
	out := []Variable{}
	for rows.Next() {
		var v Variable
		var secret int
		var changed string
		if err := rows.Scan(&v.Name, &secret, &v.Value, &v.Revision, &changed); err != nil {
			return nil, 0, fmt.Errorf("apps: %w", err)
		}
		v.Secret, v.Set, v.Changed = secret == 1, secret == 1, pt(changed)
		out = append(out, v)
	}
	return out, rev, rows.Err()
}

// secretValues gives the secret values of an environment at a revision; none
// when the store has no entry (no secrets then).
func (s *Store) secretValues(ctx context.Context, environment int64, revision int) (map[string]string, error) {
	out := map[string]string{}
	if s.Secrets == nil || revision == 0 {
		return out, nil
	}
	inst, err := s.Installation(ctx)
	if err != nil {
		return nil, err
	}
	b, err := s.Secrets.Get(EnvSecretID(inst, environment, revision))
	if errors.Is(err, store.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("apps: secrets: %w", err)
	}
	defer store.Wipe(b)
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("apps: secrets of revision %d: %w", revision, err)
	}
	return out, nil
}

// SaveVariables applies changes to an environment's variables at revision
// and gives the new revision (the same one when nothing changed). ErrChanged
// when revision is not the current one. Secret values go to the secret
// store, as one entry per revision (EnvSecretID); the tables get only that
// they changed.
func (s *Store) SaveVariables(ctx context.Context, environment int64, revision int, changes []VariableChange) (int, error) {
	seen := map[string]bool{}
	for _, c := range changes {
		if !varNameRE.MatchString(c.Name) {
			return 0, fmt.Errorf("%w: variable %q: use A-Z, a-z, 0-9 and _, not starting with a digit", ErrBadName, c.Name)
		}
		if seen[c.Name] {
			return 0, fmt.Errorf("%w: variable %q comes twice", ErrBadName, c.Name)
		}
		seen[c.Name] = true
	}
	if s.Secrets == nil {
		for _, c := range changes {
			if c.Secret && !c.Remove {
				return 0, errors.New("apps: no secret store")
			}
		}
	}
	// The secret store may wait (a Keychain prompt), so it is never called
	// inside a transaction: read, work out the change, write the secrets,
	// then a short transaction that checks the revision again. mu keeps two
	// saves of this Store from crossing.
	s.mu.Lock()
	defer s.mu.Unlock()
	var rev int
	if err := s.DB.QueryRowContext(ctx, `SELECT variables_revision FROM apps_environments WHERE id = ?`, environment).Scan(&rev); err != nil {
		return 0, notFound("environment", err)
	}
	if rev != revision {
		return 0, fmt.Errorf("%w: the variables are at revision %d, not %d", ErrChanged, rev, revision)
	}
	type cur struct {
		secret bool
		value  string
	}
	now := map[string]cur{}
	rows, err := s.DB.QueryContext(ctx, `SELECT name, secret, value FROM apps_variables WHERE environment_id = ?`, environment)
	if err != nil {
		return 0, fmt.Errorf("apps: %w", err)
	}
	for rows.Next() {
		var n, v string
		var sec int
		if err := rows.Scan(&n, &sec, &v); err != nil {
			rows.Close()
			return 0, fmt.Errorf("apps: %w", err)
		}
		now[n] = cur{sec == 1, v}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("apps: %w", err)
	}
	secrets, err := s.secretValues(ctx, environment, rev)
	if err != nil {
		return 0, err
	}
	next := rev + 1
	at := ts(s.now())
	var diffs []VariableDiff
	for _, c := range changes {
		// Secret is the variable's state after the change (before it, for a
		// removal); a secret's values are never in a diff, and neither is an
		// old secret value of one that is now plain.
		old, had := now[c.Name]
		d := VariableDiff{Name: c.Name, Secret: c.Secret}
		switch {
		case c.Remove && !had:
			continue
		case c.Remove:
			d.Change, d.Secret = "removed", old.secret
			if !old.secret {
				d.Old = old.value
			}
			delete(secrets, c.Name)
		case !had:
			d.Change = "added"
		case old.secret == c.Secret && (c.Secret && secrets[c.Name] == c.Value || !c.Secret && old.value == c.Value):
			continue // the same as now
		default:
			d.Change = "changed"
		}
		if !c.Remove {
			delete(secrets, c.Name)
			if c.Secret {
				secrets[c.Name] = c.Value
			} else {
				d.New = c.Value
				if had && !old.secret {
					d.Old = old.value
				}
			}
		}
		diffs = append(diffs, d)
	}
	if len(diffs) == 0 {
		return rev, nil
	}

	// The secrets of the new revision go in first, so a revision in the
	// table always has its secrets. An entry of that revision left by a save
	// that failed later is replaced, or removed when no secret is left.
	if s.Secrets != nil {
		inst, err := s.Installation(ctx)
		if err != nil {
			return 0, err
		}
		id := EnvSecretID(inst, environment, next)
		if len(secrets) == 0 {
			if err := s.Secrets.Delete(id); err != nil && !errors.Is(err, store.ErrNotFound) {
				return 0, fmt.Errorf("apps: secrets: %w", err)
			}
		} else {
			b, _ := json.Marshal(secrets)
			err := s.Secrets.Put(id, b)
			if errors.Is(err, store.ErrExists) {
				if err = s.Secrets.Delete(id); err == nil {
					err = s.Secrets.Put(id, b)
				}
			}
			store.Wipe(b)
			if err != nil {
				return 0, fmt.Errorf("apps: secrets: %w", err)
			}
		}
	}

	err = s.tx(ctx, func(tx *sql.Tx) error {
		var again int
		if err := tx.QueryRowContext(ctx, `SELECT variables_revision FROM apps_environments WHERE id = ?`, environment).Scan(&again); err != nil {
			return notFound("environment", err)
		}
		if again != rev {
			return fmt.Errorf("%w: the variables are at revision %d, not %d", ErrChanged, again, revision)
		}
		for _, d := range diffs {
			if _, err := tx.ExecContext(ctx, `INSERT INTO apps_variable_changes (environment_id, revision, name, change, secret, old, new, made_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, environment, next, d.Name, d.Change, b2i(d.Secret), d.Old, d.New, at); err != nil {
				return fmt.Errorf("apps: %w", err)
			}
			var err error
			if d.Change == "removed" {
				_, err = tx.ExecContext(ctx, `DELETE FROM apps_variables WHERE environment_id = ? AND name = ?`, environment, d.Name)
			} else {
				_, err = tx.ExecContext(ctx, `INSERT INTO apps_variables (environment_id, name, secret, value, revision, changed_at)
					VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (environment_id, name) DO UPDATE SET secret = excluded.secret,
					value = excluded.value, revision = excluded.revision, changed_at = excluded.changed_at`,
					environment, d.Name, b2i(d.Secret), d.New, next, at)
			}
			if err != nil {
				return fmt.Errorf("apps: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE apps_environments SET variables_revision = ? WHERE id = ?`, next, environment); err != nil {
			return fmt.Errorf("apps: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return next, nil
}

// VariableHistory gives an environment's revisions, newest first, with what
// changed. No secret values: not of a secret, and not the earlier plain
// values of a variable that is secret now or became secret after that entry
// (they were saved as plain text, and are often the same value). Values
// still works from the table.
func (s *Store) VariableHistory(ctx context.Context, environment int64) ([]VariableRevision, error) {
	secretNow, err := strings1(ctx, s.DB, `SELECT name FROM apps_variables WHERE environment_id = ? AND secret = 1`, environment)
	if err != nil {
		return nil, err
	}
	secretLater := map[string]bool{}
	for _, n := range secretNow {
		secretLater[n] = true
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT revision, name, change, secret, old, new, made_at FROM apps_variable_changes
		WHERE environment_id = ? ORDER BY revision DESC, name`, environment)
	if err != nil {
		return nil, fmt.Errorf("apps: %w", err)
	}
	defer rows.Close()
	out := []VariableRevision{}
	for rows.Next() {
		var rev, secret int
		var d VariableDiff
		var made string
		if err := rows.Scan(&rev, &d.Name, &d.Change, &secret, &d.Old, &d.New, &made); err != nil {
			return nil, fmt.Errorf("apps: %w", err)
		}
		d.Secret = secret == 1
		if secretLater[d.Name] {
			d.Old, d.New = "", ""
		}
		// Newest first: an entry that is secret hides every older one.
		if d.Secret {
			secretLater[d.Name] = true
		}
		if len(out) == 0 || out[len(out)-1].Revision != rev {
			out = append(out, VariableRevision{Revision: rev, Made: pt(made)})
		}
		out[len(out)-1].Changes = append(out[len(out)-1].Changes, d)
	}
	return out, rows.Err()
}

// Values gives every variable of an environment with its value as it was
// at revision, by name: for .env on the host. Never for an API answer.
func (s *Store) Values(ctx context.Context, environment int64, revision int) ([]EnvEntry, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT name, change, secret, new FROM apps_variable_changes
		WHERE environment_id = ? AND revision <= ? ORDER BY revision`, environment, revision)
	if err != nil {
		return nil, fmt.Errorf("apps: %w", err)
	}
	plain, secret := map[string]string{}, map[string]bool{}
	for rows.Next() {
		var n, change, v string
		var sec int
		if err := rows.Scan(&n, &change, &sec, &v); err != nil {
			rows.Close()
			return nil, fmt.Errorf("apps: %w", err)
		}
		delete(plain, n)
		delete(secret, n)
		switch {
		case change == "removed":
		case sec == 1:
			secret[n] = true
		default:
			plain[n] = v
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("apps: %w", err)
	}
	values, err := s.secretValues(ctx, environment, revision)
	if err != nil {
		return nil, err
	}
	out := []EnvEntry{}
	for n, v := range plain {
		out = append(out, EnvEntry{Name: n, Value: v})
	}
	for n := range secret {
		v, ok := values[n]
		if !ok {
			return nil, fmt.Errorf("apps: the secret store has no value for %s at revision %d", n, revision)
		}
		out = append(out, EnvEntry{Name: n, Value: v})
	}
	slices.SortFunc(out, func(a, b EnvEntry) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// Reveal gives the current values of the secrets named: the only answer
// with secret values, for the reveal route on an unlocked page.
func (s *Store) Reveal(ctx context.Context, environment int64, names []string) (VariableReveal, error) {
	var rev int
	if err := s.DB.QueryRowContext(ctx, `SELECT variables_revision FROM apps_environments WHERE id = ?`, environment).Scan(&rev); err != nil {
		return VariableReveal{}, notFound("environment", err)
	}
	values, err := s.secretValues(ctx, environment, rev)
	if err != nil {
		return VariableReveal{}, err
	}
	out := VariableReveal{Revision: rev, Values: map[string]string{}}
	for _, n := range names {
		if v, ok := values[n]; ok {
			out.Values[n] = v
		}
	}
	return out, nil
}

// ---- Domains, certificates

var domainRE = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)

// AddDomain adds d (Name, and Service or RedirectTo, HTTP) to an
// environment and gives its id. The checks are part 5's.
func (s *Store) AddDomain(ctx context.Context, environment int64, d Domain) (int64, error) {
	if !domainRE.MatchString(d.Name) || len(d.Name) > 253 {
		return 0, fmt.Errorf("%w: domain %q", ErrBadName, d.Name)
	}
	if (d.Service == "") == (d.RedirectTo == "") {
		return 0, errors.New("apps: a domain leads to a service or redirects, one of the two")
	}
	var id int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM apps_domains WHERE name = ?`, d.Name).Scan(new(int)); err == nil {
			return fmt.Errorf("%w: domain %q", ErrTaken, d.Name)
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO apps_domains (environment_id, name, service, redirect_to, http, password, created_at)
			VALUES (?, ?, ?, ?, ?, 0, ?)`, environment, d.Name, d.Service, d.RedirectTo, b2i(d.HTTP), ts(s.now()))
		if err != nil {
			return notFound("environment", err)
		}
		id, _ = res.LastInsertId()
		return nil
	})
	return id, err
}

// DomainID gives a domain's id and its environment's.
func (s *Store) DomainID(ctx context.Context, name string) (id, environment int64, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT id, environment_id FROM apps_domains WHERE name = ?`, name).Scan(&id, &environment)
	if err != nil {
		return 0, 0, notFound("domain "+strconv.Quote(name), err)
	}
	return id, environment, nil
}

// SetDomainPassword records whether a password is asked for in front of a
// domain. The hash itself is part 5's to put in the secret store.
func (s *Store) SetDomainPassword(ctx context.Context, name string, on bool) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE apps_domains SET password = ? WHERE name = ?`, b2i(on), name)
	return rowsOrNotFound(res, err, "domain "+strconv.Quote(name))
}

// DeleteDomain removes a domain, its certificate row and its password hash.
func (s *Store) DeleteDomain(ctx context.Context, name string) error {
	inst, err := s.Installation(ctx)
	if err != nil {
		return err
	}
	var gone []string
	err = s.tx(ctx, func(tx *sql.Tx) error {
		var id int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM apps_domains WHERE name = ?`, name).Scan(&id); err != nil {
			return notFound("domain "+strconv.Quote(name), err)
		}
		var err error
		if gone, err = markGone(ctx, tx, inst, nil, []int64{id}); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM apps_certificates WHERE domain = ?`, name); err != nil {
			return fmt.Errorf("apps: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM apps_domains WHERE id = ?`, id); err != nil {
			return fmt.Errorf("apps: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.forgetSecrets(ctx, gone)
}

func (s *Store) domains(ctx context.Context, environment int64) ([]Domain, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT d.name, d.service, d.redirect_to, d.http, d.password, d.dns_check,
		c.issuer, c.not_before, c.not_after, c.renew_error
		FROM apps_domains d LEFT JOIN apps_certificates c ON c.domain = d.name
		WHERE d.environment_id = ? ORDER BY d.name`, environment)
	if err != nil {
		return nil, fmt.Errorf("apps: %w", err)
	}
	defer rows.Close()
	out := []Domain{}
	for rows.Next() {
		var d Domain
		var http, password int
		var check string
		var issuer, before, after, renew sql.NullString
		if err := rows.Scan(&d.Name, &d.Service, &d.RedirectTo, &http, &password, &check, &issuer, &before, &after, &renew); err != nil {
			return nil, fmt.Errorf("apps: %w", err)
		}
		d.HTTP, d.Password = http == 1, password == 1
		json.Unmarshal([]byte(check), &d.DNS)
		if before.Valid {
			d.Cert = &Certificate{Domain: d.Name, Issuer: issuer.String, NotBefore: pt(before.String), NotAfter: pt(after.String),
				RenewError: renew.String}
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SetDomainCheck keeps a domain's last check, and that it was ok once when
// c.State is "ok". ok once is never taken back: only removing the domain
// ends it.
func (s *Store) SetDomainCheck(ctx context.Context, name string, c DomainCheck) error {
	b, _ := json.Marshal(c)
	res, err := s.DB.ExecContext(ctx, `UPDATE apps_domains SET dns_check = ?, ok_once = MAX(ok_once, ?) WHERE name = ?`,
		string(b), b2i(c.State == "ok"), name)
	return rowsOrNotFound(res, err, "domain "+strconv.Quote(name))
}

// DomainCheck gives a domain's last check ("unchecked" before the first)
// and whether a check was ok once.
func (s *Store) DomainCheck(ctx context.Context, name string) (c DomainCheck, okOnce bool, err error) {
	var check string
	var once int
	err = s.DB.QueryRowContext(ctx, `SELECT dns_check, ok_once FROM apps_domains WHERE name = ?`, name).Scan(&check, &once)
	if err != nil {
		return DomainCheck{}, false, notFound("domain "+strconv.Quote(name), err)
	}
	json.Unmarshal([]byte(check), &c)
	return c, once == 1, nil
}

// SaveCertificate keeps what Caddy said of a domain's certificate.
func (s *Store) SaveCertificate(ctx context.Context, c Certificate) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO apps_certificates (domain, issuer, not_before, not_after, renew_error, checked_at)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (domain) DO UPDATE SET issuer = excluded.issuer, not_before = excluded.not_before,
		not_after = excluded.not_after, renew_error = excluded.renew_error, checked_at = excluded.checked_at`,
		c.Domain, c.Issuer, ts(c.NotBefore), ts(c.NotAfter), c.RenewError, ts(s.now()))
	if err != nil {
		return fmt.Errorf("apps: %w", err)
	}
	return nil
}

// ---- Hosts and owner

// Hosts gives the hosts ferrybox knows for apps, by name, with how many
// apps have an environment there.
func (s *Store) Hosts(ctx context.Context) ([]Host, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT h.host, h."on", h.since, h.platform, h.proxy_version,
		(SELECT COUNT(DISTINCT e.app_id) FROM apps_environment_hosts eh JOIN apps_environments e ON e.id = eh.environment_id
		 WHERE eh.host = h.host)
		FROM apps_hosts h ORDER BY h.host`)
	if err != nil {
		return nil, fmt.Errorf("apps: %w", err)
	}
	defer rows.Close()
	out := []Host{}
	for rows.Next() {
		var h Host
		var on int
		var since sql.NullString
		if err := rows.Scan(&h.Host, &on, &since, &h.Platform, &h.Proxy, &h.Apps); err != nil {
			return nil, fmt.Errorf("apps: %w", err)
		}
		h.On, h.Since = on == 1, ptp(since)
		out = append(out, h)
	}
	return out, rows.Err()
}

// Host gives one host.
func (s *Store) Host(ctx context.Context, name string) (Host, error) {
	list, err := s.Hosts(ctx)
	if err != nil {
		return Host{}, err
	}
	for _, h := range list {
		if h.Host == name {
			return h, nil
		}
	}
	return Host{}, fmt.Errorf("%w: host %q", ErrNotFound, name)
}

// SaveHost records whether a host takes apps (On), its Platform and Proxy.
// Since is set when it is switched on, and kept while it stays on.
func (s *Store) SaveHost(ctx context.Context, h Host) error {
	now := ts(s.now())
	var off any
	if !h.On {
		off = now
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO apps_hosts (host, "on", since, off_at, platform, proxy_version)
		VALUES (?, ?, CASE WHEN ? = 1 THEN ? END, ?, ?, ?)
		ON CONFLICT (host) DO UPDATE SET
			since = CASE WHEN excluded."on" = 0 THEN apps_hosts.since WHEN apps_hosts."on" = 1 THEN apps_hosts.since ELSE excluded.since END,
			off_at = CASE WHEN excluded."on" = 1 THEN NULL WHEN apps_hosts."on" = 1 THEN excluded.off_at ELSE apps_hosts.off_at END,
			"on" = excluded."on", platform = excluded.platform, proxy_version = excluded.proxy_version`,
		h.Host, b2i(h.On), b2i(h.On), now, off, string(h.Platform), h.Proxy)
	if err != nil {
		return fmt.Errorf("apps: %w", err)
	}
	return nil
}

// Owner gives this installation's Owner, made with a random id the first
// time. name is kept when there is none yet.
func (s *Store) Owner(ctx context.Context, name string) (Owner, error) {
	var o Owner
	err := s.tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT id, name FROM apps_owner`).Scan(&o.ID, &o.Name)
		switch {
		case err == nil && o.Name == "" && name != "":
			o.Name = name
			_, err = tx.ExecContext(ctx, `UPDATE apps_owner SET name = ? WHERE id = ?`, name, o.ID)
			return err
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		var b [16]byte
		rand.Read(b[:])
		o = Owner{ID: hex.EncodeToString(b[:]), Name: name}
		_, err = tx.ExecContext(ctx, `INSERT INTO apps_owner (id, name) VALUES (?, ?)`, o.ID, o.Name)
		return err
	})
	if err != nil {
		return Owner{}, fmt.Errorf("apps: owner: %w", err)
	}
	return o, nil
}

// Installation is this installation's id: the Owner's, made the first time.
// It is the installation part of every secret id (EnvSecretID,
// AuthSecretID), so that two workspaces never share an entry.
func (s *Store) Installation(ctx context.Context) (string, error) {
	s.instMu.Lock()
	defer s.instMu.Unlock()
	if s.inst != "" {
		return s.inst, nil
	}
	o, err := s.Owner(ctx, "")
	if err != nil {
		return "", err
	}
	s.inst = o.ID
	return s.inst, nil
}
