package sshm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
)

// Domain is the sshm package's migration domain in the metadata database.
const Domain = "sshm"

// Never edit a pushed migration: add a new version (see db.Migration).
var migrations = []db.Migration{
	{Version: 1, Name: "create ssh groups and host metadata", SQL: `
		CREATE TABLE ssh_groups (
			name       TEXT NOT NULL PRIMARY KEY,
			created_at TEXT NOT NULL
		) STRICT;
		CREATE TABLE ssh_hosts (
			name       TEXT NOT NULL PRIMARY KEY,
			group_name TEXT REFERENCES ssh_groups(name) ON UPDATE CASCADE ON DELETE SET NULL,
			container  TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		) STRICT`},
}

func init() { db.Register(Domain, migrations...) }

// RegisterMigrations adds the sshm migrations to r, for tests that open a
// database with their own registry.
func RegisterMigrations(r *db.Registry) { r.Register(Domain, migrations...) }

// Meta is what ferrybox knows about a host beyond its ssh_config lines.
// It is keyed by host name, so hosts from the user's file have it too.
type Meta struct {
	Name string `json:"name"`
	// Group is the folder the host is in ("" for none).
	Group string `json:"group,omitempty"`
	// Container is a Docker container to exec into after logging in.
	Container string `json:"container,omitempty"`
}

// Group is a folder of hosts.
type Group struct {
	Name  string `json:"name"`
	Hosts int    `json:"hosts"`
}

// MetaStore keeps Meta and groups in the metadata database.
type MetaStore struct {
	DB  *sql.DB
	Now func() time.Time
}

// NewMetaStore returns a MetaStore on d, which must have the sshm
// migrations applied (db.Open does that).
func NewMetaStore(d *sql.DB) *MetaStore { return &MetaStore{DB: d, Now: time.Now} }

func (s *MetaStore) now() string { return s.Now().UTC().Format(time.RFC3339Nano) }

// ErrNoGroup means a group does not exist.
var ErrNoGroup = errors.New("no such group")

func validGroup(name string) error {
	if strings.TrimSpace(name) != name || name == "" || hasControl(name) || len(name) > 100 {
		return fmt.Errorf("group name %q: use 1 to 100 characters, no control characters, no spaces at the ends", name)
	}
	return nil
}

// Get returns name's metadata (only Name set if there is none).
func (s *MetaStore) Get(ctx context.Context, name string) (Meta, error) {
	m := Meta{Name: name}
	var group sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT group_name, container FROM ssh_hosts WHERE name = ?`, name).Scan(&group, &m.Container)
	if errors.Is(err, sql.ErrNoRows) {
		return m, nil
	}
	m.Group = group.String
	return m, err
}

// All returns every host's metadata, by name.
func (s *MetaStore) All(ctx context.Context) (map[string]Meta, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT name, group_name, container FROM ssh_hosts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Meta{}
	for rows.Next() {
		var m Meta
		var group sql.NullString
		if err := rows.Scan(&m.Name, &group, &m.Container); err != nil {
			return nil, err
		}
		m.Group = group.String
		out[m.Name] = m
	}
	return out, rows.Err()
}

// Put stores m, making its group if it does not exist yet. Metadata with no
// group and no container is deleted.
func (s *MetaStore) Put(ctx context.Context, m Meta) error {
	if err := validName(m.Name); err != nil {
		return err
	}
	if m.Group != "" {
		if err := validGroup(m.Group); err != nil {
			return err
		}
	}
	if hasControl(m.Container) || strings.ContainsAny(m.Container, " \t") {
		return fmt.Errorf("container name %q has a space or a control character", m.Container)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if m.Group == "" && m.Container == "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM ssh_hosts WHERE name = ?`, m.Name); err != nil {
			return err
		}
		return tx.Commit()
	}
	var group any
	if m.Group != "" {
		group = m.Group
		if _, err := tx.ExecContext(ctx, `INSERT INTO ssh_groups (name, created_at) VALUES (?, ?) ON CONFLICT DO NOTHING`, m.Group, s.now()); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ssh_hosts (name, group_name, container, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET group_name = excluded.group_name, container = excluded.container, updated_at = excluded.updated_at`,
		m.Name, group, m.Container, s.now())
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Delete forgets name's metadata.
func (s *MetaStore) Delete(ctx context.Context, name string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM ssh_hosts WHERE name = ?`, name)
	return err
}

// Groups lists the groups by name, with how many hosts each has.
func (s *MetaStore) Groups(ctx context.Context) ([]Group, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT g.name, COUNT(h.name) FROM ssh_groups g
		LEFT JOIN ssh_hosts h ON h.group_name = g.name GROUP BY g.name ORDER BY g.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Group
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.Name, &g.Hosts); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// AddGroup makes an empty group (nothing if it exists).
func (s *MetaStore) AddGroup(ctx context.Context, name string) error {
	if err := validGroup(name); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO ssh_groups (name, created_at) VALUES (?, ?) ON CONFLICT DO NOTHING`, name, s.now())
	return err
}

// RemoveGroup deletes a group; its hosts stay, in no group.
func (s *MetaStore) RemoveGroup(ctx context.Context, name string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM ssh_groups WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w %q", ErrNoGroup, name)
	}
	// Hosts left with nothing else to remember are forgotten.
	if _, err := tx.ExecContext(ctx, `DELETE FROM ssh_hosts WHERE group_name IS NULL AND container = ''`); err != nil {
		return err
	}
	return tx.Commit()
}

// RenameGroup renames a group; its hosts follow.
func (s *MetaStore) RenameGroup(ctx context.Context, from, to string) error {
	if err := validGroup(to); err != nil {
		return err
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE ssh_groups SET name = ? WHERE name = ?`, to, from)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return fmt.Errorf("a group named %q already exists", to)
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w %q", ErrNoGroup, from)
	}
	return nil
}
