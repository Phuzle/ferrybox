//go:build unix

package store

import (
	"fmt"
	"path/filepath"
	"syscall"

	"github.com/Phuzle/ferrybox/internal/fsperm"
)

// checkOwner makes sure dir and its parent (the workspace) are real folders
// that belong to this user, tightening them to 0700 if others have access,
// and refuses them otherwise: another user who owns either could read or
// swap the secrets.
func checkOwner(dir string) error {
	for _, d := range []string{filepath.Dir(dir), dir} {
		if _, err := fsperm.PrivateDir(d); err != nil {
			return fmt.Errorf("file store: %w", err)
		}
	}
	return nil
}

// oNoFollow makes OpenFile fail on a symlink instead of following it.
const oNoFollow = syscall.O_NOFOLLOW
