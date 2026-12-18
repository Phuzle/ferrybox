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
}

func init() { db.Register(Domain, migrations...) }

// RegisterMigrations adds the keys migrations to r, for tests that open a
// database with their own registry.
func RegisterMigrations(r *db.Registry) { r.Register(Domain, migrations...) }
