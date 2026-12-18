//go:build unix

package store

import (
	"fmt"
	"os"
	"syscall"
)

// checkOwner refuses a folder that belongs to another user: they could read
// or swap the secrets in it.
func checkOwner(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("file store: %w", err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("file store: %s is not a folder", dir)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("file store: %s belongs to uid %d, not to this user (%d)", dir, st.Uid, os.Getuid())
	}
	return nil
}

// oNoFollow makes OpenFile fail on a symlink instead of following it.
const oNoFollow = syscall.O_NOFOLLOW
