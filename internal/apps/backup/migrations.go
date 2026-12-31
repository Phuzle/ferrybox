package backup

import "github.com/Phuzle/ferrybox/internal/db"

// MigrationDomain is part 9's own migration domain (apps-api section 4).
const MigrationDomain = "apps_backup"

// Migrations are the domain's migrations, for a test registry.
func Migrations() []db.Migration {
	return []db.Migration{{
		Version: 1,
		Name:    "restores and links",
		SQL: `
CREATE TABLE apps_backup_restores (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  scope TEXT NOT NULL,          -- whose: app:<environment id>, sync:<tenant>/<job>
  service TEXT NOT NULL DEFAULT '',
  snapshot TEXT NOT NULL,
  target TEXT NOT NULL,         -- JSON Target
  key TEXT NOT NULL,
  aside TEXT NOT NULL,
  before TEXT NOT NULL,
  dump_sum TEXT NOT NULL,
  dump_size INTEGER NOT NULL,
  state TEXT NOT NULL,
  progress TEXT NOT NULL DEFAULT '',
  tables TEXT NOT NULL DEFAULT '[]', -- JSON []Compare
  size INTEGER NOT NULL DEFAULT 0,
  error TEXT NOT NULL DEFAULT '',
  old_removed INTEGER NOT NULL DEFAULT 0,
  swapped_at TEXT NOT NULL DEFAULT '',   -- when it was last put in use
  back_at TEXT NOT NULL DEFAULT '',      -- when it last stopped being in use
  superseded_by INTEGER NOT NULL DEFAULT 0, -- a newer restore swapped in over it
  warning TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  changed_at TEXT NOT NULL
) STRICT;
CREATE INDEX apps_backup_restores_scope ON apps_backup_restores (scope, id);

-- An app's data service and the Sync job that backs it up (links both ways).
CREATE TABLE apps_backup_links (
  environment_id INTEGER NOT NULL,
  service TEXT NOT NULL,
  tenant TEXT NOT NULL,
  job TEXT NOT NULL,
  database TEXT NOT NULL DEFAULT '', -- the one it backs up, as asked or picked
  created_at TEXT NOT NULL,
  PRIMARY KEY (environment_id, service),
  UNIQUE (tenant, job)
) STRICT;
`,
	}, {
		Version: 2,
		Name:    "what a restore does not copy",
		SQL:     `ALTER TABLE apps_backup_restores ADD COLUMN not_copied TEXT NOT NULL DEFAULT '';`,
	}}
}

func init() { db.Register(MigrationDomain, Migrations()...) }
