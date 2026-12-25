package serversetup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
)

// Domain is the package's migration domain in the metadata database.
const Domain = "serversetup"

// Nothing here is secret: names, and the key's public half.
//
// Never edit a pushed migration: add a new version (see db.Migration).
var migrations = []db.Migration{
	{Version: 1, Name: "create server setups", SQL: `
		CREATE TABLE serversetup_looks (
			host TEXT NOT NULL PRIMARY KEY,
			at   TEXT NOT NULL,
			look TEXT NOT NULL,
			kept TEXT NOT NULL
		) STRICT;
		CREATE TABLE serversetup_runs (
			id         TEXT NOT NULL PRIMARY KEY,
			host       TEXT NOT NULL,
			address    TEXT NOT NULL,
			state      TEXT NOT NULL,
			plan_hash  TEXT NOT NULL,
			basis      TEXT NOT NULL,
			after      TEXT NOT NULL,
			error      TEXT NOT NULL DEFAULT '',
			proved     INTEGER NOT NULL DEFAULT 0,
			entered    INTEGER NOT NULL DEFAULT 0,
			cancel     INTEGER NOT NULL DEFAULT 0,
			started_at TEXT NOT NULL,
			heard_at   TEXT NOT NULL,
			ended_at   TEXT NOT NULL DEFAULT ''
		) STRICT;
		CREATE INDEX serversetup_runs_host ON serversetup_runs (host, started_at);
		CREATE UNIQUE INDEX serversetup_runs_one_host ON serversetup_runs (host) WHERE state = 'running';
		CREATE UNIQUE INDEX serversetup_runs_one_address ON serversetup_runs (address) WHERE state = 'running';
		CREATE TABLE serversetup_steps (
			run_id     TEXT NOT NULL REFERENCES serversetup_runs(id) ON DELETE CASCADE,
			position   INTEGER NOT NULL,
			step       TEXT NOT NULL,
			name       TEXT NOT NULL,
			state      TEXT NOT NULL,
			detail     TEXT NOT NULL DEFAULT '',
			facts      TEXT NOT NULL DEFAULT '{}',
			attempt    INTEGER NOT NULL DEFAULT 0,
			log_from   INTEGER NOT NULL DEFAULT 0,
			log_kept   INTEGER NOT NULL DEFAULT 0,
			started_at TEXT NOT NULL DEFAULT '',
			ended_at   TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (run_id, position)
		) STRICT`},
}

func init() { db.Register(Domain, migrations...) }

// keepRuns is how many runs of a host ferrybox keeps, with their logs.
const keepRuns = 20

type repo struct {
	db  *sql.DB
	now func() time.Time
	// guard is how long a server waits for ferrybox's word, for every Run.
	guard time.Duration
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func optional(t *time.Time) string {
	if t == nil {
		return ""
	}
	return stamp(*t)
}

func parseTime(s string) *time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return nil
	}
	return &t
}

func (r *repo) saveLook(ctx context.Context, host string, l Look) error {
	look, err := json.Marshal(l)
	if err != nil {
		return err
	}
	kept, err := json.Marshal(l.kept)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO serversetup_looks (host, at, look, kept) VALUES (?, ?, ?, ?)
		ON CONFLICT (host) DO UPDATE SET at = excluded.at, look = excluded.look, kept = excluded.kept`, host, stamp(l.At), string(look), string(kept))
	return err
}

// look is the last look at a host, nil if there is none.
func (r *repo) look(ctx context.Context, host string) (*Look, error) {
	var look, kept string
	err := r.db.QueryRowContext(ctx, `SELECT look, kept FROM serversetup_looks WHERE host = ?`, host).Scan(&look, &kept)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l Look
	if err := errors.Join(json.Unmarshal([]byte(look), &l), json.Unmarshal([]byte(kept), &l.kept)); err != nil {
		return nil, fmt.Errorf("the look at %s: %w", host, err)
	}
	if l.Steps == nil {
		l.Steps = map[string]string{}
	}
	if l.Listening == nil {
		l.Listening = []Listener{}
	}
	return &l, nil
}

func (r *repo) insert(ctx context.Context, run Run, planHash string) error {
	basis, err := json.Marshal(run.basis)
	if err != nil {
		return err
	}
	after, err := json.Marshal(run.After)
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO serversetup_runs (id, host, address, state, plan_hash, basis, after, started_at, heard_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, run.ID, run.Host, run.basis.Address, run.State, planHash, string(basis), string(after), stamp(run.Started), stamp(run.Started)); err != nil {
		return busy(err)
	}
	for i, s := range run.Steps {
		if _, err := tx.ExecContext(ctx, `INSERT INTO serversetup_steps (run_id, position, step, name, state) VALUES (?, ?, ?, ?, ?)`,
			run.ID, i, s.ID, s.Name, s.State); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func busy(err error) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("%w: a setup of this server is running already", errConflict)
	}
	return err
}

// save writes what changes in a run, with all its steps.
func (r *repo) save(ctx context.Context, run *Run) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// cancel is asked for from outside the run, so it is only ever set here.
	if _, err := tx.ExecContext(ctx, `UPDATE serversetup_runs SET state = ?, error = ?, proved = ?, entered = ?, cancel = MAX(cancel, ?), heard_at = ?, ended_at = ? WHERE id = ?`,
		run.State, run.Error, run.proved, run.entered, run.cancel, stamp(run.heard), optional(run.Ended), run.ID); err != nil {
		return busy(err)
	}
	for i := range run.Steps {
		if err := saveStep(ctx, tx, run.ID, i, &run.Steps[i]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func saveStep(ctx context.Context, tx *sql.Tx, run string, i int, s *Step) error {
	facts, err := json.Marshal(s.Facts)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE serversetup_steps SET state = ?, detail = ?, facts = ?, attempt = ?, log_from = ?, log_kept = ?, started_at = ?, ended_at = ?
		WHERE run_id = ? AND position = ?`, s.State, s.Detail, string(facts), s.attempt, s.offset, s.kept, optional(s.Started), optional(s.Ended), run, i)
	return err
}

