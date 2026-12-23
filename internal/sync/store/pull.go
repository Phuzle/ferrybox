package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// AddPulledTenant creates a tenant without a token: the daemon fetches its
// backups itself, so nothing can push as it until ResetToken makes one.
// Files of an earlier tenant are treated as AddTenant treats them.
func (s *Store) AddPulledTenant(ctx context.Context, name string) error {
	return s.addTenant(ctx, name, nil)
}

// SetUpPulled makes a job that has no backup yet, and its tenant if there is
// none, with what more writes: all in one transaction, so all or nothing.
// more must use the transaction only. A job that exists is an error.
func (s *Store) SetUpPulled(ctx context.Context, tenant, job string, keepDays, keepLast int, more func(*sql.Tx) error) error {
	if !protocol.ValidName(tenant) || !protocol.ValidName(job) {
		return fmt.Errorf("%q is not an app and a job", tenant+"/"+job)
	}
	gone, err := s.clearTenantDir(ctx, tenant)
	if gone != "" {
		defer s.deleteRemoved(gone)
	}
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := nowText(s.now())
	if _, err := tx.ExecContext(ctx, `INSERT INTO sync_tenants (name, created_at) VALUES (?, ?) ON CONFLICT DO NOTHING`, tenant, now); err != nil {
		return err
	}
	if err := more(tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sync_jobs (tenant, name, created_at, keep_days, keep_last) VALUES (?, ?, ?, ?, ?)`,
		tenant, job, now, keepDays, keepLast); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.changed(ChangedTenants)
	s.changed(ChangedSnapshots)
	return nil
}

// TenantDisabled reports whether a tenant's access is off.
func (s *Store) TenantDisabled(ctx context.Context, name string) (bool, error) {
	var off bool
	err := s.db.QueryRowContext(ctx, `SELECT disabled FROM sync_tenants WHERE name = ?`, name).Scan(&off)
	if errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("%s: %w", name, ErrTenantUnknown)
	}
	return off, err
}
