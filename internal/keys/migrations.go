package keys

import "github.com/Phuzle/ferrybox/internal/db"

// Domain is the keys package's migration domain in the metadata database.
const Domain = "keys"

// Never edit a pushed migration: add a new version (see db.Migration).
var migrations = []db.Migration{
	{Version: 1, Name: "create keys", SQL: `
		CREATE TABLE keys (
			id          TEXT NOT NULL PRIMARY KEY,
			name        TEXT NOT NULL UNIQUE,
			type        TEXT NOT NULL,
			bits        INTEGER NOT NULL,
			fingerprint TEXT NOT NULL UNIQUE,
			comment     TEXT NOT NULL DEFAULT '',
			public_key  TEXT NOT NULL,
			created_at  TEXT NOT NULL,
			location    TEXT NOT NULL,
			path        TEXT NOT NULL DEFAULT '',
			encrypted   INTEGER NOT NULL DEFAULT 0
		) STRICT;
		CREATE TABLE keys_hosts (
			key_id TEXT NOT NULL REFERENCES keys(id) ON DELETE CASCADE,
			host   TEXT NOT NULL,
			PRIMARY KEY (key_id, host)
		) STRICT`},
	// keys_hidden: keys the user hid from lists (display only: a hidden key
	// still signs and is still installed). By fingerprint, not keys.id, so
	// keys ferrybox does not hold (a file in ~/.ssh, an org-managed agent
	// key) can be hidden too; no foreign key, so a hide outlives a remove.
	{Version: 2, Name: "hidden keys", SQL: `
		CREATE TABLE keys_hidden (
			fingerprint TEXT NOT NULL PRIMARY KEY,
			label       TEXT NOT NULL DEFAULT '',
			hidden_at   TEXT NOT NULL
		) STRICT`},
}

func init() { db.Register(Domain, migrations...) }

// RegisterMigrations adds the keys migrations to r, for tests that open a
// database with their own registry.
func RegisterMigrations(r *db.Registry) { r.Register(Domain, migrations...) }
