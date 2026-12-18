//go:build !unix

package store

import (
	"fmt"
	"os"
)

// checkOwner only checks that dir is a folder: ferrybox does not run on
// Windows (plan, section 12), this keeps the package building there.
func checkOwner(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("file store: %w", err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("file store: %s is not a folder", dir)
	}
	return nil
}

// oNoFollow makes OpenFile fail on a symlink instead of following it.
const oNoFollow = 0
