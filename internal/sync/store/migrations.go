package store

import (
	"database/sql"

	"github.com/Phuzle/ferrybox/internal/db"
)

// Domain is the sync store's migration domain in the metadata database.
const Domain = "sync"

// Never edit a pushed migration: add a new version (see db.Migration).
var migrations = []db.Migration{
	{Version: 1, Name: "create sync tables", SQL: `
		CREATE TABLE sync_tenants (
			name             TEXT NOT NULL PRIMARY KEY,
			created_at       TEXT NOT NULL,
			disabled         INTEGER NOT NULL DEFAULT 0,
			create_jobs      INTEGER NOT NULL DEFAULT 1,
			token_hash       BLOB UNIQUE,
			token_created_at TEXT
		) STRICT;
		CREATE TABLE sync_jobs (
			tenant     TEXT NOT NULL REFERENCES sync_tenants(name) ON DELETE CASCADE,
			name       TEXT NOT NULL,
			created_at TEXT NOT NULL,
			keep_days  INTEGER NOT NULL DEFAULT 30,
			keep_last  INTEGER NOT NULL DEFAULT 7,
			PRIMARY KEY (tenant, name)
		) STRICT;
		CREATE TABLE sync_snapshots (
			tenant       TEXT NOT NULL,
			job          TEXT NOT NULL,
			tag          TEXT NOT NULL,
			tag_fold     TEXT NOT NULL,
			manifest     TEXT NOT NULL,
			committed    TEXT NOT NULL,
			committed_ns INTEGER NOT NULL,
			files        INTEGER NOT NULL,
			bytes        INTEGER NOT NULL,
			blobs        INTEGER NOT NULL,
			receipt      TEXT NOT NULL,
			PRIMARY KEY (tenant, job, tag),
			UNIQUE (tenant, job, tag_fold),
			FOREIGN KEY (tenant, job) REFERENCES sync_jobs(tenant, name) ON DELETE CASCADE
		) STRICT;
		CREATE INDEX sync_snapshots_order ON sync_snapshots(tenant, job, committed_ns DESC, tag DESC);
		CREATE TABLE sync_blobs (
			tenant      TEXT NOT NULL REFERENCES sync_tenants(name) ON DELETE CASCADE,
			digest      TEXT NOT NULL,
			size        INTEGER NOT NULL,
			stored_size INTEGER NOT NULL,
			seen        INTEGER NOT NULL,
			PRIMARY KEY (tenant, digest)
		) STRICT, WITHOUT ROWID;
		CREATE TABLE sync_receipt_keys (
			key        TEXT NOT NULL PRIMARY KEY,
			secret     TEXT NOT NULL UNIQUE,
			status     TEXT NOT NULL CHECK (status IN ('active', 'retired')),
			created_at TEXT NOT NULL
		) STRICT;
		CREATE UNIQUE INDEX sync_receipt_keys_one_active ON sync_receipt_keys(status) WHERE status = 'active'`},
	// A scrub that finds a blob damaged sets bad_at: the blob then counts as
	// not stored (blobs/missing lists it, a commit needs it again) until an
	// upload replaces it.
	{Version: 2, Name: "scrub", SQL: `
		ALTER TABLE sync_blobs ADD COLUMN bad_at INTEGER;
		CREATE TABLE sync_scrubs (
			id          INTEGER PRIMARY KEY,
			started_at  TEXT NOT NULL,
			finished_at TEXT,
			blobs       INTEGER NOT NULL DEFAULT 0,
			bytes       INTEGER NOT NULL DEFAULT 0,
			bad         INTEGER NOT NULL DEFAULT 0,
			error       TEXT
		) STRICT`},
}

func init() { db.Register(Domain, migrations...) }

// RegisterMigrations adds the sync migrations to r, for tests that open a
// database with their own registry.
func RegisterMigrations(r *db.Registry) { r.Register(Domain, migrations...) }

// dbTx is a transaction; a type of its own so helpers can take it.
type dbTx struct{ *sql.Tx }
