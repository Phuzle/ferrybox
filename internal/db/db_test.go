package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func openT(t *testing.T, path string, r *Registry) *DB {
	t.Helper()
	d, err := OpenFile(context.Background(), path, r)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func tableExists(t *testing.T, d *DB, name string) bool {
	t.Helper()
	var n int
	if err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

func TestOpenAppliesDefaultMigrations(t *testing.T) {
	ws := t.TempDir()
	d, err := Open(context.Background(), ws)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if d.Path != filepath.Join(ws, FileName) {
		t.Errorf("Path = %q", d.Path)
	}
	if !tableExists(t, d, "settings") {
		t.Error("core migration did not create settings")
	}
	applied, err := d.Applied(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if applied[CoreDomain] != 1 {
		t.Errorf("Applied = %v, want core at 1", applied)
	}
	fi, err := os.Stat(d.Path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("db file mode = %o, want 600", perm)
	}
	var fk int
	if err := d.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Errorf("foreign_keys = %d (%v), want 1", fk, err)
	}
	var mode string
	if err := d.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Errorf("journal_mode = %q (%v), want wal", mode, err)
	}
}

func TestMigrationsApplyOnceAndInOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	r := NewRegistry()
	r.Register("zeta", Migration{Version: 1, Name: "z1", SQL: `CREATE TABLE z (id INTEGER PRIMARY KEY, a_id INTEGER REFERENCES a(id))`})
	r.Register(CoreDomain, Migration{Version: 1, Name: "c1", SQL: `CREATE TABLE c (id INTEGER PRIMARY KEY)`})
	var order []string
	r.Register("alpha",
		Migration{Version: 2, Name: "a2", Func: func(ctx context.Context, tx *sql.Tx) error {
			order = append(order, "alpha2")
			_, err := tx.ExecContext(ctx, `ALTER TABLE a ADD COLUMN note TEXT`)
			return err
		}},
		Migration{Version: 1, Name: "a1", Func: func(ctx context.Context, tx *sql.Tx) error {
			order = append(order, "alpha1")
			_, err := tx.ExecContext(ctx, `CREATE TABLE a (id INTEGER PRIMARY KEY)`)
			return err
		}},
	)
	d := openT(t, path, r)
	if got := strings.Join(order, ","); got != "alpha1,alpha2" {
		t.Errorf("order = %s", got)
	}
	rows, err := d.Query(`SELECT domain || version FROM schema_migrations ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	var recorded []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		recorded = append(recorded, s)
	}
	rows.Close()
	if got := strings.Join(recorded, ","); got != "core1,alpha1,alpha2,zeta1" {
		t.Errorf("applied order = %s, want core first then by name", got)
	}
	d.Close()

	// Reopening applies nothing again.
	order = nil
	openT(t, path, r)
	if len(order) != 0 {
		t.Errorf("reopen ran %v again", order)
	}
}

func TestNewMigrationAppliesOnReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	r := NewRegistry()
	r.Register("keys", Migration{Version: 1, Name: "create", SQL: `CREATE TABLE keys_t (id INTEGER PRIMARY KEY)`})
	openT(t, path, r).Close()

	r.Register("keys", Migration{Version: 2, Name: "add label", SQL: `ALTER TABLE keys_t ADD COLUMN label TEXT`})
	d := openT(t, path, r)
	if _, err := d.Exec(`INSERT INTO keys_t (label) VALUES ('x')`); err != nil {
		t.Fatalf("version 2 not applied: %v", err)
	}
	if a, _ := d.Applied(context.Background()); a["keys"] != 2 {
		t.Errorf("Applied = %v", a)
	}
}

func TestFailedMigrationRollsBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	r := NewRegistry()
	r.Register("bad",
		Migration{Version: 1, Name: "ok", SQL: `CREATE TABLE good (id INTEGER PRIMARY KEY)`},
		Migration{Version: 2, Name: "half", SQL: `CREATE TABLE half (id INTEGER); INSERT INTO nowhere VALUES (1)`},
	)
	if _, err := OpenFile(context.Background(), path, r); err == nil || !strings.Contains(err.Error(), "bad migration 2") {
		t.Fatalf("err = %v, want failure in bad migration 2", err)
	}
	d := openT(t, path, NewRegistry())
	if !tableExists(t, d, "good") {
		t.Error("version 1 should have stayed applied")
	}
	if tableExists(t, d, "half") {
		t.Error("failed version 2 left its table behind")
	}
	if a, _ := d.Applied(context.Background()); a["bad"] != 1 {
		t.Errorf("Applied = %v, want bad at 1", a)
	}
}

func TestNewerDatabaseRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	newer := NewRegistry()
	newer.Register("keys",
		Migration{Version: 1, Name: "one", SQL: `CREATE TABLE k1 (id INTEGER)`},
		Migration{Version: 2, Name: "two", SQL: `CREATE TABLE k2 (id INTEGER)`},
	)
	openT(t, path, newer).Close()

	older := NewRegistry()
	older.Register("keys", Migration{Version: 1, Name: "one", SQL: `CREATE TABLE k1 (id INTEGER)`})
	if _, err := OpenFile(context.Background(), path, older); !errors.Is(err, ErrNewerDatabase) {
		t.Fatalf("err = %v, want ErrNewerDatabase", err)
	}
}

func TestChangedMigrationRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	r := NewRegistry()
	r.Register("keys", Migration{Version: 1, Name: "one", SQL: `CREATE TABLE k1 (id INTEGER)`})
	openT(t, path, r).Close()

	changed := NewRegistry()
	changed.Register("keys", Migration{Version: 1, Name: "renamed", SQL: `CREATE TABLE k1 (id INTEGER)`})
	if _, err := OpenFile(context.Background(), path, changed); err == nil || !strings.Contains(err.Error(), "must not change") {
		t.Fatalf("err = %v", err)
	}
}

func TestGapRefused(t *testing.T) {
	r := NewRegistry()
	r.Register("keys", Migration{Version: 2, Name: "two", SQL: `SELECT 1`})
	if _, err := OpenFile(context.Background(), filepath.Join(t.TempDir(), "m.db"), r); err == nil || !strings.Contains(err.Error(), "skip version 1") {
		t.Fatalf("err = %v", err)
	}
}

func TestRegisterPanics(t *testing.T) {
	cases := map[string]func(r *Registry){
		"bad domain": func(r *Registry) { r.Register("Keys", Migration{Version: 1, Name: "x", SQL: "SELECT 1"}) },
		"version 0":  func(r *Registry) { r.Register("k", Migration{Version: 0, Name: "x", SQL: "SELECT 1"}) },
		"no name":    func(r *Registry) { r.Register("k", Migration{Version: 1, SQL: "SELECT 1"}) },
		"no body":    func(r *Registry) { r.Register("k", Migration{Version: 1, Name: "x"}) },
		"both bodies": func(r *Registry) {
			r.Register("k", Migration{Version: 1, Name: "x", SQL: "SELECT 1", Func: func(context.Context, *sql.Tx) error { return nil }})
		},
		"twice": func(r *Registry) {
			r.Register("k", Migration{Version: 1, Name: "x", SQL: "SELECT 1"})
			r.Register("k", Migration{Version: 1, Name: "y", SQL: "SELECT 1"})
		},
	}
	for name, f := range cases {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("no panic")
				}
			}()
			f(NewRegistry())
		})
	}
}

// Two processes (here: two handles) opening a fresh file at once must apply
// each migration exactly once.
func TestConcurrentOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	var mu sync.Mutex
	runs := 0
	r := NewRegistry()
	r.Register("keys", Migration{Version: 1, Name: "one", Func: func(ctx context.Context, tx *sql.Tx) error {
		mu.Lock()
		runs++
		mu.Unlock()
		_, err := tx.ExecContext(ctx, `CREATE TABLE k1 (id INTEGER)`)
		return err
	}})
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := OpenFile(context.Background(), path, r)
			if err != nil {
				errs <- err
				return
			}
			d.Close()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if runs != 1 {
		t.Errorf("migration ran %d times, want 1", runs)
	}
}
