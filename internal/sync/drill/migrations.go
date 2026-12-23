package drill

import "github.com/Phuzle/ferrybox/internal/db"

// Domain is this package's migration domain in the metadata database.
const Domain = "sync_drill"

// Never edit a pushed migration: add a new version (see db.Migration).
var migrations = []db.Migration{
	{Version: 1, Name: "create test restores", SQL: `
		CREATE TABLE sync_tests (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			tenant     TEXT NOT NULL REFERENCES sync_tenants(name) ON DELETE CASCADE,
			job        TEXT NOT NULL,
			tag        TEXT NOT NULL,
			manifest   TEXT NOT NULL,
			trigger    TEXT NOT NULL CHECK (trigger IN ('manual', 'schedule')),
			state      TEXT NOT NULL CHECK (state IN ('running', 'done', 'cancelled', 'interrupted', 'error')),
			result     TEXT NOT NULL DEFAULT '' CHECK (result IN ('', 'passed', 'partial', 'odd', 'failed', 'not_tested')),
			started_at TEXT NOT NULL,
			ended_at   TEXT NOT NULL DEFAULT '',
			test       TEXT NOT NULL DEFAULT '' -- the Test as JSON, once ended
		) STRICT;
		CREATE UNIQUE INDEX sync_tests_one_running ON sync_tests(state) WHERE state = 'running';
		CREATE INDEX sync_tests_job ON sync_tests(tenant, job, id DESC);
		CREATE TABLE sync_test_schedules (
			tenant TEXT NOT NULL PRIMARY KEY REFERENCES sync_tenants(name) ON DELETE CASCADE,
			often  TEXT NOT NULL CHECK (often IN ('each', 'week', 'month'))
		) STRICT;
		-- What the last test that counted a table saw, and the last one that
		-- saw rows in it.
		CREATE TABLE sync_test_tables (
			tenant   TEXT NOT NULL REFERENCES sync_tenants(name) ON DELETE CASCADE,
			job      TEXT NOT NULL,
			database TEXT NOT NULL,
			name     TEXT NOT NULL,
			rows     INTEGER NOT NULL,
			at       TEXT NOT NULL,
			had_rows INTEGER NOT NULL DEFAULT 0,
			had_at   TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant, job, database, name)
		) STRICT`},
}

func init() { db.Register(Domain, migrations...) }
