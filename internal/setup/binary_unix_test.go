//go:build unix

package setup

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeTree is a Homebrew-like prefix built in a temp folder, with a check
// whose view of owners and groups the test controls: tests cannot chown, so
// they say which paths belong to another user or to the group admin. Paths
// above the tree look like root's, mode 755 (on Linux the temp folder is
// /tmp, which anyone can write to, and setup refuses that on its own).
type fakeTree struct {
	root   string
	prefix string
	owner  map[string]int    // path → uid; default the current user
	group  map[string]string // path → group name; default "staff"
}

func newFakeTree(t *testing.T) *fakeTree {
	t.Helper()
	old := TempDirs
	TempDirs = nil
	t.Cleanup(func() { TempDirs = old })

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ft := &fakeTree{root: root, prefix: filepath.Join(root, "homebrew"), owner: map[string]int{}, group: map[string]string{}}
	keg := ft.path("Cellar/ferrybox/0.1.0")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"", "bin", "opt", "Cellar", "Cellar/ferrybox", "Cellar/ferrybox/0.1.0", "Cellar/ferrybox/0.1.0/bin"} {
		must(os.MkdirAll(ft.path(d), 0o755))
	}
	must(os.WriteFile(filepath.Join(keg, "bin", "ferrybox"), []byte("#!/bin/sh\n"), 0o555))
	must(os.Symlink("ferrybox", filepath.Join(keg, "bin", "fbx")))
	must(os.Symlink("../Cellar/ferrybox/0.1.0/bin/ferrybox", ft.path("bin/ferrybox")))
	must(os.Symlink("../Cellar/ferrybox/0.1.0", ft.path("opt/ferrybox")))
	// Homebrew's own layout: bin, opt and Cellar are drwxrwxr-x you:admin.
	for _, d := range []string{"bin", "opt", "Cellar"} {
		must(os.Chmod(ft.path(d), 0o775))
		ft.group[ft.path(d)] = "admin"
	}
	t.Cleanup(func() {
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error { os.Chmod(p, 0o755); return nil })
	})
	return ft
}

func (ft *fakeTree) path(rel string) string { return filepath.Join(ft.prefix, rel) }

func (ft *fakeTree) opt() string { return ft.path("opt/ferrybox/bin/ferrybox") }

func (ft *fakeTree) check(goos string, allow bool) *binaryCheck {
	c := newBinaryCheck(allow)
	c.goos = goos
	c.lstat = func(p string) (fileInfo, error) {
		info, err := osLstat(p)
		if err != nil {
			return info, err
		}
		if p != ft.root && !strings.HasPrefix(p, ft.root+"/") {
			return fileInfo{Mode: info.Mode.Type() | 0o755, UID: 0, Group: "wheel"}, nil
		}
		info.UID, info.Group = c.uid, "staff"
		if uid, ok := ft.owner[p]; ok {
			info.UID = uid
		}
		if g, ok := ft.group[p]; ok {
			info.Group = g
		}
		return info, nil
	}
	return c
}

func TestCheckBinaryHomebrewLayout(t *testing.T) {
	ft := newFakeTree(t)

	// macOS: Homebrew's admin-group folders you own are accepted, with one
	// note naming them. Through the opt link, the bin/ link, fbx and the
	// Cellar path itself.
	for in, folders := range map[string][]string{
		ft.opt():                                 {ft.path("opt"), ft.path("Cellar")},
		ft.path("bin/ferrybox"):                  {ft.path("bin"), ft.path("Cellar")},
		ft.path("Cellar/ferrybox/0.1.0/bin/fbx"): {ft.path("Cellar")},
		ft.path("opt/ferrybox/bin/fbx"):          {ft.path("opt"), ft.path("Cellar")},
	} {
		res, err := ft.check("darwin", false).check(in)
		if err != nil {
			t.Errorf("darwin %s: %v", in, err)
			continue
		}
		if len(res.Notes) != 1 || len(res.Warnings) != 0 {
			t.Errorf("darwin %s: notes %q, warnings %q", in, res.Notes, res.Warnings)
			continue
		}
		for _, f := range folders {
			if !strings.Contains(res.Notes[0], f) {
				t.Errorf("darwin %s: note does not name %s: %s", in, f, res.Notes[0])
			}
		}
	}

	// Anywhere else the admin group is just a group: refused, naming the
	// folder and the flag; the flag accepts it with a warning per folder.
	_, err := ft.check("linux", false).check(ft.opt())
	if err == nil || !strings.Contains(err.Error(), ft.path("opt")+" can be written by the group admin (mode 775)") || !strings.Contains(err.Error(), "--allow-group-writable") {
		t.Errorf("linux, no flag: %v", err)
	}
	res, err := ft.check("linux", true).check(ft.opt())
	if err != nil || len(res.Warnings) != 2 || len(res.Notes) != 0 || !strings.Contains(res.Warnings[0], ft.path("opt")) || !strings.Contains(res.Warnings[1], ft.path("Cellar")) {
		t.Errorf("linux, flag: %+v %v", res, err)
	}
}

