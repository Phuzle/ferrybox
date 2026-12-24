package pull

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/sshm"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

const (
	// KeepRuns is how many runs of a job are kept, with their logs.
	KeepRuns = 50
	// MaxLogLines is the most lines kept of one run's log.
	MaxLogLines = 500
	// DefaultMaxBytes is how much new data one run may store unless the job
	// says otherwise.
	DefaultMaxBytes = 50 << 30
	maxSources      = 100
)

var (
	ErrUnknown = errors.New("not found")
	// ErrRunning: a job has one run at a time.
	ErrRunning = errors.New("a backup of this job is running already")
	ErrInUse   = errors.New("in use")
	ErrExists  = errors.New("there is one with that name already")
)

// invalidError is a request the user can fix.
type invalidError struct{ error }

func invalid(format string, a ...any) error { return invalidError{fmt.Errorf(format, a...)} }

// Connection is a machine backups are pulled from: an ssh host as ferrybox
// and ~/.ssh/config know it, or this machine (Host "").
type Connection struct {
	Name    string `json:"name"`
	Host    string `json:"host"`
	Created string `json:"created"`
	Apps    int    `json:"apps"`
}

// App says where a pulled app runs.
type App struct {
	Tenant     string `json:"tenant"`
	Connection string `json:"connection"`
	// Host is the connection's.
	Host    string `json:"host"`
	Runtime string `json:"runtime"`
	// Target is the container, pm2 process or systemd unit.
	Target string `json:"target,omitempty"`
	// Node is the Node or bun to use there; "" looks for one.
	Node    string `json:"node,omitempty"`
	Created string `json:"created"`
	Jobs    []Job  `json:"jobs"`
}

// Source is one thing a job backs up, as the client takes it (Source in
// clients/js/src/sources.ts).
type Source struct {
	Kind string `json:"kind"` // folder, file, sqlite or a database's (KindPostgres...)
	Name string `json:"name"`
	// Path is where a folder, file or SQLite database is.
	Path string `json:"path,omitempty"`

	// The rest is for databases, dumped by their own tools. Container is one
	// the tool runs in, for an app that is not in a container itself.
	Database  string `json:"database,omitempty"`
	Container string `json:"container,omitempty"`
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port,omitempty"`
	User      string `json:"user,omitempty"`
	// PasswordEnv and URIEnv name variables where the tool runs, never
	// their values.
	PasswordEnv string `json:"passwordEnv,omitempty"`
	URIEnv      string `json:"uriEnv,omitempty"`
	Tool        string `json:"tool,omitempty"`
	Oplog       bool   `json:"oplog,omitempty"`
}

// What names the source's data for the user.
func (s Source) What() string {
	if !isDatabase(s.Kind) {
		return s.Path
	}
	w := s.Kind
	if s.Database != "" {
		w += ":" + s.Database
	}
	if s.Container != "" {
		w += "@" + s.Container
	}
	return w
}

// Job is what one backup of an app holds.
type Job struct {
	Job     string   `json:"job"`
	Sources []Source `json:"sources"`
	// MaxBytes is the most new data a run may store.
	MaxBytes int64  `json:"maxBytes"`
	Created  string `json:"created"`
	LastRun  *Run   `json:"lastRun,omitempty"`
	// Schedule is set where the API lists jobs.
	Schedule *Schedule `json:"schedule,omitempty"`
}

// Run states.
const (
	StateRunning     = "running"
	StateDone        = "done"
	StateFailed      = "failed"
	StateCancelled   = "cancelled"
	StateInterrupted = "interrupted" // the daemon stopped during it
)

// Triggers.
const (
	TriggerManual = "manual"
	// TriggerSchedule and the like never ask the user anything, and never
	// accept a new or changed host key.
	TriggerSchedule = "schedule"
)

