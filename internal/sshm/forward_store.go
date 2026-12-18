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

const forwardCols = `id, host, kind, bind_addr, bind_port, target_host, target_port, enabled, created_at`

func scanForward(sc interface{ Scan(...any) error }) (Forward, error) {
	var f Forward
	err := sc.Scan(&f.ID, &f.Host, &f.Kind, &f.BindAddr, &f.BindPort, &f.TargetHost, &f.TargetPort, &f.Enabled, &f.Created)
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
// wants a port another saved forward has is ErrForwardConflict.
func (s *ForwardStore) Add(ctx context.Context, f Forward) (Forward, error) {
	if err := f.validate(); err != nil {
		return f, err
	}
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
	res, err := tx.ExecContext(ctx, `INSERT INTO ssh_forwards (host, kind, bind_addr, bind_port, target_host, target_port, enabled, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, f.Host, f.Kind, f.BindAddr, f.BindPort, f.TargetHost, f.TargetPort, f.Enabled, f.Created)
	if err != nil {
		return f, err
	}
	if f.ID, err = res.LastInsertId(); err != nil {
		return f, err
	}
	return f, tx.Commit()
}

// Remove deletes a saved forward.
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
