//go:build unix

package setup

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// TempDirs are folders a service binary may not live in: anyone (or a
// cleaner) can replace what is there. Tests override it.
var TempDirs = []string{os.TempDir(), "/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp", "/var/folders", "/private/var/folders", "/dev/shm"}

// CheckBinary makes sure the binary a service will run at every login
// cannot be swapped by another user: the path and the file it resolves to
// must not be in a temp folder, the file must be a regular executable, and
// the file, its folder and (for a symlink such as Homebrew's bin/ link) the
// link's folder must belong to you or root and not be writable by group or
// others.
func CheckBinary(path string) error {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("setup: binary: %w", err)
	}
	for _, p := range []string{path, real} {
		if inTemp(p) {
			return fmt.Errorf("setup: %s is in a temporary folder; install ferrybox first (or pass -binary)", p)
		}
	}
	fi, err := os.Stat(real)
	if err != nil {
		return fmt.Errorf("setup: binary: %w", err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("setup: %s is not an executable file", real)
	}
	checks := []string{real, filepath.Dir(real)}
	if real != path {
		checks = append(checks, filepath.Dir(path))
	}
	for _, p := range checks {
		if err := trusted(p); err != nil {
			return err
		}
	}
	return nil
}

func trusted(p string) error {
	fi, err := os.Stat(p)
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		if uid := int(st.Uid); uid != os.Getuid() && uid != 0 {
			return fmt.Errorf("setup: %s belongs to uid %d, not to you or root; another user could replace the service's binary", p, uid)
		}
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("setup: %s can be written by other users (mode %o); another user could replace the service's binary", p, fi.Mode().Perm()&fs.ModePerm)
	}
	return nil
}

func inTemp(p string) bool {
	for _, d := range TempDirs {
		if d == "" {
			continue
		}
		for _, dd := range []string{d, resolved(d)} {
			dd = strings.TrimSuffix(dd, "/")
			if p == dd || strings.HasPrefix(p, dd+"/") {
				return true
			}
		}
	}
	return false
}

func resolved(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}