// The report's bypass: the opt path's own folder is 755, but it leads into
// a group-writable Cellar. The old check looked at the binary's folder only.
func TestCheckBinaryFollowsLinksIntoParents(t *testing.T) {
	ft := newFakeTree(t)
	ft.group[ft.path("Cellar")] = "staff"
	ft.group[ft.path("opt")] = "staff"
	os.Chmod(ft.path("opt"), 0o755)
	_, err := ft.check("darwin", false).check(ft.opt())
	if err == nil || !strings.Contains(err.Error(), ft.path("Cellar")+" can be written by the group staff") || !strings.Contains(err.Error(), "chmod g-w "+ft.path("Cellar")) || !strings.Contains(err.Error(), "--allow-group-writable") {
		t.Errorf("group-writable non-admin Cellar: %v", err)
	}
	res, err := ft.check("darwin", true).check(ft.opt())
	if err != nil || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], ft.path("Cellar")) || !strings.Contains(res.Warnings[0], "--allow-group-writable") {
		t.Errorf("group-writable non-admin Cellar with the flag: %+v %v", res, err)
	}

	// The folder holding a link in the middle of a chain counts too.
	mid := filepath.Join(ft.root, "mid")
	os.Mkdir(mid, 0o755)
	os.Chmod(mid, 0o775) // past the umask
	ft.group[mid] = "staff"
	os.Symlink(ft.path("Cellar/ferrybox/0.1.0/bin/ferrybox"), filepath.Join(mid, "ferrybox"))
	ft.group[ft.path("Cellar")] = "admin"
	front := filepath.Join(ft.root, "front")
	os.Mkdir(front, 0o755)
	os.Symlink("../mid/ferrybox", filepath.Join(front, "ferrybox"))
	if _, err := ft.check("darwin", false).check(filepath.Join(front, "ferrybox")); err == nil || !strings.Contains(err.Error(), mid+" can be written") {
		t.Errorf("group-writable folder of a link in the chain: %v", err)
	}
}

func TestCheckBinaryWorldWritable(t *testing.T) {
	ft := newFakeTree(t)
	os.Chmod(ft.path("Cellar/ferrybox"), 0o777)
	for _, allow := range []bool{false, true} {
		_, err := ft.check("darwin", allow).check(ft.opt())
		if err == nil || !strings.Contains(err.Error(), ft.path("Cellar/ferrybox")+" can be written by any user") || !strings.Contains(err.Error(), "chmod o-w") {
			t.Errorf("world-writable, flag %v: %v", allow, err)
		}
	}
	// Even an admin-group folder you own is refused when anyone can write it.
	os.Chmod(ft.path("Cellar/ferrybox"), 0o755)
	os.Chmod(ft.path("Cellar"), 0o777)
	if _, err := ft.check("darwin", true).check(ft.opt()); err == nil || !strings.Contains(err.Error(), "any user") {
		t.Errorf("world-writable admin folder: %v", err)
	}
}