// Why a run failed. Trying again by itself can help only with some
// (Retryable).
const (
	CodeUnreachable = "unreachable"  // no connection, or it was lost
	CodeAuth        = "auth"         // the server refused the login
	CodeHostKey     = "host_key"     // the server's key is new or has changed
	CodeNoRuntime   = "no_runtime"   // the Node path that was set does not work
	CodeNoContainer = "no_container" // docker, or the container, is missing
	CodeSizeLimit   = "size_limit"   // more than the job's MaxBytes
	CodeDiskFull    = "disk_full"    // this machine's disk is too full
	CodeConfig      = "config"       // a source, or the setup, is wrong
	CodeClient      = "client"       // the client failed there
	CodeInterrupted = "interrupted"
	CodeInternal    = "internal"
)

// Retryable says whether a run that failed with code may work if it is just
// tried again.
func Retryable(code string) bool { return code == CodeUnreachable || code == CodeInterrupted }

// Run is one pull of a job.
type Run struct {
	ID      int64  `json:"id"`
	Tenant  string `json:"tenant"`
	Job     string `json:"job"`
	Trigger string `json:"trigger"`
	Attempt int    `json:"attempt"`
	State   string `json:"state"`
	Mode    string `json:"mode"`
	Started string `json:"started"`
	Ended   string `json:"ended,omitempty"`
	// Tag is the snapshot it made.
	Tag   string `json:"tag,omitempty"`
	Files int64  `json:"files"`
	Bytes int64  `json:"bytes"`
	// Stored is the new data it stored, compressed, in blocks of 4 KiB.
	Stored   int64 `json:"stored"`
	Drained  int64 `json:"drained"`
	Warnings int64 `json:"warnings"`
	// Code and Error say why it failed.
	Code  string `json:"code,omitempty"`
	Error string `json:"error,omitempty"`
	// Waiting: ssh waits for an answer of the user (ferrybox prompts).
	Waiting bool `json:"waiting,omitempty"`
}

// LogLine is one line of a run's log.
type LogLine struct {
	ID   int64  `json:"id"`
	At   string `json:"at"`
	Text string `json:"text"`
}

type pullStore struct {
	db  querier
	now func() time.Time
}

// querier is the database, or a transaction in it.
type querier interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

func (s *pullStore) stamp() string { return s.now().UTC().Format("2006-01-02T15:04:05.000Z") }

func (s *pullStore) Connections(ctx context.Context) ([]Connection, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, host, created_at, (SELECT count(*) FROM sync_pull_apps WHERE connection = c.name) FROM sync_connections c ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Connection{}
	for rows.Next() {
		var c Connection
		if err := rows.Scan(&c.Name, &c.Host, &c.Created, &c.Apps); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *pullStore) AddConnection(ctx context.Context, name, host string) error {
	if err := checkConnection(name, host); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO sync_connections (name, host, created_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, name, host, s.stamp())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("connection %s: %w", name, ErrExists)
	}
	return nil
}

func (s *pullStore) RemoveConnection(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sync_connections WHERE name = ?1 AND NOT EXISTS (SELECT 1 FROM sync_pull_apps WHERE connection = ?1)`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var one int
	if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM sync_connections WHERE name = ?`, name).Scan(&one); errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("connection %s: %w", name, ErrUnknown)
	}
	return fmt.Errorf("connection %s is %w: apps are pulled over it", name, ErrInUse)
}

const appCols = `a.tenant, a.connection, c.host, a.runtime, a.target, a.node, a.created_at FROM sync_pull_apps a JOIN sync_connections c ON c.name = a.connection`

func scanApp(row interface{ Scan(...any) error }) (App, error) {
	var a App
	err := row.Scan(&a.Tenant, &a.Connection, &a.Host, &a.Runtime, &a.Target, &a.Node, &a.Created)
	a.Jobs = []Job{}
	return a, err
}

