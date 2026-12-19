package setup

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Paths is how the path logic here looks at the filesystem; tests fake it.
type Paths struct {
	// Eval resolves every symlink in a path (filepath.EvalSymlinks).
	Eval func(string) (string, error)
	// Exists reports whether a path exists, following symlinks.
	Exists func(string) bool
}

// OSPaths looks at the real filesystem.
var OSPaths = Paths{
	Eval:   filepath.EvalSymlinks,
	Exists: func(p string) bool { _, err := os.Stat(p); return err == nil },
}

// homebrewCellar is the part of a Homebrew keg's path that names ferrybox:
// <prefix>/Cellar/ferrybox/<version>/bin/ferrybox.
const homebrewCellar = "/Cellar/ferrybox/"

// cellarPrefix returns the Homebrew prefix of a path inside ferrybox's
// versioned Cellar folder (/opt/homebrew for
// /opt/homebrew/Cellar/ferrybox/0.1.0/bin/ferrybox).
func cellarPrefix(path string) (string, bool) {
	i := strings.Index(path, homebrewCellar)
	if i <= 0 {
		return "", false
	}
	ver, _, ok := strings.Cut(path[i+len(homebrewCellar):], "/")
	if !ok || ver == "" || ver == "." || ver == ".." {
		return "", false
	}
	return path[:i], true
}

// HomebrewOpt returns <prefix>/opt/ferrybox/bin/ferrybox when path is a
// ferrybox that Homebrew installed: a path in Cellar/ferrybox/<version>, or
// one that resolves there, such as <prefix>/bin/ferrybox, its fbx link or the
// opt path itself. Homebrew moves the opt link to each new version, so that
// path survives brew upgrade and brew cleanup, unlike the versioned Cellar
// path. It reports false when path is not Homebrew's or the opt path does not
// exist.
func HomebrewOpt(path string, p Paths) (string, bool) {
	candidates := []string{path}
	if real, err := p.Eval(path); err == nil && real != path {
		candidates = append(candidates, real)
	}
	for _, c := range candidates {
		if prefix, ok := cellarPrefix(c); ok {
			opt := filepath.Join(prefix, "opt", "ferrybox", "bin", "ferrybox")
			if p.Exists(opt) {
				return opt, true
			}
		}
	}
	return "", false
}

// StableBinary picks the path the service should run. A Homebrew install is
// mapped to the prefix's opt path (HomebrewOpt), which survives upgrades. A
// binary from go run or go test (in the build cache) is refused.
func StableBinary(path string, p Paths) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("setup: binary path %q is not absolute", path)
	}
	if strings.Contains(path, string(filepath.Separator)+"go-build") {
		return "", fmt.Errorf("setup: %s is a temporary go run binary; install ferrybox first (or pass -binary)", path)
	}
	if opt, ok := HomebrewOpt(path, p); ok {
		return opt, nil
	}
	return path, nil
}

// ServiceBinaryProblem says what is wrong with the binary an installed
// service runs, or "" when nothing is: it no longer exists (brew cleanup
// removed an old version), or it is a Homebrew path other than the opt path,
// which the next upgrade or cleanup breaks. want is the path setup would
// write instead, when there is one.
func ServiceBinaryProblem(binary string, p Paths) (problem, want string) {
	if binary == "" {
		return "", ""
	}
	if !p.Exists(binary) {
		return fmt.Sprintf("runs %s, which no longer exists", binary), ""
	}
	if opt, ok := HomebrewOpt(binary, p); ok && opt != binary {
		return fmt.Sprintf("runs %s, not Homebrew's opt path %s, so brew upgrade or brew cleanup can break it", binary, opt), opt
	}
	return "", ""
}
