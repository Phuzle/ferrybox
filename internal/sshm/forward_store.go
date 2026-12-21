package sshm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
)

// ForwardsDomain is the saved forwards' migration domain.
const ForwardsDomain = "forwards"

// Never edit a pushed migration: add a new version (see db.Migration).
var forwardMigrations = []db.Migration{
	{Version: 1, Name: "create ssh forwards", SQL: `
		CREATE TABLE ssh_forwards (
			id          INTEGER PRIMARY KEY,
			host        TEXT NOT NULL,
			kind        TEXT NOT NULL CHECK (kind IN ('L', 'R', 'D')),
			bind_addr   TEXT NOT NULL DEFAULT '',
			bind_port   INTEGER NOT NULL,
			target_host TEXT NOT NULL DEFAULT '',
			target_port INTEGER NOT NULL DEFAULT 0,
			enabled     INTEGER NOT NULL DEFAULT 1,
			created_at  TEXT NOT NULL
		) STRICT`},
	// public: binds other machines can reach need the user's say-so (forwards
	// saved before keep running and show as public). ssh_forward_procs: the
	// ssh processes running, so a daemon that crashed stops them next start.
	{Version: 2, Name: "public forwards and running ssh", SQL: `
		ALTER TABLE ssh_forwards ADD COLUMN public INTEGER NOT NULL DEFAULT 0;
		UPDATE ssh_forwards SET public = 1
			WHERE NOT (bind_addr = '' OR lower(bind_addr) = 'localhost' OR bind_addr LIKE '127.%' OR bind_addr = '::1');
		CREATE TABLE ssh_forward_procs (
			pid        INTEGER PRIMARY KEY,
			forward_id INTEGER NOT NULL,
			command    TEXT NOT NULL,
			started_at TEXT NOT NULL
		) STRICT`},
	// via, instance: SSM forwards (T-41) run aws ssm start-session through
	// an instance; host is then the AWS profile.
	{Version: 3, Name: "ssm forwards", SQL: `
		ALTER TABLE ssh_forwards ADD COLUMN via TEXT NOT NULL DEFAULT '' CHECK (via IN ('', 'ssm'));
		ALTER TABLE ssh_forwards ADD COLUMN instance TEXT NOT NULL DEFAULT ''`},
	// region: the AWS region an SSM forward runs in ('' = the profile's).
	{Version: 4, Name: "ssm forward region", SQL: `
		ALTER TABLE ssh_forwards ADD COLUMN region TEXT NOT NULL DEFAULT ''`},
	// A forward's log and connection history (T-66, forward_log.go),
	// deleted with it. AUTOINCREMENT: a log id is never used twice, so
	// ?since= cannot skip lines.
	{Version: 5, Name: "forward log and history", SQL: `
		CREATE TABLE ssh_forward_log (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			forward_id INTEGER NOT NULL REFERENCES ssh_forwards (id) ON DELETE CASCADE,
			at         TEXT NOT NULL,
			stream     TEXT NOT NULL CHECK (stream IN ('ferrybox', 'stdout', 'stderr')),
			text       TEXT NOT NULL
		) STRICT;
		CREATE INDEX ssh_forward_log_forward ON ssh_forward_log (forward_id, id);
		CREATE TABLE ssh_forward_history (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			forward_id  INTEGER NOT NULL REFERENCES ssh_forwards (id) ON DELETE CASCADE,
			at          TEXT NOT NULL,
			event       TEXT NOT NULL,
			local_port  INTEGER NOT NULL DEFAULT 0,
			profile     TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0,
			reason      TEXT NOT NULL DEFAULT '',
			count       INTEGER NOT NULL DEFAULT 1,
			last_at     TEXT NOT NULL DEFAULT ''
		) STRICT;
		CREATE INDEX ssh_forward_history_forward ON ssh_forward_history (forward_id, id)`},
	// kubectl forwards (T-43): via 'kubectl', host the kubeconfig context,
	// resource svc/<name> or pod/<name> in namespace. via's CHECK cannot
	// be changed in place, and rebuilding the table would cascade-delete
	// the logs (foreign keys are on), so via is swapped for a new column
	// with the wider CHECK, keeping its values and its place last.
	{Version: 6, Name: "kubectl forwards", SQL: `
		ALTER TABLE ssh_forwards ADD COLUMN namespace TEXT NOT NULL DEFAULT '';
		ALTER TABLE ssh_forwards ADD COLUMN resource TEXT NOT NULL DEFAULT '';
		ALTER TABLE ssh_forwards ADD COLUMN via_new TEXT NOT NULL DEFAULT '' CHECK (via_new IN ('', 'ssm', 'kubectl'));
		UPDATE ssh_forwards SET via_new = via;
		ALTER TABLE ssh_forwards DROP COLUMN via;
		ALTER TABLE ssh_forwards RENAME COLUMN via_new TO via`},
}