// Apps lists the pulled apps with their jobs and each job's last run.
func (s *pullStore) Apps(ctx context.Context) ([]App, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+appCols+` ORDER BY a.tenant`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []App{}
	at := map[string]int{}
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		at[a.Tenant] = len(out)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	last := map[string]*Run{}
	runs, err := s.queryRuns(ctx, `WHERE id IN (SELECT max(id) FROM sync_runs GROUP BY tenant, job)`)
	if err != nil {
		return nil, err
	}
	for i := range runs {
		last[runs[i].Tenant+"/"+runs[i].Job] = &runs[i]
	}
	jobs, err := s.db.QueryContext(ctx, `SELECT tenant, job, sources, max_bytes, created_at FROM sync_pull_jobs ORDER BY tenant, job`)
	if err != nil {
		return nil, err
	}
	defer jobs.Close()
	for jobs.Next() {
		tenant, j, err := scanJob(jobs)
		if err != nil {
			return nil, err
		}
		j.LastRun = last[tenant+"/"+j.Job]
		if i, ok := at[tenant]; ok {
			out[i].Jobs = append(out[i].Jobs, j)
		}
	}
	return out, jobs.Err()
}

func scanJob(row interface{ Scan(...any) error }) (tenant string, j Job, err error) {
	var src string
	if err = row.Scan(&tenant, &j.Job, &src, &j.MaxBytes, &j.Created); err != nil {
		return "", j, err
	}
	return tenant, j, json.Unmarshal([]byte(src), &j.Sources)
}

func (s *pullStore) App(ctx context.Context, tenant string) (App, error) {
	a, err := scanApp(s.db.QueryRowContext(ctx, `SELECT `+appCols+` WHERE a.tenant = ?`, tenant))
	if errors.Is(err, sql.ErrNoRows) {
		return a, fmt.Errorf("pulled app %s: %w", tenant, ErrUnknown)
	}
	return a, err
}

func (s *pullStore) Job(ctx context.Context, tenant, job string) (Job, error) {
	_, j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT tenant, job, sources, max_bytes, created_at FROM sync_pull_jobs WHERE tenant = ? AND job = ?`, tenant, job))
	if errors.Is(err, sql.ErrNoRows) {
		return j, fmt.Errorf("pull job %s/%s: %w", tenant, job, ErrUnknown)
	}
	return j, err
}

// SetApp saves where the app a.Tenant (which exists) runs.
func (s *pullStore) SetApp(ctx context.Context, a App) error {
	if err := checkApp(a); err != nil {
		return err
	}
	var one int
	if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM sync_connections WHERE name = ?`, a.Connection).Scan(&one); errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("connection %s: %w", a.Connection, ErrUnknown)
	} else if err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO sync_pull_apps (tenant, connection, runtime, target, node, created_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (tenant) DO UPDATE SET connection = excluded.connection, runtime = excluded.runtime, target = excluded.target, node = excluded.node`,
		a.Tenant, a.Connection, a.Runtime, a.Target, a.Node, s.stamp())
	return err
}

// checkApp checks everything about a that a script will hold.
func checkApp(a App) error {
	if _, err := clientScript(a); err != nil {
		return invalid("%w", err)
	}
	return nil
}

// HasJob says whether tenant's job is one ferrybox pulls.
func (s *pullStore) HasJob(ctx context.Context, tenant, job string) (ok bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_pull_jobs WHERE tenant = ? AND job = ?)`, tenant, job).Scan(&ok)
	return ok, err
}

// RemoveApp and RemoveJob take the schedules too: there is nothing left to
// run. A job without any backup, which exists for its retention only, goes
// as well.
func (s *pullStore) RemoveApp(ctx context.Context, tenant string) error {
	return s.removeWith(ctx, "pulled app "+tenant, []string{
		`DELETE FROM sync_schedules WHERE tenant = ?1 AND job IN (SELECT job FROM sync_pull_jobs WHERE tenant = ?1)`,
		`DELETE FROM sync_jobs AS j WHERE tenant = ?1 AND name IN (SELECT job FROM sync_pull_jobs WHERE tenant = ?1)` + noSnapshot,
	}, `DELETE FROM sync_pull_apps WHERE tenant = ?1`, tenant)
}

