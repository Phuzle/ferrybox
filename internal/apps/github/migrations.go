package github

import "github.com/Phuzle/ferrybox/internal/db"

// MigrationDomain is the App's own migration domain (apps-api section 4).
const MigrationDomain = "apps_github"

// Migrations are the domain's migrations, for a test registry.
func Migrations() []db.Migration {
	return []db.Migration{{
		Version: 1,
		Name:    "GitHub App",
		SQL: `
-- ferrybox's own GitHub App: one row, or none. Its key is in the secret
-- store (KeySecretID).
CREATE TABLE apps_github (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  app_id INTEGER NOT NULL,
  slug TEXT NOT NULL,
  name TEXT NOT NULL,
  owner TEXT NOT NULL,
  org INTEGER NOT NULL DEFAULT 0,  -- 1: owner is an organization
  made_at TEXT NOT NULL
) STRICT;
`,
	}}
}

func init() { db.Register(MigrationDomain, Migrations()...) }
