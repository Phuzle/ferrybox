package docker

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Phuzle/ferrybox/internal/ns"
)

// keptPlace is a place of this computer that no container gets: not itself, not
// what is in it, and not a folder that has it in it.
type keptPlace struct {
	path string
	what string // "it is …", "it is inside …", "it contains …"
}

// keptPlaces are the places that a container could take this computer over
// from, or read keys in.
func (c *Control) keptPlaces(cl *Client) []keptPlace {
	in := func(name string) string { return filepath.Join(c.Home, filepath.FromSlash(name)) }
	out := []keptPlace{
		{c.ws.Dir, "ferrybox's own folder"},
		{in(ns.Release), "ferrybox's own folder"},
		{in(ns.Dev), "ferrybox's own folder"},
		{in("Library"), "~/Library, where apps keep their data"},
		// Whoever has the socket can do anything as root.
		{cl.Socket(), "Docker's socket"},
		{"/var/run/docker.sock", "Docker's socket"},
		{"/run/docker.sock", "Docker's socket"},
	}
	for _, d := range []string{".ssh", ".aws", ".gnupg", ".docker", ".colima", ".lima", ".orbstack", ".kube", ".azure",
		".config/gcloud", ".config/gh", ".password-store", ".local/share/keyrings"} {
		out = append(out, keptPlace{in(d), "~/" + d + ", which has keys or controls Docker"})
	}
	for _, d := range []string{"/bin", "/boot", "/dev", "/etc", "/lib", "/lib64", "/proc", "/run/containerd", "/run/docker", "/sbin", "/sys",
		"/usr/bin", "/usr/lib", "/usr/sbin", "/var/lib/containerd", "/var/lib/docker",
		// macOS: other ways to every file are in /System/Volumes and /.vol.
		"/System", "/Library", "/.vol"} {
		out = append(out, keptPlace{d, "the system folder " + d})
	}
	return out
}

// folder checks a folder of this computer that a container shall see, and
// gives back its real path: that one is what Docker gets, so that what was
// checked is what is used.
func (c *Control) folder(cl *Client, dir string) (string, error) {
	if !filepath.IsAbs(dir) || strings.ContainsRune(dir, 0) {
		return "", ctlBad("A folder needs its whole path, such as %s.", filepath.Join(c.Home, "project"))
	}
	// Not cleaned first: "link/.." is where the link leads, and up.
	real, err := filepath.EvalSymlinks(dir)
	var info fs.FileInfo
	if err == nil {
		info, err = os.Stat(real)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", ctlRefuse(http.StatusBadRequest, "no_folder", "There is no folder %s.", dir)
	case err != nil:
		return "", ctlRefuse(http.StatusBadRequest, "no_folder", "ferrybox cannot read the folder %s.", dir)
	}
	no := func(how string) error {
		return ctlRefuse(http.StatusForbidden, "refused", "ferrybox does not give %s to a container: it %s.", dir, how)
	}
	if isSame(real, string(filepath.Separator)) {
		return "", no("is the whole disk")
	}
	if isSame(real, c.Home) || isSame(real, realPath(c.Home)) {
		return "", no("is your home folder. Choose a folder in it")
	}
	places := c.keptPlaces(cl)
	for _, how := range []struct {
		word string
		is   func(place string) bool
	}{
		{"is", func(p string) bool { return isSame(real, p) }},
		{"is inside", func(p string) bool { return isWithin(real, p) }},
		{"contains", func(p string) bool { return isWithin(p, real) }},
	} {
		for _, k := range places {
			if k.path != "" && (how.is(k.path) || how.is(realPath(k.path))) {
				return "", no(how.word + " " + k.what)
			}
		}
	}
	// After those: a socket is not a folder either, and that is not why.
	if !info.IsDir() {
		return "", ctlRefuse(http.StatusBadRequest, "no_folder", "%s is not a folder. A single file cannot be used: give its folder.", dir)
	}
	return real, nil
}

// realPath is path without symlinks, as far as it exists.
func realPath(path string) string {
	rest := ""
	for p := filepath.Clean(path); ; {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(real, rest)
		}
		up := filepath.Dir(p)
		if up == p {
			return path
		}
		p, rest = up, filepath.Join(filepath.Base(p), rest)
	}
}

// foldCase: disks of macOS and Windows take Documents and documents for the
// same.
var foldCase = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	return a == b || foldCase && strings.EqualFold(a, b)
}

// isSame compares names, and also what is on the disk: that sees through
// other spellings and second ways to the same folder.
func isSame(a, b string) bool {
	if samePath(a, b) {
		return true
	}
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}

// isWithin says whether path is somewhere below dir.
func isWithin(path, dir string) bool {
	for p := filepath.Clean(path); ; {
		up := filepath.Dir(p)
		if up == p {
			return false
		}
		if p = up; isSame(p, dir) {
			return true
		}
	}
}