// again makes an ended run the active one of its server once more.
func (r *repo) again(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE serversetup_runs SET state = 'running', error = '', cancel = 0, ended_at = '', heard_at = ?
		WHERE id = ? AND state NOT IN ('running', 'done')`, stamp(r.now()), id)
	if err != nil {
		return busy(err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, fmt.Errorf("%w: that setup is running or done", errConflict))
	}
	return nil
}

// active is the running setup of a host, or of the same server under another
// name.
func (r *repo) active(ctx context.Context, host, address string) (string, error) {
	var id string
	err := r.db.QueryRowContext(ctx, `SELECT id FROM serversetup_runs WHERE state = 'running' AND (host = ? OR address = ?) LIMIT 1`, host, address).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// newer reports whether a later run of the same host has begun.
func (r *repo) newer(ctx context.Context, run Run) (bool, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM serversetup_runs WHERE host = ? AND id != ? AND started_at > ?`, run.Host, run.ID, stamp(run.Started)).Scan(&n)
	return n > 0, err
}

func (r *repo) get(ctx context.Context, id string) (Run, error) {
	list, err := r.query(ctx, `WHERE id = ?`, id)
	if err != nil {
		return Run{}, err
	}
	if len(list) == 0 {
		return Run{}, ErrNotFound
	}
	return list[0], nil
}

func (r *repo) ofHost(ctx context.Context, host string) ([]Run, error) {
	return r.query(ctx, `WHERE host = ? ORDER BY started_at DESC LIMIT 50`, host)
}

func (r *repo) running(ctx context.Context) ([]Run, error) {
	return r.query(ctx, `WHERE state = 'running' ORDER BY started_at`)
}

func (r *repo) query(ctx context.Context, where string, args ...any) ([]Run, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, host, state, basis, after, error, proved, entered, cancel, started_at, heard_at, ended_at FROM serversetup_runs `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var run Run
		var basis, after, started, heard, ended string
		if err := rows.Scan(&run.ID, &run.Host, &run.State, &basis, &after, &run.Error, &run.proved, &run.entered, &run.cancel, &started, &heard, &ended); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(basis), &run.basis), json.Unmarshal([]byte(after), &run.After)); err != nil {
			return nil, fmt.Errorf("setup %s: %w", run.ID, err)
		}
		if t := parseTime(started); t != nil {
			run.Started = *t
		}
		if t := parseTime(heard); t != nil {
			run.heard = *t
		}
		run.Ended = parseTime(ended)
		out = append(out, run)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		if out[i].Steps, err = r.steps(ctx, out[i].ID); err != nil {
			return nil, err
		}
		for j := range out[i].Steps {
			out[i].Steps[j].Guarded = j < len(out[i].basis.Steps) && out[i].basis.Steps[j].Guarded
		}
		out[i].GuardSeconds = int(r.guard.Seconds())
		out[i].Stopping = out[i].cancel && out[i].State == RunRunning
	}
	return out, nil
}

func (r *repo) steps(ctx context.Context, run string) ([]Step, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT step, name, state, detail, facts, attempt, log_from, log_kept, started_at, ended_at
		FROM serversetup_steps WHERE run_id = ? ORDER BY position`, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Step{}
	for rows.Next() {
		var s Step
		var facts, started, ended string
		if err := rows.Scan(&s.ID, &s.Name, &s.State, &s.Detail, &facts, &s.attempt, &s.offset, &s.kept, &started, &ended); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(facts), &s.Facts); err != nil {
			return nil, fmt.Errorf("setup %s, %s: %w", run, s.ID, err)
		}
		if s.Facts == nil {
			s.Facts = map[string]string{}
		}
		s.Started, s.Ended = parseTime(started), parseTime(ended)
		out = append(out, s)
	}
	return out, rows.Err()
}

// prune forgets the oldest runs of a host and says which.
func (r *repo) prune(ctx context.Context, host string) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id FROM serversetup_runs WHERE host = ? AND state != 'running' ORDER BY started_at DESC LIMIT -1 OFFSET ?`, host, keepRuns)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for _, id := range ids {
		if _, err := r.db.ExecContext(ctx, `DELETE FROM serversetup_runs WHERE id = ?`, id); err != nil {
			return nil, err
		}
	}
	return ids, nil
}
