package keys

import (
	"database/sql"
	"os"
	"path/filepath"

	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// SecretStoreEnv overrides the secret store backend ("keychain" or "file")
// until config.json has a setting.
const SecretStoreEnv = "FERRYBOX_SECRET_STORE"

// OpenStore opens the secret store for the workspace in dir: the Keychain on
// macOS, else 0600 files in <dir>/secrets, unless $FERRYBOX_SECRET_STORE
// names a backend.
func OpenStore(dir string) (store.Store, error) {
	return store.Open(store.Options{Backend: os.Getenv(SecretStoreEnv), Dir: filepath.Join(dir, "secrets")})
}

// OpenManager returns a Manager on st and the metadata database db (with the
// keys migrations applied), for the current user's home folder.
func OpenManager(st store.Store, db *sql.DB) (*Manager, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return NewManager(st, NewSQLRepo(db), home), nil
}
