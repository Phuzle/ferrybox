package db

// The core domain: the daemon's own tables.
func init() {
	Register(CoreDomain,
		Migration{Version: 1, Name: "create settings", SQL: `
			CREATE TABLE settings (
				key        TEXT NOT NULL PRIMARY KEY,
				value      TEXT NOT NULL,
				updated_at TEXT NOT NULL
			) STRICT`},
	)
}
