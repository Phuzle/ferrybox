package apps

import "github.com/Phuzle/ferrybox/internal/db"

// MigrationDomain is the migration domain of the apps tables. Other parts register
// domains of their own (apps_backup, apps_github, apps_build, dns).
const MigrationDomain = "apps"

// migrations are the apps tables (docs: apps-api section 4), parts 4, 5
// and 8 together. Never edit one that is on main: add a version.
//
// Apps, environments, deployments and domains are AUTOINCREMENT: without it
// SQLite gives a deleted row's id to the next one, and secret ids such as
// app-env:<environment id>:<revision> would then point at what was deleted.
//
// Times are RFC 3339 text in UTC; NULL is "not yet". Secret values are
// never in a table: a secret variable's value is empty (checked), and the
// password in front of a site is only a flag here.
var migrations = []db.Migration{
	{Version: 1, Name: "create apps tables", SQL: `
CREATE TABLE apps_apps (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	name       TEXT NOT NULL UNIQUE,
	title      TEXT NOT NULL,
	source     TEXT NOT NULL,
	build_on   TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
) STRICT;

CREATE TABLE apps_services (
	app_id   INTEGER NOT NULL REFERENCES apps_apps(id) ON DELETE CASCADE,
	name     TEXT NOT NULL,
	kind     TEXT NOT NULL,
	port     INTEGER NOT NULL DEFAULT 0,
	parallel INTEGER NOT NULL DEFAULT 0,
	volumes  TEXT NOT NULL DEFAULT '[]',
	runtime  TEXT NOT NULL DEFAULT '',
	path     TEXT NOT NULL DEFAULT '',
	env      TEXT NOT NULL DEFAULT '[]',
	PRIMARY KEY (app_id, name)
) STRICT;

CREATE TABLE apps_environments (
	id                 INTEGER PRIMARY KEY AUTOINCREMENT,
	app_id             INTEGER NOT NULL REFERENCES apps_apps(id) ON DELETE CASCADE,
	name               TEXT NOT NULL,
	current            INTEGER NOT NULL DEFAULT 0,
	variables_revision INTEGER NOT NULL DEFAULT 0,
	updates            TEXT NOT NULL DEFAULT 'tell',
	rehearsal          TEXT NOT NULL DEFAULT '{}',
	proxy_error        TEXT, -- the last failed load into Caddy; NULL: loaded
	created_at         TEXT NOT NULL,
	UNIQUE (app_id, name)
) STRICT;

-- One host per environment in rounds 2 to 4: a later migration drops the
-- unique index.
CREATE TABLE apps_environment_hosts (
	environment_id INTEGER NOT NULL REFERENCES apps_environments(id) ON DELETE CASCADE,
	host           TEXT NOT NULL,
	position       INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (environment_id, host)
) STRICT;
CREATE UNIQUE INDEX apps_environment_hosts_one ON apps_environment_hosts (environment_id);

-- A version is only ever inserted.
CREATE TABLE apps_versions (
	id                 INTEGER PRIMARY KEY,
	environment_id     INTEGER NOT NULL REFERENCES apps_environments(id) ON DELETE CASCADE,
	number             INTEGER NOT NULL CHECK (number > 0),
	sum                TEXT NOT NULL,
	code_sum           TEXT NOT NULL,
	compose            TEXT NOT NULL,
	changed            TEXT NOT NULL DEFAULT '[]',
	images             TEXT NOT NULL DEFAULT '[]',
	services           TEXT NOT NULL DEFAULT '[]',
	written            TEXT NOT NULL DEFAULT '[]',
	variables_revision INTEGER NOT NULL,
	source             TEXT NOT NULL,
	made_at            TEXT NOT NULL,
	UNIQUE (environment_id, number),
	UNIQUE (environment_id, sum)
) STRICT;
CREATE TRIGGER apps_versions_never_change BEFORE UPDATE ON apps_versions
BEGIN
	SELECT RAISE(ABORT, 'apps: a version is never changed');
END;

CREATE TABLE apps_version_hosts (
	version_id INTEGER NOT NULL REFERENCES apps_versions(id) ON DELETE CASCADE,
	host       TEXT NOT NULL,
	placed_at  TEXT NOT NULL,
	removed_at TEXT,
	PRIMARY KEY (version_id, host)
) STRICT;

CREATE TABLE apps_variables (
	environment_id INTEGER NOT NULL REFERENCES apps_environments(id) ON DELETE CASCADE,
	name           TEXT NOT NULL,
	secret         INTEGER NOT NULL DEFAULT 0,
	value          TEXT NOT NULL DEFAULT '',
	revision       INTEGER NOT NULL,
	changed_at     TEXT NOT NULL,
	PRIMARY KEY (environment_id, name),
	CHECK (secret = 0 OR value = '')
) STRICT;

CREATE TABLE apps_variable_changes (
	environment_id INTEGER NOT NULL REFERENCES apps_environments(id) ON DELETE CASCADE,
	revision       INTEGER NOT NULL,
	name           TEXT NOT NULL,
	change         TEXT NOT NULL,
	secret         INTEGER NOT NULL DEFAULT 0,
	old            TEXT NOT NULL DEFAULT '',
	new            TEXT NOT NULL DEFAULT '',
	made_at        TEXT NOT NULL,
	PRIMARY KEY (environment_id, revision, name),
	CHECK (secret = 0 OR (old = '' AND new = ''))
) STRICT;

CREATE TABLE apps_deployments (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	run            TEXT NOT NULL,
	environment_id INTEGER NOT NULL REFERENCES apps_environments(id) ON DELETE CASCADE,
	host           TEXT NOT NULL,
	from_version   INTEGER NOT NULL DEFAULT 0,
	to_version     INTEGER NOT NULL,
	state          TEXT NOT NULL,
	known          TEXT NOT NULL DEFAULT '',
	why            TEXT NOT NULL DEFAULT '',
	code           TEXT NOT NULL DEFAULT '',
	error          TEXT NOT NULL DEFAULT '',
	started_at     TEXT NOT NULL,
	ended_at       TEXT,
	heard_at       TEXT
) STRICT;
CREATE INDEX apps_deployments_environment ON apps_deployments (environment_id, id);

CREATE TABLE apps_deployment_steps (
	deployment_id INTEGER NOT NULL REFERENCES apps_deployments(id) ON DELETE CASCADE,
	n             INTEGER NOT NULL,
	state         TEXT NOT NULL,
	service       TEXT NOT NULL DEFAULT '',
	started_at    TEXT NOT NULL,
	ended_at      TEXT,
	note          TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (deployment_id, n)
) STRICT;

-- One name leads to one place. password is only whether one is set: the
-- hash is in the secret store (app-auth:<installation>:<id>) and the site
-- file. dns_check is the last DomainCheck (JSON); ok_once says a check was
-- ok once, so the domain is served from then on whatever later checks say.
CREATE TABLE apps_domains (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	environment_id INTEGER NOT NULL REFERENCES apps_environments(id) ON DELETE CASCADE,
	name           TEXT NOT NULL UNIQUE,
	service        TEXT NOT NULL DEFAULT '',
	redirect_to    TEXT NOT NULL DEFAULT '',
	http           INTEGER NOT NULL DEFAULT 0,
	password       INTEGER NOT NULL DEFAULT 0,
	dns_check      TEXT NOT NULL DEFAULT '{"state":"unchecked"}',
	ok_once        INTEGER NOT NULL DEFAULT 0,
	created_at     TEXT NOT NULL,
	CHECK ((service = '') <> (redirect_to = ''))
) STRICT;

CREATE TABLE apps_hosts (
	host          TEXT PRIMARY KEY,
	"on"          INTEGER NOT NULL DEFAULT 0,
	since         TEXT,
	off_at        TEXT,
	platform      TEXT NOT NULL DEFAULT '',
	proxy_version TEXT NOT NULL DEFAULT ''
) STRICT;

-- A cache of what Caddy says.
CREATE TABLE apps_certificates (
	domain      TEXT PRIMARY KEY,
	issuer      TEXT NOT NULL DEFAULT '',
	not_before  TEXT NOT NULL,
	not_after   TEXT NOT NULL,
	renew_error TEXT NOT NULL DEFAULT '',
	checked_at  TEXT NOT NULL
) STRICT;

-- Secret store ids whose rows were removed, written in the same
-- transaction, and removed from here once the secret store has deleted
-- them. A sweep deletes only what is listed here: the secret store is
-- shared by every workspace of a namespace.
CREATE TABLE apps_secrets_gone (
	id TEXT PRIMARY KEY
) STRICT;

-- One row: this installation, written to each host's owner file. Its id
-- is also the installation part of the secret ids.
CREATE TABLE apps_owner (
	id   TEXT PRIMARY KEY,
	name TEXT NOT NULL
) STRICT;
CREATE TRIGGER apps_owner_one BEFORE INSERT ON apps_owner
WHEN (SELECT COUNT(*) FROM apps_owner) > 0
BEGIN
	SELECT RAISE(ABORT, 'apps: there is one owner');
END;
`},
	// T-116 should 17: Stop is in the record until something runs again
	// (Start, or a version that went live, went back or was taken).
	{Version: 2, Name: "environment stopped", SQL: `ALTER TABLE apps_environments ADD COLUMN stopped_at TEXT;`},
}

func init() { db.Register(MigrationDomain, migrations...) }

// Migrations gives the apps migrations, for a test's own db.Registry
// (appstest.Store does that).
func Migrations() []db.Migration { return append([]db.Migration(nil), migrations...) }
