package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// ShortName is the short name ferrybox can also be run by: a symlink next to
// the binary. Release packages ship it (see docs/release.md); until then
// `ferrybox setup -link-fbx` makes it.
const ShortName = "fbx"

// ShortLink is the plan for the fbx symlink next to a ferrybox binary.
type ShortLink struct {
	// Path is where the link goes: the binary's folder, then fbx.
	Path string
	// Target is what it points to: the binary's file name, relative, so the
	// link keeps working if the folder moves (and through Homebrew's bin/
	// link to the current Cellar version).
	Target string
	// Done: an fbx that runs this ferrybox is already on PATH or at Path.
	Done bool
	// Taken says why no link is made: Path is something else, or another
	// fbx comes first on PATH. The link is never overwritten.
	Taken string
	// OnPath: Path's folder is on PATH, so typing fbx finds it.
	OnPath bool
}

// PlanShortLink plans the fbx link for binary (an absolute path, as from
// Self). lookPath is exec.LookPath; tests replace it.
func PlanShortLink(binary string, lookPath func(string) (string, error)) (ShortLink, error) {
	if runtime.GOOS == "windows" {
		return ShortLink{}, errors.New("the fbx link is for macOS and Linux; on Windows, copy ferrybox.exe to fbx.exe")
	}
	if !filepath.IsAbs(binary) {
		return ShortLink{}, fmt.Errorf("setup: binary path %q is not absolute", binary)
	}
	dir := filepath.Dir(binary)
	l := ShortLink{Path: filepath.Join(dir, ShortName), Target: filepath.Base(binary), OnPath: onPath(dir)}

	if p, err := lookPath(ShortName); err == nil {
		if sameFile(p, binary) {
			l.Done = true
			return l, nil
		}
		l.Taken = fmt.Sprintf("%s on your PATH is %s, which is not this ferrybox", ShortName, p)
		return l, nil
	}
	if _, err := os.Lstat(l.Path); err == nil {
		if sameFile(l.Path, binary) {
			l.Done = true
		} else {
			l.Taken = l.Path + " already exists and is not a link to this ferrybox"
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return l, err
	}
	return l, nil
}

// Create makes the link. It never replaces anything at Path.
func (l ShortLink) Create() error {
	if l.Done || l.Taken != "" {
		return nil
	}
	if err := os.Symlink(l.Target, l.Path); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("cannot write to %s; to make the link yourself: ln -s %s %s", filepath.Dir(l.Path), l.Target, l.Path)
		}
		return err
	}
	return nil
}

// sameFile reports whether a and b, symlinks followed, are the same file.
func sameFile(a, b string) bool {
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(fa, fb)
}

func onPath(dir string) bool {
	for _, p := range filepath.SplitList(os.Getenv("PATH")) {
		if p != "" && filepath.Clean(p) == filepath.Clean(dir) {
			return true
		}
	}
	return false
}
