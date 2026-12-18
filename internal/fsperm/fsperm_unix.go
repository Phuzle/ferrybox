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
// usable by them. It opens dir with O_NOFOLLOW|O_DIRECTORY and works on that
// handle (Fstat, Fchmod), so a symlink is refused rather than followed and
// the folder cannot be swapped between the check and the change. If group or
// others have any access, or (macOS) the folder has an extended ACL, it
// chmods dir to 0700 and strips the ACL, and reports tightened = true. A
// folder owned by another user is refused: they could read or swap what is
// inside.
func PrivateDir(dir string) (tightened bool, err error) {
	f, fi, err := openChecked(dir)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if fi.Mode().Perm()&0o077 != 0 {
		if err := f.Chmod(0o700); err != nil {
			return false, fmt.Errorf("%s: %w", dir, err)
		}
		tightened = true
	}
	has, err := hasACL(f)
	if err != nil {
		return tightened, fmt.Errorf("%s: %w", dir, err)
	}
	if has {
		if err := stripACL(f); err != nil {
			return tightened, fmt.Errorf("%w: %s has an access control list that could not be removed: %v", ErrNotPrivate, dir, err)
		}
		tightened = true
	}
	return tightened, nil
}

// Check is PrivateDir without changing anything, for ferrybox doctor. It
// returns ErrOpen (wrapped) when only the mode or an ACL is wrong, which
// PrivateDir would fix.
func Check(dir string) error {
	f, fi, err := openChecked(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("%w: %s can be used by other users (mode %o)", ErrOpen, dir, perm)
	}
	if has, err := hasACL(f); err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	} else if has {
		return fmt.Errorf("%w: %s has an access control list (ls -le shows it)", ErrOpen, dir)
	}
	return nil
}

// ErrOpen means the folder is the user's but other users have access.
var ErrOpen = errors.New("folder open to other users")

// openChecked opens dir without following a symlink and checks it is a
// folder owned by this user.
func openChecked(dir string) (*os.File, fs.FileInfo, error) {
	fd, err := syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	switch {
	case errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR):
		// Linux says ELOOP for a symlink, macOS ENOTDIR. Lstat only picks
		// the message; O_NOFOLLOW already refused to follow it.
		if fi, lerr := os.Lstat(dir); lerr == nil && fi.Mode()&fs.ModeSymlink != 0 {
			return nil, nil, fmt.Errorf("%w: %s %w; point ferrybox at the real folder instead", ErrNotPrivate, dir, ErrSymlink)
		}
		return nil, nil, fmt.Errorf("%w: %s is not a folder", ErrNotPrivate, dir)
	case err != nil:
		return nil, nil, &fs.PathError{Op: "open", Path: dir, Err: err}
	}
	f := os.NewFile(uintptr(fd), dir)
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if uid, ok := owner(fi); ok && uid != os.Getuid() {
		f.Close()
		return nil, nil, fmt.Errorf("%w: %s belongs to uid %d, not to you (uid %d)", ErrNotPrivate, dir, uid, os.Getuid())
	}
	return f, fi, nil
}

func owner(fi fs.FileInfo) (int, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}