func init() { db.Register(ForwardsDomain, forwardMigrations...) }

// RegisterForwardMigrations adds the forwards migrations to r, for tests.
func RegisterForwardMigrations(r *db.Registry) { r.Register(ForwardsDomain, forwardMigrations...) }

var (
	// ErrForwardUnknown: no saved forward has that id.
	ErrForwardUnknown = errors.New("no such forward")
	// ErrForwardConflict: another saved forward wants the same port.
	ErrForwardConflict = errors.New("port already used by a saved forward")
)

// ForwardStore keeps saved forwards in the metadata database.
type ForwardStore struct {
	DB  *sql.DB
	Now func() time.Time
}

// NewForwardStore returns a ForwardStore on d, which must have the forwards
// migrations applied.
func NewForwardStore(d *sql.DB) *ForwardStore { return &ForwardStore{DB: d, Now: time.Now} }

const forwardCols = `id, host, kind, bind_addr, bind_port, target_host, target_port, public, enabled, created_at, via, instance, region, namespace, resource`

func scanForward(sc interface{ Scan(...any) error }) (Forward, error) {
	var f Forward
	err := sc.Scan(&f.ID, &f.Host, &f.Kind, &f.BindAddr, &f.BindPort, &f.TargetHost, &f.TargetPort, &f.Public, &f.Enabled, &f.Created, &f.Via, &f.Instance, &f.Region, &f.Namespace, &f.Resource)
	// Public is whether it is exposed: Add refuses an exposed forward the
	// user did not mark -public. Migration v2 set the column for forwards
	// saved before with SQL, which does not judge every address as
	// loopbackBind does (127.example.com, ::ffff:127.0.0.1), so Exposed
	// decides here.
	f.Public = f.Exposed()
	return f, err
}

// List returns every saved forward, by id.
func (s *ForwardStore) List(ctx context.Context) ([]Forward, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+forwardCols+` FROM ssh_forwards ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Forward{}
	for rows.Next() {
		f, err := scanForward(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// Get returns one saved forward.
func (s *ForwardStore) Get(ctx context.Context, id int64) (Forward, error) {
	f, err := scanForward(s.DB.QueryRowContext(ctx, `SELECT `+forwardCols+` FROM ssh_forwards WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return f, fmt.Errorf("forward %d: %w", id, ErrForwardUnknown)
	}
	return f, err
}

// conflict returns a saved forward, other than f itself, that overlaps f
// (the same local port, or the same remote port on the same host).
func (s *ForwardStore) conflict(ctx context.Context, tx *sql.Tx, f Forward) (*Forward, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+forwardCols+` FROM ssh_forwards WHERE bind_port = ? AND id != ?`, f.BindPort, f.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		o, err := scanForward(rows)
		if err != nil {
			return nil, err
		}
		remoteClash := f.Kind == "R" && o.Kind == "R" && f.BindPort != 0 && o.Host == f.Host && o.BindAddr == f.BindAddr
		if overlap(f, o) || remoteClash {
			return &o, nil
		}
	}
	return nil, rows.Err()
}

