//go:build !unix

// Package fsperm keeps ferrybox's private folders private. Off unix (where
// ferrybox does not run) it only checks that the path is a real folder.
package fsperm

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

var (
	ErrNotPrivate = errors.New("not a private folder")
	ErrOpen       = errors.New("folder open to other users")
	ErrSymlink    = errors.New("is a symlink")
)

func PrivateDir(dir string) (bool, error) { return false, Check(dir) }

func Check(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s %w", ErrNotPrivate, dir, ErrSymlink)
	}
	if !fi.IsDir() {
		return fmt.Errorf("%w: %s is not a real folder", ErrNotPrivate, dir)
	}
	return nil
}