func TestCheckBinaryOtherOwner(t *testing.T) {
	ft := newFakeTree(t)
	ft.owner[ft.path("Cellar/ferrybox/0.1.0")] = 4242
	for _, allow := range []bool{false, true} {
		_, err := ft.check("darwin", allow).check(ft.opt())
		if err == nil || !strings.Contains(err.Error(), ft.path("Cellar/ferrybox/0.1.0")+" belongs to") || !strings.Contains(err.Error(), "4242") {
			t.Errorf("other owner, flag %v: %v", allow, err)
		}
	}
	// A group-writable admin folder owned by someone else is not Homebrew's
	// layout for you.
	delete(ft.owner, ft.path("Cellar/ferrybox/0.1.0"))
	ft.owner[ft.path("Cellar")] = 4242
	if _, err := ft.check("darwin", true).check(ft.opt()); err == nil || !strings.Contains(err.Error(), "belongs to") {
		t.Errorf("another user's admin folder: %v", err)
	}
	// root's folders are fine.
	ft.owner[ft.path("Cellar")] = 0
	ft.owner[ft.path("Cellar/ferrybox")] = 0
	os.Chmod(ft.path("Cellar"), 0o755)
	if _, err := ft.check("darwin", false).check(ft.opt()); err != nil {
		t.Errorf("root-owned folders: %v", err)
	}
	// The binary itself belonging to someone else is refused too.
	ft.owner[ft.path("Cellar/ferrybox/0.1.0/bin/ferrybox")] = 4242
	if _, err := ft.check("darwin", true).check(ft.opt()); err == nil || !strings.Contains(err.Error(), "bin/ferrybox belongs to") {
		t.Errorf("another user's binary: %v", err)
	}
}

func TestCheckBinaryBasics(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "ferrybox")
	os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)

	// In a temp folder: refused (with the real TempDirs and the real check).
	if _, err := CheckBinary(bin, true); err == nil || !strings.Contains(err.Error(), "temporary folder") {
		t.Fatalf("temp binary: %v", err)
	}

	ft := newFakeTree(t)
	bin = ft.path("Cellar/ferrybox/0.1.0/bin/ferrybox")
	os.Chmod(bin, 0o775)
	if _, err := ft.check("darwin", false).check(bin); err == nil || !strings.Contains(err.Error(), bin+" can be written by the group") {
		t.Errorf("group-writable binary: %v", err)
	}
	if res, err := ft.check("darwin", true).check(bin); err != nil || len(res.Warnings) != 1 {
		t.Errorf("group-writable binary with the flag: %+v %v", res, err)
	}
	os.Chmod(bin, 0o644)
	if _, err := ft.check("darwin", true).check(bin); err == nil || !strings.Contains(err.Error(), "not an executable") {
		t.Errorf("non-executable: %v", err)
	}
	if _, err := ft.check("darwin", true).check(ft.path("bin/missing")); err == nil {
		t.Error("missing binary accepted")
	}
	if _, err := ft.check("darwin", true).check("homebrew/bin/ferrybox"); err == nil || !strings.Contains(err.Error(), "not absolute") {
		t.Errorf("relative path: %v", err)
	}
	// A loop of links is refused, not followed forever.
	os.Symlink("b", filepath.Join(ft.root, "a"))
	os.Symlink("a", filepath.Join(ft.root, "b"))
	if _, err := ft.check("darwin", true).check(filepath.Join(ft.root, "a")); err == nil {
		t.Error("symlink loop accepted")
	}
}

// The walk finds the same file the OS does, through relative links, ".."
// and links to folders.
func TestWalkMatchesEvalSymlinks(t *testing.T) {
	ft := newFakeTree(t)
	os.Symlink("homebrew/opt", filepath.Join(ft.root, "optlink"))
	for _, in := range []string{
		ft.opt(),
		ft.prefix + "/bin/../opt/ferrybox/bin/../bin/./fbx", // not ft.path: Join would clean the ".."
		filepath.Join(ft.root, "optlink", "ferrybox", "bin", "ferrybox"),
		ft.prefix + "/opt/ferrybox/../0.1.0/bin/fbx", // ".." after the link, as the kernel does it
	} {
		want, err := filepath.EvalSymlinks(in)
		if err != nil {
			t.Fatal(err)
		}
		w := walk{c: ft.check("darwin", false), seen: map[string]bool{}}
		got, err := w.resolve("/", in)
		if err != nil || got != want {
			t.Errorf("resolve(%s) = %q %v, want %q", in, got, err, want)
		}
		if w.order[0] != "/" || w.order[len(w.order)-1] != want {
			t.Errorf("resolve(%s) visited %q", in, w.order)
		}
		if _, err := ft.check("darwin", false).check(in); err != nil {
			t.Errorf("check(%s): %v", in, err)
		}
	}
}
