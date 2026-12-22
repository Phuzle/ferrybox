package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// TokenPrefix starts every token the daemon makes (protocol.md, section 7.2).
const TokenPrefix = "fbx_"

// TokenMaxBytes is the longest token a client may send.
const TokenMaxBytes = 256

var (
	// ErrTenantExists: AddTenant found a tenant with that name.
	ErrTenantExists = errors.New("tenant already exists")
	// ErrTenantUnknown: there is no tenant with that name.
	ErrTenantUnknown = errors.New("no such tenant")
	// ErrUnauthorized: the token is malformed or belongs to no tenant.
	ErrUnauthorized = errors.New("unknown token")
)

// A Tenant is one app that pushes backups, with its own token and blobs.
type Tenant struct {
	Name     string `json:"name"`
	Created  string `json:"created"`
	Disabled bool   `json:"disabled"`
	// CreateJobs lets a commit create a job that does not exist yet.
	CreateJobs bool `json:"createJobs"`
	// TokenCreated is when the current token was made; empty if none.
	TokenCreated string `json:"tokenCreated,omitempty"`
	Jobs         int64  `json:"jobs"`
	Snapshots    int64  `json:"snapshots"`
	Blobs        int64  `json:"blobs"`
	// StoredBytes is what the tenant's blobs take on disk (compressed).
	StoredBytes int64 `json:"storedBytes"`
}

// NewToken makes a token: "fbx_" and 43 base64url characters (32 random
// bytes).
func NewToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return TokenPrefix + base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// AddTenant creates a tenant and returns its first token. The token is not
// stored, only its SHA-256: show it to the user once. Files that an earlier
// tenant of that name left are never taken over: they are deleted if it was
// being removed, else moved aside (orphanPrefix).
func (s *Store) AddTenant(ctx context.Context, name string) (token string, err error) {
	token = NewToken()
	if err := s.addTenant(ctx, name, hashToken(token)); err != nil {
		return "", err
	}
	return token, nil
}

// addTenant is the one way a tenant is made, with files of an earlier one
// out of the way first. A nil tokenHash means that it has no token.
func (s *Store) addTenant(ctx context.Context, name string, tokenHash []byte) error {
	if !protocol.ValidName(name) {
		return fmt.Errorf("%q is not a valid tenant name: 1 to 63 of a-z, 0-9 and -, starting with a letter or digit", name)
	}
	gone, err := s.clearTenantDir(ctx, name)
	if gone != "" {
		defer s.deleteRemoved(gone)
	}
	if err != nil {
		return err
	}
	now := nowText(s.now())
	var hash, tokenCreated any
	if tokenHash != nil {
		hash, tokenCreated = tokenHash, now
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO sync_tenants (name, created_at, token_hash, token_created_at) VALUES (?, ?, ?, ?)`,
		name, now, hash, tokenCreated)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("%s: %w", name, ErrTenantExists)
	}
	if err == nil {
		s.changed(ChangedTenants)
	}
	return err
}

// ResetToken gives tenant a new token, replacing the old one at once.
func (s *Store) ResetToken(ctx context.Context, name string) (token string, err error) {
	token = NewToken()
	res, err := s.db.ExecContext(ctx, `UPDATE sync_tenants SET token_hash = ?, token_created_at = ? WHERE name = ?`,
		hashToken(token), nowText(s.now()), name)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", fmt.Errorf("%s: %w", name, ErrTenantUnknown)
	}
	s.changed(ChangedTenants)
	return token, nil
}

// SetTenantDisabled turns a tenant's access off or on. A disabled tenant's
// token gets 403 DENIED; its data stays.
func (s *Store) SetTenantDisabled(ctx context.Context, name string, disabled bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE sync_tenants SET disabled = ? WHERE name = ?`, disabled, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%s: %w", name, ErrTenantUnknown)
	}
	s.changed(ChangedTenants)
	return nil
}

// Tenants lists every tenant, by name, with what it stores.
func (s *Store) Tenants(ctx context.Context) ([]Tenant, error) { return s.tenantRows(ctx, "") }

// Tenant is one tenant as Tenants lists it, or ErrTenantUnknown.
func (s *Store) Tenant(ctx context.Context, name string) (Tenant, error) {
	if name != "" {
		list, err := s.tenantRows(ctx, name)
		if err != nil {
			return Tenant{}, err
		}
		if len(list) == 1 {
			return list[0], nil
		}
	}
	return Tenant{}, fmt.Errorf("%s: %w", name, ErrTenantUnknown)
}

// tenantRows reads the tenant called name, or every one when name is "".
func (s *Store) tenantRows(ctx context.Context, name string) ([]Tenant, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.name, t.created_at, t.disabled, t.create_jobs, COALESCE(t.token_created_at, ''),
			(SELECT COUNT(*) FROM sync_jobs j WHERE j.tenant = t.name),
			(SELECT COUNT(*) FROM sync_snapshots n WHERE n.tenant = t.name),
			(SELECT COUNT(*) FROM sync_blobs b WHERE b.tenant = t.name),
			(SELECT COALESCE(SUM(stored_size), 0) FROM sync_blobs b WHERE b.tenant = t.name)
		FROM sync_tenants t WHERE ? = '' OR t.name = ? ORDER BY t.name`, name, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Tenant
	for rows.Next() {
		var t Tenant
		if err := rows.Scan(&t.Name, &t.Created, &t.Disabled, &t.CreateJobs, &t.TokenCreated,
			&t.Jobs, &t.Snapshots, &t.Blobs, &t.StoredBytes); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Authenticate returns the tenant a token belongs to. A token that is
// malformed or unknown is ErrUnauthorized. The token is looked up by its
// SHA-256, then compared again in constant time.
func (s *Store) Authenticate(ctx context.Context, token string) (tenant string, disabled bool, err error) {
	if token == "" || len(token) > TokenMaxBytes {
		return "", false, ErrUnauthorized
	}
	h := hashToken(token)
	var stored []byte
	err = s.db.QueryRowContext(ctx, `SELECT name, disabled, token_hash FROM sync_tenants WHERE token_hash = ?`, h).
		Scan(&tenant, &disabled, &stored)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && subtle.ConstantTimeCompare(h, stored) != 1) {
		return "", false, ErrUnauthorized
	}
	if err != nil {
		return "", false, err
	}
	return tenant, disabled, nil
}

// tenantAllowsNewJobs reports whether a commit may create a job of tenant.
func tenantAllowsNewJobs(ctx context.Context, q querier, tenant string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT create_jobs FROM sync_tenants WHERE name = ?`, tenant).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("%s: %w", tenant, ErrTenantUnknown)
	}
	return ok, err
}