func (s *pullStore) RemoveJob(ctx context.Context, tenant, job string) error {
	return s.removeWith(ctx, "pull job "+tenant+"/"+job, []string{
		`DELETE FROM sync_schedules WHERE tenant = ?1 AND job = ?2 AND EXISTS (SELECT 1 FROM sync_pull_jobs WHERE tenant = ?1 AND job = ?2)`,
		`DELETE FROM sync_jobs AS j WHERE tenant = ?1 AND name = ?2 AND EXISTS (SELECT 1 FROM sync_pull_jobs WHERE tenant = ?1 AND job = ?2)` + noSnapshot,
	}, `DELETE FROM sync_pull_jobs WHERE tenant = ?1 AND job = ?2`, tenant, job)
}

const noSnapshot = ` AND NOT EXISTS (SELECT 1 FROM sync_snapshots n WHERE n.tenant = j.tenant AND n.job = j.name)`

func (s *pullStore) removeWith(ctx context.Context, what string, first []string, q string, args ...any) error {
	tx, err := s.db.(*sql.DB).BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range first {
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%s: %w", what, ErrUnknown)
	}
	return tx.Commit()
}

func (s *pullStore) remove(ctx context.Context, what, q string, args ...any) error {
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%s: %w", what, ErrUnknown)
	}
	return nil
}

func checkSources(srcs []Source) error {
	if len(srcs) == 0 {
		return invalid("say what to back up: a folder, a file or a database")
	}
	if len(srcs) > maxSources {
		return invalid("a job has at most %d sources", maxSources)
	}
	seen := map[string]bool{}
	for _, src := range srcs {
		switch src.Kind {
		case "folder", "file", "sqlite", KindPostgres, KindMySQL, KindMongoDB, KindRedis:
		default:
			return invalid("%q is not a kind of source: folder, file, sqlite, postgres, mysql, mongodb or redis", src.Kind)
		}
		if !protocol.ValidSourceName(src.Name) {
			return invalid("%q is not a valid source name: 1 to 63 of a-z, 0-9, . _ and -, starting with a letter or digit", src.Name)
		}
		if seen[src.Name] {
			return invalid("two sources are named %s", src.Name)
		}
		seen[src.Name] = true
		var err error
		if isDatabase(src.Kind) {
			if err = checkDatabase(src); err == nil && src.Path != "" {
				err = errors.New("a database has no path")
			}
			if err == nil && src.Container != "" {
				err = sshm.ValidContainer(src.Container)
			}
			if err == nil {
				err = protocol.ValidPath(src.Name + "/" + dumpFile(src))
			}
		} else if err = checkPath(src.Path); err == nil && src != (Source{Kind: src.Kind, Name: src.Name, Path: src.Path}) {
			err = errors.New("database options are for databases")
		}
		if err != nil {
			return invalid("source %s: %w", src.Name, err)
		}
	}
	return nil
}

// checkJob checks sources against how their app runs.
func checkJob(app App, srcs []Source) error {
	for _, s := range srcs {
		if s.Container != "" && app.Runtime == RuntimeDocker {
			return invalid("source %s: app %s runs in container %s, and its databases are dumped there; make the database's container an app of its own", s.Name, app.Tenant, app.Target)
		}
	}
	return nil
}

// checkFields checks what of j does not depend on its app.
func (j *Job) checkFields() error {
	if !protocol.ValidName(j.Job) {
		return invalid("%q is not a valid job name: 1 to 63 of a-z, 0-9 and -, starting with a letter or digit", j.Job)
	}
	if err := checkSources(j.Sources); err != nil {
		return err
	}
	if j.MaxBytes == 0 {
		j.MaxBytes = DefaultMaxBytes
	}
	if j.MaxBytes < 1<<20 {
		return invalid("the size limit is at least 1 MiB")
	}
	return nil
}

