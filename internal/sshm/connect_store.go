package sshm

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
)

// LoginDomain is the migration domain for what runs on login. It is apart
// from Domain so the two files can change on their own; a group's login
// follows the group in ssh_groups (renamed or deleted with it) by foreign
// key.
const LoginDomain = "sshm_login"

// Never edit a pushed migration: add a new version (see db.Migration).
var loginMigrations = []db.Migration{
	{Version: 1, Name: "create login snippets and env for hosts and groups", SQL: `
		CREATE TABLE ssh_host_login (
			host       TEXT NOT NULL PRIMARY KEY,
			login      TEXT NOT NULL,
			updated_at TEXT NOT NULL
		) STRICT;
		CREATE TABLE ssh_group_login (
			group_name TEXT NOT NULL PRIMARY KEY REFERENCES ssh_groups(name) ON UPDATE CASCADE ON DELETE CASCADE,
			login      TEXT NOT NULL,
			updated_at TEXT NOT NULL
		) STRICT`},
}

func init() { db.Register(LoginDomain, loginMigrations...) }

// RegisterLoginMigrations adds the login migrations to r (with
// RegisterMigrations, for tests with their own registry).
func RegisterLoginMigrations(r *db.Registry) { r.Register(LoginDomain, loginMigrations...) }

// LoginStore keeps each host's and group's Login.
type LoginStore struct {
	DB  *sql.DB
	Now func() time.Time
}

// NewLoginStore returns a LoginStore on d, which must have the sshm and
// sshm_login migrations applied (db.Open does that).
func NewLoginStore(d *sql.DB) *LoginStore { return &LoginStore{DB: d, Now: time.Now} }

func (s *LoginStore) get(ctx context.Context, q, key string) (Login, error) {
	var raw string
	err := s.DB.QueryRowContext(ctx, q, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Login{}, nil
	}
	if err != nil {
		return Login{}, err
	}
	var l Login
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		return Login{}, fmt.Errorf("login for %q: %w", key, err)
	}
	return l, nil
}

// Host returns host's own Login (not its group's).
func (s *LoginStore) Host(ctx context.Context, host string) (Login, error) {
	return s.get(ctx, `SELECT login FROM ssh_host_login WHERE host = ?`, host)
}

// Group returns group's Login.
func (s *LoginStore) Group(ctx context.Context, group string) (Login, error) {
	return s.get(ctx, `SELECT login FROM ssh_group_login WHERE group_name = ?`, group)
}

// For returns what runs when logging in to host in group ("" for none):
// the group's, then the host's.
func (s *LoginStore) For(ctx context.Context, host, group string) (Login, error) {
	var g Login
	if group != "" {
		var err error
		if g, err = s.Group(ctx, group); err != nil {
			return Login{}, err
		}
	}
	h, err := s.Host(ctx, host)
	if err != nil {
		return Login{}, err
	}
	return g.Merge(h), nil
}

func (s *LoginStore) put(ctx context.Context, insert, del, key string, l Login) error {
	if err := l.Validate(); err != nil {
		return err
	}
	if l.Empty() {
		_, err := s.DB.ExecContext(ctx, del, key)
		return err
	}
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, insert, key, string(raw), s.Now().UTC().Format(time.RFC3339Nano))
	return err
}

// SetHost stores host's Login; an empty one deletes it.
func (s *LoginStore) SetHost(ctx context.Context, host string, l Login) error {
	if err := validName(host); err != nil {
		return err
	}
	return s.put(ctx, `INSERT INTO ssh_host_login (host, login, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (host) DO UPDATE SET login = excluded.login, updated_at = excluded.updated_at`,
		`DELETE FROM ssh_host_login WHERE host = ?`, host, l)
}

// SetGroup stores group's Login; an empty one deletes it. The group must
// exist (ErrNoGroup).
func (s *LoginStore) SetGroup(ctx context.Context, group string, l Login) error {
	err := s.put(ctx, `INSERT INTO ssh_group_login (group_name, login, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (group_name) DO UPDATE SET login = excluded.login, updated_at = excluded.updated_at`,
		`DELETE FROM ssh_group_login WHERE group_name = ?`, group, l)
	if err != nil && strings.Contains(err.Error(), "FOREIGN KEY") {
		return fmt.Errorf("%w %q", ErrNoGroup, group)
	}
	return err
}

// DeleteHost forgets host's Login (when the host is removed).
func (s *LoginStore) DeleteHost(ctx context.Context, host string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM ssh_host_login WHERE host = ?`, host)
	return err
}
