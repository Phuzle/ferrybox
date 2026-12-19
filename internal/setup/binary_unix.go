//go:build unix

package setup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// TempDirs are folders a service binary may not live in: anyone (or a
// cleaner) can replace what is there. Tests override it.
var TempDirs = []string{os.TempDir(), "/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp", "/var/folders", "/private/var/folders", "/dev/shm"}

// CheckBinary makes sure the binary a service runs at every login cannot be
// swapped by another user. It follows every symlink on the way to the file
// (Homebrew's bin/ and opt/ links) and checks the file and every folder that
// decides what the path opens, up to /:
//
//   - nothing may be in a temp folder, and the file must be a regular
//     executable;
//   - everything must belong to you or root;
//   - nothing may be writable by everyone;
//   - nothing may be writable by its group, except, on macOS, a folder you
//     own whose group is admin: Homebrew makes /opt/homebrew/bin, Cellar and
//     opt that way, and an admin can use sudo anyway. Those are accepted and
//     named in a note. allowGroupWritable (setup --allow-group-writable)
//     accepts any other group-writable folder or file, with a warning.
func CheckBinary(path string, allowGroupWritable bool) (CheckResult, error) {
	return newBinaryCheck(allowGroupWritable).check(path)
}

// fileInfo is what the check needs to know about one path, without
// following a symlink at its end.
type fileInfo struct {
	Mode  fs.FileMode
	UID   int
	Group string // the group's name, or its id when it has none
}

// binaryCheck holds the check's view of the system; tests replace its
// fields to fake owners and groups they cannot chown to.
type binaryCheck struct {
	allowGroupWritable bool
	goos               string
	uid                int
	lstat              func(string) (fileInfo, error)
	readlink           func(string) (string, error)
}

func newBinaryCheck(allowGroupWritable bool) *binaryCheck {
	return &binaryCheck{
		allowGroupWritable: allowGroupWritable,
		goos:               runtime.GOOS,
		uid:                os.Getuid(),
		lstat:              osLstat,
		readlink:           os.Readlink,
	}
}

func osLstat(p string) (fileInfo, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return fileInfo{}, err
	}
	info := fileInfo{Mode: fi.Mode(), UID: -1}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		info.UID = int(st.Uid)
		info.Group = groupName(int(st.Gid))
	}
	return info, nil
}

func groupName(gid int) string {
	id := strconv.Itoa(gid)
	if g, err := user.LookupGroupId(id); err == nil {
		return g.Name
	}
	return id
}

func userName(uid int) string {
	if u, err := user.LookupId(strconv.Itoa(uid)); err == nil {
		return u.Username + " (uid " + strconv.Itoa(uid) + ")"
	}
	return "uid " + strconv.Itoa(uid)
}

func (c *binaryCheck) check(path string) (CheckResult, error) {
	var res CheckResult
	if !filepath.IsAbs(path) {
		return res, fmt.Errorf("setup: binary path %q is not absolute", path)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return res, fmt.Errorf("setup: binary: %w", err)
	}
	for _, p := range []string{path, real} {
		if inTemp(p) {
			return res, fmt.Errorf("setup: %s is in a temporary folder; install ferrybox first (or pass -binary)", p)
		}
	}
	fi, err := os.Stat(real)
	if err != nil {
		return res, fmt.Errorf("setup: binary: %w", err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return res, fmt.Errorf("setup: %s is not an executable file", real)
	}

	w := walk{c: c, seen: map[string]bool{}}
	end, err := w.resolve("/", path)
	if err != nil {
		return res, fmt.Errorf("setup: binary: %w", err)
	}
	if end != real {
		// The walk and the OS disagree on where the links lead: refuse
		// rather than vouch for paths that were not checked.
		return res, fmt.Errorf("setup: binary: %s resolves to %s, but following its links one by one gave %s", path, real, end)
	}
	var homebrew []string
	for _, p := range w.order {
		info, err := c.lstat(p)
		if err != nil {
			return res, fmt.Errorf("setup: %w", err)
		}
		perm := info.Mode.Perm()
		switch {
		case info.UID != c.uid && info.UID != 0:
			return res, fmt.Errorf("setup: %s belongs to %s, not to you or root; another user could replace the service's binary. Install ferrybox in a folder only you or root can change, and pass -binary", p, userName(info.UID))
		case perm&0o002 != 0:
			return res, fmt.Errorf("setup: %s can be written by any user (mode %o); another user could replace the service's binary. Fix it with: chmod o-w %s", p, perm, p)
		case perm&0o020 == 0:
		case info.Mode.IsDir() && c.goos == "darwin" && info.UID == c.uid && info.Group == "admin":
			homebrew = append(homebrew, p)
		case c.allowGroupWritable:
			res.Warnings = append(res.Warnings, fmt.Sprintf("Warning: %s can be written by the group %s (mode %o); accepted because of %s.", p, info.Group, perm, AllowGroupWritableFlag))
		default:
			return res, fmt.Errorf("setup: %s can be written by the group %s (mode %o); a member of it could replace the service's binary. Fix it with chmod g-w %s, or pass %s to accept it", p, info.Group, perm, p, AllowGroupWritableFlag)
		}
	}
	switch n := len(homebrew); {
	case n == 1:
		res.Notes = append(res.Notes, fmt.Sprintf("Note: %s can be written by the admin group (Homebrew's layout); accepted because you own it and admins can use sudo anyway.", homebrew[0]))
	case n > 1:
		res.Notes = append(res.Notes, fmt.Sprintf("Note: %s and %s can be written by the admin group (Homebrew's layout); accepted because you own them and admins can use sudo anyway.", strings.Join(homebrew[:n-1], ", "), homebrew[n-1]))
	}
	return res, nil
}

// walk follows a path one component at a time, like the kernel does, and
// records every real folder it passes through and the file it ends on: the
// folders holding each symlink as well as the links' targets. Whoever can
// write to any of them decides what the path opens.
type walk struct {
	c     *binaryCheck
	seen  map[string]bool
	order []string
	links int
}

func (w *walk) add(p string) {
	if !w.seen[p] {
		w.seen[p] = true
		w.order = append(w.order, p)
	}
}

// resolve follows p from the real folder base (for a relative p) and
// returns the real path it leads to.
func (w *walk) resolve(base, p string) (string, error) {
	cur := base
	if filepath.IsAbs(p) {
		cur = "/"
	}
	w.add(cur)
	for _, name := range strings.Split(p, "/") {
		switch name {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, name)
		info, err := w.c.lstat(next)
		if err != nil {
			return "", err
		}
		if info.Mode&fs.ModeSymlink != 0 {
			if w.links++; w.links > 40 {
				return "", errors.New("too many levels of symbolic links in " + p)
			}
			target, err := w.c.readlink(next)
			if err != nil {
				return "", err
			}
			if next, err = w.resolve(cur, target); err != nil {
				return "", err
			}
		}
		w.add(next)
		cur = next
	}
	return cur, nil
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