func (s *pullStore) SetJob(ctx context.Context, tenant string, j Job) error {
	if err := j.checkFields(); err != nil {
		return err
	}
	app, err := s.App(ctx, tenant)
	if err != nil {
		return err
	}
	if err := checkJob(app, j.Sources); err != nil {
		return err
	}
	src, err := json.Marshal(j.Sources)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO sync_pull_jobs (tenant, job, sources, max_bytes, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (tenant, job) DO UPDATE SET sources = excluded.sources, max_bytes = excluded.max_bytes`,
		tenant, j.Job, string(src), j.MaxBytes, s.stamp())
	return err
}

const runCols = `id, tenant, job, trigger, attempt, state, mode, started_at, ended_at, tag, files, bytes, stored, drained, warnings, code, error`

func (s *pullStore) queryRuns(ctx context.Context, where string, args ...any) ([]Run, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+runCols+` FROM sync_runs `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var r Run
		if err := rows.Scan(&r.ID, &r.Tenant, &r.Job, &r.Trigger, &r.Attempt, &r.State, &r.Mode, &r.Started, &r.Ended, &r.Tag,
			&r.Files, &r.Bytes, &r.Stored, &r.Drained, &r.Warnings, &r.Code, &r.Error); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Runs lists runs, newest first; tenant, job and before (a run id) narrow it
// when set.
func (s *pullStore) Runs(ctx context.Context, tenant, job string, before int64, limit int) ([]Run, error) {
	return s.queryRuns(ctx, `WHERE (?1 = '' OR tenant = ?1) AND (?2 = '' OR job = ?2) AND (?3 = 0 OR id < ?3) ORDER BY id DESC LIMIT ?4`, tenant, job, before, limit)
}

func (s *pullStore) Run(ctx context.Context, id int64) (Run, error) {
	runs, err := s.queryRuns(ctx, `WHERE id = ?`, id)
	if err == nil && len(runs) == 0 {
		err = fmt.Errorf("run %d: %w", id, ErrUnknown)
	}
	if err != nil {
		return Run{}, err
	}
	return runs[0], nil
}

// begin records a new running run, or answers ErrRunning.
func (s *pullStore) begin(ctx context.Context, r Run) (Run, error) {
	r.State, r.Started = StateRunning, s.stamp()
	res, err := s.db.ExecContext(ctx, `INSERT INTO sync_runs (tenant, job, trigger, attempt, state, mode, started_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		r.Tenant, r.Job, r.Trigger, r.Attempt, r.State, r.Mode, r.Started)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return r, ErrRunning
		}
		return r, err
	}
	r.ID, err = res.LastInsertId()
	return r, err
}

// end records how r ended and forgets the job's oldest runs.
func (s *pullStore) end(ctx context.Context, r Run) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sync_runs SET state = ?, mode = ?, ended_at = ?, tag = ?, files = ?, bytes = ?, stored = ?, drained = ?, warnings = ?, code = ?, error = ? WHERE id = ?`,
		r.State, r.Mode, r.Ended, r.Tag, r.Files, r.Bytes, r.Stored, r.Drained, r.Warnings, r.Code, r.Error, r.ID)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM sync_runs WHERE tenant = ?1 AND job = ?2 AND state != 'running' AND id NOT IN
		(SELECT id FROM sync_runs WHERE tenant = ?1 AND job = ?2 ORDER BY id DESC LIMIT ?3)`, r.Tenant, r.Job, KeepRuns)
	return err
}

// interrupt closes the runs a daemon that is gone left running, and returns
// them.
func (s *pullStore) interrupt(ctx context.Context) ([]Run, error) {
	runs, err := s.queryRuns(ctx, `WHERE state = 'running'`)
	for i := range runs {
		r := &runs[i]
		r.State, r.Code, r.Error, r.Ended = StateInterrupted, CodeInterrupted, "ferrybox stopped during this backup", s.stamp()
		if err == nil {
			err = s.end(ctx, *r)
		}
	}
	return runs, err
}

func (s *pullStore) addLog(ctx context.Context, run int64, text string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sync_run_logs (run, at, text) VALUES (?, ?, ?)`, run, s.stamp(), text)
	return err
}

// Log returns a run's lines after since, oldest first.
func (s *pullStore) Log(ctx context.Context, run, since int64) ([]LogLine, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, at, text FROM sync_run_logs WHERE run = ? AND id > ? ORDER BY id`, run, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LogLine{}
	for rows.Next() {
		var l LogLine
		if err := rows.Scan(&l.ID, &l.At, &l.Text); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