// Add saves f (its ID and Created are set) and returns it. A forward that
// wants a port another saved forward has is ErrForwardConflict; one that
// binds where other machines can reach it, without Public, ErrNotPublic.
func (s *ForwardStore) Add(ctx context.Context, f Forward) (Forward, error) {
	if err := f.validate(); err != nil {
		return f, err
	}
	if err := f.checkPublic(); err != nil {
		return f, err
	}
	f.Public = f.Exposed() // -public on a loopback bind means nothing
	f.ID = 0
	f.Created = s.Now().UTC().Format(time.RFC3339)
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return f, err
	}
	defer tx.Rollback()
	if o, err := s.conflict(ctx, tx, f); err != nil {
		return f, err
	} else if o != nil {
		return f, fmt.Errorf("%s: %w (%d: %s %s)", f, ErrForwardConflict, o.ID, o.Host, o)
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO ssh_forwards (host, kind, bind_addr, bind_port, target_host, target_port, public, enabled, created_at, via, instance, region, namespace, resource)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, f.Host, f.Kind, f.BindAddr, f.BindPort, f.TargetHost, f.TargetPort, f.Public, f.Enabled, f.Created, f.Via, f.Instance, f.Region, f.Namespace, f.Resource)
	if err != nil {
		return f, err
	}
	if f.ID, err = res.LastInsertId(); err != nil {
		return f, err
	}
	return f, tx.Commit()
}

// Remove deletes a saved forward, with its log and history.
func (s *ForwardStore) Remove(ctx context.Context, id int64) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM ssh_forwards WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("forward %d: %w", id, ErrForwardUnknown)
	}
	return nil
}

// SetEnabled switches a saved forward on or off.
func (s *ForwardStore) SetEnabled(ctx context.Context, id int64, on bool) (Forward, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE ssh_forwards SET enabled = ? WHERE id = ?`, on, id)
	if err != nil {
		return Forward{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Forward{}, fmt.Errorf("forward %d: %w", id, ErrForwardUnknown)
	}
	return s.Get(ctx, id)
}

// SetProfile changes the AWS profile an SSM forward runs as.
func (s *ForwardStore) SetProfile(ctx context.Context, id int64, profile string) (Forward, error) {
	if err := ValidAWSProfile(profile); err != nil {
		return Forward{}, err
	}
	f, err := s.Get(ctx, id)
	if err != nil {
		return f, err
	}
	if f.Via != ViaSSM {
		return f, fmt.Errorf("forward %d: %w", id, errNotSSM)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE ssh_forwards SET host = ? WHERE id = ?`, profile, id); err != nil {
		return f, err
	}
	return s.Get(ctx, id)
}

// errNotSSM: only an SSM forward has an AWS profile to change.
var errNotSSM = errors.New("not an SSM forward: only those have an AWS profile")

// recordProc remembers a running ssh, by pid (its process group) and the
// command line ps shows for it.
func (s *ForwardStore) recordProc(ctx context.Context, pid int, id int64, command string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT OR REPLACE INTO ssh_forward_procs (pid, forward_id, command, started_at) VALUES (?, ?, ?, ?)`,
		pid, id, command, s.Now().UTC().Format(time.RFC3339))
	return err
}

// forgetProc drops a recorded ssh once it has ended.
func (s *ForwardStore) forgetProc(ctx context.Context, pid int) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM ssh_forward_procs WHERE pid = ?`, pid)
	return err
}

type procRow struct {
	pid     int
	command string
}

// procs lists the recorded ssh processes.
func (s *ForwardStore) procs(ctx context.Context) ([]procRow, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT pid, command FROM ssh_forward_procs ORDER BY pid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []procRow
	for rows.Next() {
		var p procRow
		if err := rows.Scan(&p.pid, &p.command); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
