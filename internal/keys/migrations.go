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

// RotateDomain is the migration domain of key rotations (internal/keys/rotate
// reads and writes them). It is here because Manager.Remove must see them:
// a key in an active rotation is not removed.
const RotateDomain = "keys_rotate"

// No foreign keys to keys: a rotation's record outlives the old key.
// The names of the keys are kept for that. Nothing here is secret.
var rotateMigrations = []db.Migration{
	{Version: 1, Name: "create key rotations", SQL: `
		CREATE TABLE keys_rotations (
			id         TEXT NOT NULL PRIMARY KEY,
			old_key    TEXT NOT NULL,
			old_name   TEXT NOT NULL,
			new_key    TEXT NOT NULL,
			new_name   TEXT NOT NULL,
			made_new   INTEGER NOT NULL DEFAULT 0,
			state      TEXT NOT NULL,
			created_at TEXT NOT NULL,
			ended_at   TEXT NOT NULL DEFAULT ''
		) STRICT;
		CREATE UNIQUE INDEX keys_rotations_old ON keys_rotations (old_key) WHERE state = 'active';
		CREATE TABLE keys_rotation_servers (
			rotation_id TEXT NOT NULL REFERENCES keys_rotations(id) ON DELETE CASCADE,
			id          INTEGER NOT NULL,
			dest        TEXT NOT NULL,
			kind        TEXT NOT NULL,
			address     TEXT NOT NULL DEFAULT '',
			hosts       TEXT NOT NULL DEFAULT '[]',
			jumps       TEXT NOT NULL DEFAULT '[]',
			state       TEXT NOT NULL,
			step        TEXT NOT NULL DEFAULT '',
			touched     INTEGER NOT NULL DEFAULT 0,
			added       INTEGER NOT NULL DEFAULT 0,
			file_id     TEXT NOT NULL DEFAULT '',
			saved       TEXT NOT NULL DEFAULT '{}',
			detail      TEXT NOT NULL DEFAULT '',
			warning     TEXT NOT NULL DEFAULT '',
			attempts    INTEGER NOT NULL DEFAULT 0,
			updated_at  TEXT NOT NULL,
			PRIMARY KEY (rotation_id, id)
		) STRICT`},
}

func init() {
	db.Register(Domain, migrations...)
	db.Register(RotateDomain, rotateMigrations...)
}

// RegisterMigrations adds the keys migrations to r, for tests that open a
// database with their own registry.
func RegisterMigrations(r *db.Registry) {
	r.Register(Domain, migrations...)
	r.Register(RotateDomain, rotateMigrations...)
}
