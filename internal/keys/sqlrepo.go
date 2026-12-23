package keys

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SQLRepo is the Repo in the metadata database (tables keys and keys_hosts,
// created by this package's migrations).
type SQLRepo struct {
	DB *sql.DB
}

// NewSQLRepo returns a Repo on db, which must have the keys migrations
// applied (db.Open does that).
func NewSQLRepo(db *sql.DB) *SQLRepo { return &SQLRepo{DB: db} }

const keyColumns = `id, name, type, bits, fingerprint, comment, public_key, created_at, location, path, encrypted`

func (r *SQLRepo) Add(k Key) error {
	return r.write(func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO keys (`+keyColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			k.ID, k.Name, string(k.Type), k.Bits, k.Fingerprint, k.Comment, k.PublicKey,
			k.Created.UTC().Format(time.RFC3339Nano), string(k.Location), k.Path, k.Encrypted)
		if err != nil {
			return uniqueError(err, k)
		}
		return putHosts(ctx, tx, k)
	})
}

func (r *SQLRepo) Update(k Key) error {
	return r.write(func(ctx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE keys SET name = ?, type = ?, bits = ?, fingerprint = ?, comment = ?,
			public_key = ?, created_at = ?, location = ?, path = ?, encrypted = ? WHERE id = ?`,
			k.Name, string(k.Type), k.Bits, k.Fingerprint, k.Comment, k.PublicKey,
			k.Created.UTC().Format(time.RFC3339Nano), string(k.Location), k.Path, k.Encrypted, k.ID)
		if err != nil {
			return uniqueError(err, k)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: %s", ErrNotFound, k.ID)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM keys_hosts WHERE key_id = ?`, k.ID); err != nil {
			return err
		}
		return putHosts(ctx, tx, k)
	})
}

func (r *SQLRepo) Get(id string) (Key, error) {
	keys, err := r.query(`WHERE id = ?`, id)
	if err != nil {
		return Key{}, err
	}
	if len(keys) == 0 {
		return Key{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return keys[0], nil
}

func (r *SQLRepo) List() ([]Key, error) { return r.query(``) }

func (r *SQLRepo) Delete(id string) error {
	return r.write(func(ctx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM keys WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		return nil
	})
}

func (r *SQLRepo) AddHost(id, host string) error {
	return r.write(func(ctx context.Context, tx *sql.Tx) error {
		if err := keyExists(ctx, tx, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO keys_hosts (key_id, host) VALUES (?, ?)`, id, host)
		return err
	})
}

func (r *SQLRepo) RemoveHost(id, host string) error {
	return r.write(func(ctx context.Context, tx *sql.Tx) error {
		if err := keyExists(ctx, tx, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM keys_hosts WHERE key_id = ? AND host = ?`, id, host)
		return err
	})
}

func (r *SQLRepo) Rotating(id string) (string, error) {
	var other string
	err := r.DB.QueryRowContext(context.Background(), `SELECT CASE WHEN old_key = ?1 THEN new_name ELSE old_name END
		FROM keys_rotations WHERE state = 'active' AND (old_key = ?1 OR new_key = ?1) LIMIT 1`, id).Scan(&other)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("keys: %w", err)
	}
	return other, nil
}

func (r *SQLRepo) Hide(h HiddenKey) error {
	return r.write(func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO keys_hidden (fingerprint, label, hidden_at) VALUES (?, ?, ?)
			ON CONFLICT (fingerprint) DO UPDATE SET label = excluded.label, hidden_at = excluded.hidden_at`,
			h.Fingerprint, h.Label, h.HiddenAt.UTC().Format(time.RFC3339Nano))
		return err
	})
}

func (r *SQLRepo) Unhide(fingerprint string) error {
	return r.write(func(ctx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM keys_hidden WHERE fingerprint = ?`, fingerprint)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: %s", ErrNotHidden, fingerprint)
		}
		return nil
	})
}

func (r *SQLRepo) HiddenKeys() ([]HiddenKey, error) {
	rows, err := r.DB.QueryContext(context.Background(), `SELECT fingerprint, label, hidden_at FROM keys_hidden ORDER BY fingerprint`)
	if err != nil {
		return nil, fmt.Errorf("keys: %w", err)
	}
	defer rows.Close()
	out := []HiddenKey{}
	for rows.Next() {
		var h HiddenKey
		var at string
		if err := rows.Scan(&h.Fingerprint, &h.Label, &at); err != nil {
			return nil, fmt.Errorf("keys: %w", err)
		}
		if h.HiddenAt, err = time.Parse(time.RFC3339Nano, at); err != nil {
			return nil, fmt.Errorf("keys: hidden %s: bad hidden_at %q", h.Fingerprint, at)
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func keyExists(ctx context.Context, tx *sql.Tx, id string) error {
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM keys WHERE id = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return err
}

func (r *SQLRepo) write(f func(context.Context, *sql.Tx) error) (err error) {
	ctx := context.Background()
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("keys: %w", err)
	}
	if err := f(ctx, tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func putHosts(ctx context.Context, tx *sql.Tx, k Key) error {
	for _, h := range k.Hosts {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO keys_hosts (key_id, host) VALUES (?, ?)`, k.ID, h); err != nil {
			return err
		}
	}
	return nil
}

func (r *SQLRepo) query(where string, args ...any) ([]Key, error) {
	ctx := context.Background()
	rows, err := r.DB.QueryContext(ctx, `SELECT `+keyColumns+` FROM keys `+where+` ORDER BY name`, args...)
	if err != nil {
		return nil, fmt.Errorf("keys: %w", err)
	}
	defer rows.Close()
	var out []Key
	byID := map[string]int{}
	for rows.Next() {
		var k Key
		var typ, loc, created string
		if err := rows.Scan(&k.ID, &k.Name, &typ, &k.Bits, &k.Fingerprint, &k.Comment, &k.PublicKey,
			&created, &loc, &k.Path, &k.Encrypted); err != nil {
			return nil, fmt.Errorf("keys: %w", err)
		}
		k.Type, k.Location = Type(typ), Location(loc)
		if k.Created, err = time.Parse(time.RFC3339Nano, created); err != nil {
			return nil, fmt.Errorf("keys: key %s: bad created_at %q", k.ID, created)
		}
		k.Hosts = []string{}
		byID[k.ID] = len(out)
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("keys: %w", err)
	}
	rows.Close()
	if len(out) == 0 {
		return out, nil
	}
	hrows, err := r.DB.QueryContext(ctx, `SELECT key_id, host FROM keys_hosts ORDER BY host`)
	if err != nil {
		return nil, fmt.Errorf("keys: %w", err)
	}
	defer hrows.Close()
	for hrows.Next() {
		var id, host string
		if err := hrows.Scan(&id, &host); err != nil {
			return nil, fmt.Errorf("keys: %w", err)
		}
		if i, ok := byID[id]; ok {
			out[i].Hosts = append(out[i].Hosts, host)
		}
	}
	return out, hrows.Err()
}

func uniqueError(err error, k Key) error {
	msg := err.Error()
	switch {
	case !strings.Contains(msg, "UNIQUE constraint failed"):
		return fmt.Errorf("keys: %w", err)
	case strings.Contains(msg, "keys.name"):
		return fmt.Errorf("%w: %q", ErrNameTaken, k.Name)
	default:
		return fmt.Errorf("%w: %s", ErrExists, k.ID)
	}
}

var _ Repo = (*SQLRepo)(nil)
var _ Repo = (*MemRepo)(nil)
