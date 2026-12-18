package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"sync"
	"time"
)

// Migration is one step of a domain's schema. Exactly one of SQL and Func is
// set. Each migration runs in its own transaction, together with the row that
// records it, so it is applied whole or not at all.
//
// Rules:
//   - Versions of a domain start at 1 and have no gaps.
//   - Once pushed to main, a migration never changes: add a new version.
//     Open refuses a file whose recorded name for a version differs.
//   - Tables are prefixed with the domain where it helps (keys_..., sync_...).
//     A foreign key may point at another domain's table: SQLite checks it on
//     insert, not on CREATE, so the order domains run in does not matter.
type Migration struct {
	Version int
	Name    string
	SQL     string
	Func    func(ctx context.Context, tx *sql.Tx) error
}

// Registry holds the migrations of each domain.
type Registry struct {
	mu      sync.Mutex
	domains map[string]map[int]Migration
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{domains: map[string]map[int]Migration{}}
}

var defaultRegistry = NewRegistry()

// CoreDomain is the daemon's own domain. Open applies it before the others,
// which then run in name order.
const CoreDomain = "core"

var domainRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Register adds migrations for domain (a lower-case name such as "keys") to
// the registry that Open uses. Call it from an init function. It may be
// called more than once for a domain; it panics on a bad domain name, a bad
// migration, or a version registered twice.
func Register(domain string, migrations ...Migration) {
	defaultRegistry.Register(domain, migrations...)
}

// Register adds migrations for domain to r; see the package-level Register.
func (r *Registry) Register(domain string, migrations ...Migration) {
	if !domainRE.MatchString(domain) {
		panic(fmt.Sprintf("db: bad migration domain %q", domain))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.domains[domain]
	if m == nil {
		m = map[int]Migration{}
		r.domains[domain] = m
	}
	for _, mig := range migrations {
		switch {
		case mig.Version < 1:
			panic(fmt.Sprintf("db: %s migration %q: version must be 1 or more", domain, mig.Name))
		case mig.Name == "":
			panic(fmt.Sprintf("db: %s migration %d: no name", domain, mig.Version))
		case (mig.SQL == "") == (mig.Func == nil):
			panic(fmt.Sprintf("db: %s migration %d: set exactly one of SQL and Func", domain, mig.Version))
		}
		if _, dup := m[mig.Version]; dup {
			panic(fmt.Sprintf("db: %s migration %d registered twice", domain, mig.Version))
		}
		m[mig.Version] = mig
	}
}

type domainPlan struct {
	name       string
	migrations []Migration // sorted, versions 1..n
}

// plan returns the domains in the order they run, after checking each has
// no gaps.
func (r *Registry) plan() ([]domainPlan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []domainPlan
	for name, m := range r.domains {
		p := domainPlan{name: name}
		for _, mig := range m {
			p.migrations = append(p.migrations, mig)
		}
		sort.Slice(p.migrations, func(i, j int) bool { return p.migrations[i].Version < p.migrations[j].Version })
		for i, mig := range p.migrations {
			if mig.Version != i+1 {
				return nil, fmt.Errorf("db: %s migrations skip version %d", name, i+1)
			}
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].name == CoreDomain) != (out[j].name == CoreDomain) {
			return out[i].name == CoreDomain
		}
		return out[i].name < out[j].name
	})
	return out, nil
}

// ErrNewerDatabase means the file was migrated by a newer ferrybox.
var ErrNewerDatabase = errors.New("db: the database is from a newer ferrybox")

func (r *Registry) migrate(ctx context.Context, d *DB) error {
	plan, err := r.plan()
	if err != nil {
		return err
	}
	if _, err := d.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		domain     TEXT    NOT NULL,
		version    INTEGER NOT NULL,
		name       TEXT    NOT NULL,
		applied_at TEXT    NOT NULL,
		PRIMARY KEY (domain, version)
	) STRICT`); err != nil {
		return fmt.Errorf("db: create schema_migrations: %w", err)
	}
	for _, p := range plan {
		for _, mig := range p.migrations {
			if err := applyOne(ctx, d, p.name, mig); err != nil {
				return err
			}
		}
		var newest sql.NullInt64
		if err := d.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations WHERE domain = ?`, p.name).Scan(&newest); err != nil {
			return fmt.Errorf("db: %w", err)
		}
		if known := len(p.migrations); newest.Valid && int(newest.Int64) > known {
			return fmt.Errorf("%w: %s is at version %d, this build knows %d", ErrNewerDatabase, p.name, newest.Int64, known)
		}
	}
	return nil
}

// applyOne applies mig unless it is already recorded. The check and the
// change share one immediate transaction, so two processes opening the file
// at once cannot both apply it.
func applyOne(ctx context.Context, d *DB, domain string, mig Migration) (err error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("db: %s %d: %w", domain, mig.Version, err)
	}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()
	var name string
	switch err := tx.QueryRowContext(ctx, `SELECT name FROM schema_migrations WHERE domain = ? AND version = ?`, domain, mig.Version).Scan(&name); {
	case err == nil:
		if name != mig.Name {
			return fmt.Errorf("db: %s migration %d is recorded as %q but this build calls it %q; migrations must not change once pushed", domain, mig.Version, name, mig.Name)
		}
		return tx.Rollback()
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("db: %s %d: %w", domain, mig.Version, err)
	}
	if mig.SQL != "" {
		_, err = tx.ExecContext(ctx, mig.SQL)
	} else {
		err = mig.Func(ctx, tx)
	}
	if err != nil {
		return fmt.Errorf("db: %s migration %d (%s): %w", domain, mig.Version, mig.Name, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (domain, version, name, applied_at) VALUES (?, ?, ?, ?)`,
		domain, mig.Version, mig.Name, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("db: record %s %d: %w", domain, mig.Version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("db: commit %s %d: %w", domain, mig.Version, err)
	}
	return nil
}
