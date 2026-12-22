package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// AddPulledTenant creates a tenant without a token: the daemon fetches its
// backups itself, so nothing can push as it until ResetToken makes one.
// Files of an earlier tenant are treated as AddTenant treats them.
func (s *Store) AddPulledTenant(ctx context.Context, name string) error {
	return s.addTenant(ctx, name, nil)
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
