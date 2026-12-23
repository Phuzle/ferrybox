package pull

import "github.com/Phuzle/ferrybox/internal/db"

// Domain is this package's migration domain in the metadata database.
const Domain = "sync_pull"

// Never edit a pushed migration: add a new version (see db.Migration).
var migrations = []db.Migration{
	{Version: 1, Name: "create pull tables", SQL: `
		CREATE TABLE sync_connections (
			name       TEXT NOT NULL PRIMARY KEY,
			host       TEXT NOT NULL, -- an ssh Host alias; '' is this machine
			created_at TEXT NOT NULL
		) STRICT;
		CREATE TABLE sync_pull_apps (
			tenant     TEXT NOT NULL PRIMARY KEY REFERENCES sync_tenants(name) ON DELETE CASCADE,
			connection TEXT NOT NULL REFERENCES sync_connections(name),
			runtime    TEXT NOT NULL CHECK (runtime IN ('docker', 'pm2', 'systemd', 'host')),
			target     TEXT NOT NULL,
			node       TEXT NOT NULL,
			created_at TEXT NOT NULL
		) STRICT;
		CREATE TABLE sync_pull_jobs (
			tenant     TEXT NOT NULL REFERENCES sync_pull_apps(tenant) ON DELETE CASCADE,
			job        TEXT NOT NULL,
			sources    TEXT NOT NULL, -- JSON: [{"kind", "name", "path"}]
			max_bytes  INTEGER NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (tenant, job)
		) STRICT;
		CREATE TABLE sync_runs (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			tenant     TEXT NOT NULL REFERENCES sync_tenants(name) ON DELETE CASCADE,
			job        TEXT NOT NULL,
			trigger    TEXT NOT NULL,
			attempt    INTEGER NOT NULL,
			state      TEXT NOT NULL CHECK (state IN ('running', 'done', 'failed', 'cancelled', 'interrupted')),
			mode       TEXT NOT NULL,
			started_at TEXT NOT NULL,
			ended_at   TEXT NOT NULL DEFAULT '',
			tag        TEXT NOT NULL DEFAULT '',
			files      INTEGER NOT NULL DEFAULT 0,
			bytes      INTEGER NOT NULL DEFAULT 0,
			stored     INTEGER NOT NULL DEFAULT 0,
			drained    INTEGER NOT NULL DEFAULT 0,
			warnings   INTEGER NOT NULL DEFAULT 0,
			code       TEXT NOT NULL DEFAULT '',
			error      TEXT NOT NULL DEFAULT ''
		) STRICT;
		CREATE UNIQUE INDEX sync_runs_one_running ON sync_runs(tenant, job) WHERE state = 'running';
		CREATE INDEX sync_runs_job ON sync_runs(tenant, job, id DESC);
		CREATE TABLE sync_run_logs (
			id   INTEGER PRIMARY KEY AUTOINCREMENT,
			run  INTEGER NOT NULL REFERENCES sync_runs(id) ON DELETE CASCADE,
			at   TEXT NOT NULL,
			text TEXT NOT NULL
		) STRICT;
		CREATE INDEX sync_run_logs_run ON sync_run_logs(run, id)`},
	// Times are UTC, or '' for none. A job may be one the app pushes, which
	// has no row in sync_pull_jobs.
	{Version: 2, Name: "create schedules", SQL: `
		CREATE TABLE sync_schedules (
			tenant      TEXT NOT NULL REFERENCES sync_tenants(name) ON DELETE CASCADE,
			job         TEXT NOT NULL,
			kind        TEXT NOT NULL CHECK (kind IN ('hours', 'daily', 'weekly', 'none')),
			hours       INTEGER NOT NULL DEFAULT 0,
			at          TEXT NOT NULL DEFAULT '', -- HH:MM, local time
			weekday     TEXT NOT NULL DEFAULT '',
			alert_after INTEGER NOT NULL,         -- seconds; 0 is the default, -1 never
			paused      INTEGER NOT NULL DEFAULT 0,
			since       TEXT NOT NULL DEFAULT '', -- made or resumed: lateness counts from here
			next_at     TEXT NOT NULL DEFAULT '',
			retry_at    TEXT NOT NULL DEFAULT '',
			attempt     INTEGER NOT NULL DEFAULT 0, -- which try the one at retry_at is
			late_at     TEXT NOT NULL DEFAULT '', -- the user was told
			failing_at  TEXT NOT NULL DEFAULT '', -- the user was told
			created_at  TEXT NOT NULL,
			PRIMARY KEY (tenant, job)
		) STRICT`},
}

func init() { db.Register(Domain, migrations...) }
