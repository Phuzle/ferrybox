// Package db is ferrybox's metadata database: one SQLite file in the
// workspace, opened through modernc.org/sqlite (no cgo), with migrations that
// each package registers for its own tables.
//
// A package adds its tables from an init function:
//
//	func init() {
//		db.Register("keys",
//			db.Migration{Version: 1, Name: "create keys", SQL: `CREATE TABLE keys (...)`},
//		)
//	}
//
// Open then applies every registered migration that the file lacks. See
// Migration and Register for the rules.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"modernc.org/sqlite" // also registers the "sqlite" driver
	sqlite3 "modernc.org/sqlite/lib"
)

// FileName is the metadata database's name inside the workspace.
const FileName = "ferrybox.db"

// DB is an open metadata database. Its embedded *sql.DB is safe for
// concurrent use; write transactions take SQLite's write lock when they
// begin (BEGIN IMMEDIATE), so they wait on each other instead of failing.
type DB struct {
	*sql.DB
	// Path is the database file.
	Path string
}

// Open opens (creating if needed) the metadata database in workspace and
// applies every migration registered with Register.
func Open(ctx context.Context, workspace string) (*DB, error) {
	return OpenFile(ctx, filepath.Join(workspace, FileName), defaultRegistry)
}

// OpenFile opens the database at path and applies the migrations in r. Tests
// use it with their own Registry; everything else uses Open.
func OpenFile(ctx context.Context, path string, r *Registry) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("db: %w", err)
	}
	// Create the file ourselves so it is 0600 from the start.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("db: %w", err)
	}
	f.Close()

	// Pragmas run in this order on every new connection. busy_timeout goes
	// first: switching to WAL takes a lock, and without the timeout a second
	// process opening the file at the same moment fails with SQLITE_BUSY.
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(10000)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	// On macOS fsync can leave writes in the drive's cache; these make
	// SQLite use F_FULLFSYNC for its syncs and checkpoints (no-ops elsewhere).
	q.Add("_pragma", "fullfsync(1)")
	q.Add("_pragma", "checkpoint_fullfsync(1)")
	q.Set("_txlock", "immediate")
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() + "?" + q.Encode()

	sqldb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("db: open %s: %w", path, err)
	}
	d := &DB{DB: sqldb, Path: path}
	if err := ping(ctx, d); err != nil {
		sqldb.Close()
		return nil, fmt.Errorf("db: open %s: %w", path, err)
	}
	if err := r.migrate(ctx, d); err != nil {
		sqldb.Close()
		return nil, err
	}
	return d, nil
}

// Applied returns the highest applied migration version of each domain.
func (d *DB) Applied(ctx context.Context) (map[string]int, error) {
	rows, err := d.QueryContext(ctx, `SELECT domain, MAX(version) FROM schema_migrations GROUP BY domain`)
	if err != nil {
		return nil, fmt.Errorf("db: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var domain string
		var v int
		if err := rows.Scan(&domain, &v); err != nil {
			return nil, fmt.Errorf("db: %w", err)
		}
		out[domain] = v
	}
	return out, rows.Err()
}

// ping opens the first connection. While a new file switches to WAL, SQLite
// returns SQLITE_BUSY to a second opener without waiting on busy_timeout, so
// retry that one error for a few seconds.
func ping(ctx context.Context, d *DB) error {
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := d.PingContext(ctx)
		if err == nil || !isBusy(err) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func isBusy(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_BUSY
}
