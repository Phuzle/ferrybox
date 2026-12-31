package code

import "github.com/Phuzle/ferrybox/internal/db"

// MigrationDomain is part 12's own migration domain (apps-api section 4).
const MigrationDomain = "apps_code"

// Migrations are the domain's migrations, for a test registry.
func Migrations() []db.Migration {
	return []db.Migration{{
		Version: 1,
		Name:    "image logins",
		SQL: `
-- The logins of image registries. The tokens are in the secret store
-- (LoginSecretID). An id is never used again: its token's id is not either.
CREATE TABLE apps_registry_logins (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  registry TEXT NOT NULL UNIQUE,
  username TEXT NOT NULL,
  expires TEXT NOT NULL DEFAULT '',  -- the token's last day, 2027-03-01, or ''
  told TEXT NOT NULL DEFAULT '',     -- '', soon or ended: which alert was sent
  added_at TEXT NOT NULL
) STRICT;
`,
	}}
}

func init() { db.Register(MigrationDomain, Migrations()...) }
