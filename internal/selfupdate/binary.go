package selfupdate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/setup"
)

// Binary watches the stable path ferrybox runs by (Homebrew's
// <prefix>/opt/ferrybox/bin/ferrybox) for a different file behind it: brew
// upgrade moves the opt link to the new version's Cellar folder, and the
// running daemon keeps the old file open until it restarts.
type Binary struct {
	// Stable is the path the service runs.
	Stable string

	startPath string      // the file the daemon was started from
	start     os.FileInfo // and its identity
}

// NewBinary records the file exe (os.Executable) resolves to now, to watch
// stable for another one.
func NewBinary(exe, stable string) (*Binary, error) {
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(real)
	if err != nil {
		return nil, err
	}
	return &Binary{Stable: stable, startPath: real, start: fi}, nil
}

// Started is the file the daemon runs.
func (b *Binary) Started() string { return b.startPath }

// Changed returns the file Stable resolves to when it is not the one the
// daemon was started from and it is an executable file. A missing or
// half-written path (brew in the middle of an upgrade) is not a change yet.
func (b *Binary) Changed() (string, bool) {
	real, err := filepath.EvalSymlinks(b.Stable)
	if err != nil {
		return "", false
	}
	fi, err := os.Stat(real)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return "", false
	}
	if real == b.startPath && os.SameFile(fi, b.start) {
		return "", false
	}
	return real, true
}

// HomebrewStable returns Homebrew's opt path for a ferrybox Homebrew
// installed: exe is os.Executable. It reports false for any other install.
func HomebrewStable(exe string) (string, bool) {
	return setup.HomebrewOpt(exe, setup.OSPaths)
}

// BrewFor is the brew of the Homebrew prefix that holds stable
// (<prefix>/opt/ferrybox/bin/ferrybox gives <prefix>/bin/brew).
func BrewFor(stable string) string {
	prefix := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(stable))))
	return filepath.Join(prefix, "bin", "brew")
}

// VersionTimeout caps asking a new binary for its version.
const VersionTimeout = 10 * time.Second

// BinaryVersion runs "<path> version --short", which prints the bare
// version: a new binary that cannot answer it is broken (a bad download,
// the wrong architecture), and the daemon does not restart into it.
func BinaryVersion(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, VersionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "version", "--short")
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(errOut.String()); msg != "" {
			return "", fmt.Errorf("%s version: %w: %s", path, err, msg)
		}
		return "", fmt.Errorf("%s version: %w", path, err)
	}
	v := strings.TrimSpace(out.String())
	if _, ok := parseVersion(v); !ok {
		return "", fmt.Errorf("%s version printed %q, not a version", path, v)
	}
	return v, nil
}

// ServiceManaged reports whether this process is ferrybox's own service,
// which its manager starts again after a failing exit (KeepAlive with
// SuccessfulExit false, Restart=on-failure): launchd puts the job's label in
// $XPC_SERVICE_NAME, and systemd runs the unit in a cgroup named after it.
// ferrybox serve in a terminal, or the dev watcher, is neither.
func ServiceManaged(goos string, getenv func(string) string, readFile func(string) ([]byte, error)) bool {
	switch goos {
	case "darwin":
		return getenv("XPC_SERVICE_NAME") == setup.LaunchdLabel
	case "linux":
		data, err := readFile("/proc/self/cgroup")
		if err != nil {
			return false
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			if strings.HasSuffix(strings.TrimSpace(line), "/"+setup.SystemdUnit) {
				return true
			}
		}
	}
	return false
}

// errNoBrew is the upgrade's error when no brew is found.
var errNoBrew = errors.New("brew not found (looked next to ferrybox's Homebrew prefix, on PATH, in /opt/homebrew/bin and /usr/local/bin)")
