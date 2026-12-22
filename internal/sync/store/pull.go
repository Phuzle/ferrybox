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
func (s *Store) AddPulledTenant(ctx context.Context, name string) error {
	if !protocol.ValidName(name) {
		return fmt.Errorf("%q is not a valid tenant name: 1 to 63 of a-z, 0-9 and -, starting with a letter or digit", name)
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO sync_tenants (name, created_at) VALUES (?, ?) ON CONFLICT (name) DO NOTHING`,
		name, nowText(s.now()))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%s: %w", name, ErrTenantExists)
	}
	s.changed(ChangedTenants)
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
