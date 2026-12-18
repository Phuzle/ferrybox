//go:build unix

// Package fsperm keeps ferrybox's private folders private: the workspace and
// the secrets folder must be real folders (not symlinks) that belong to the
// user running ferrybox, with no access for anyone else.
package fsperm

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// ErrNotPrivate is wrapped by every refusal.
var ErrNotPrivate = errors.New("not a private folder")

// ErrSymlink is also wrapped when the path is a symlink.
var ErrSymlink = errors.New("is a symlink")

// PrivateDir makes sure dir is a real folder owned by this user and only
// usable by them. It looks at dir itself with Lstat, so a symlink is refused
// rather than followed. If group or others have any access, it chmods dir to
// 0700 and reports tightened = true. A folder owned by another user is
// refused: they could read or swap what is inside.
func PrivateDir(dir string) (tightened bool, err error) {
	fi, err := check(dir)
	if err != nil {
		return false, err
	}
	if fi.Mode().Perm()&0o077 == 0 {
		return false, nil
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return false, fmt.Errorf("%s: %w", dir, err)
	}
	return true, nil
}

// Check is PrivateDir without changing anything, for ferrybox doctor. It
// returns ErrOpen (wrapped) when only the mode is wrong, which PrivateDir
// would fix.
func Check(dir string) error {
	fi, err := check(dir)
	if err != nil {
		return err
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("%w: %s can be used by other users (mode %o)", ErrOpen, dir, perm)
	}
	return nil
}

// ErrOpen means the folder is the user's but other users have access.
var ErrOpen = errors.New("folder open to other users")

func check(dir string) (fs.FileInfo, error) {
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return nil, fmt.Errorf("%w: %s %w; point ferrybox at the real folder instead", ErrNotPrivate, dir, ErrSymlink)
	case !fi.IsDir():
		return nil, fmt.Errorf("%w: %s is not a folder", ErrNotPrivate, dir)
	}
	if uid, ok := owner(fi); ok && uid != os.Getuid() {
		return nil, fmt.Errorf("%w: %s belongs to uid %d, not to you (uid %d)", ErrNotPrivate, dir, uid, os.Getuid())
	}
	return fi, nil
}

func owner(fi fs.FileInfo) (int, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}
