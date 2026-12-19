// Package daemon runs ferrybox serve: it owns the workspace, holds the
// single-instance lock, opens the metadata database, and serves the API on a
// unix socket and on a loopback HTTP address.
package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Phuzle/ferrybox/internal/fsperm"
	"github.com/Phuzle/ferrybox/internal/ns"
)

// WorkspaceEnv names the environment variable that sets the workspace when
// no -workspace flag is given.
const WorkspaceEnv = "FERRYBOX_WORKSPACE"

// DefaultWorkspace is used when neither the flag nor the environment sets
// one: ~/<namespace>, so ~/ferrybox, or ~/ferrybox-dev for a development build.
var DefaultWorkspace = "~/" + ns.Name()

// Workspace is the folder ferrybox keeps everything in.
//
//	config.json      settings (0600)
//	ferrybox.db      metadata (internal/db)
//	ferrybox.sock    API socket for the CLI and menu bar app (0600)
//	agent.sock       the ferrybox ssh-agent
//	ferrybox.lock    held by the running daemon; holds its pid
//	logs/ferrybox.log
type Workspace struct {
	Dir string
}

func (w Workspace) ConfigPath() string { return filepath.Join(w.Dir, "config.json") }
func (w Workspace) SocketPath() string { return filepath.Join(w.Dir, "ferrybox.sock") }

// AgentSocketPath is the ferrybox ssh-agent's socket (SSH_AUTH_SOCK).
func (w Workspace) AgentSocketPath() string { return filepath.Join(w.Dir, "agent.sock") }
func (w Workspace) LockPath() string        { return filepath.Join(w.Dir, "ferrybox.lock") }
func (w Workspace) LogDir() string          { return filepath.Join(w.Dir, "logs") }
func (w Workspace) LogPath() string         { return filepath.Join(w.LogDir(), "ferrybox.log") }

// ResolveWorkspace picks the workspace: flagValue if set, else $FERRYBOX_WORKSPACE,
// else DefaultWorkspace. A leading ~ is expanded and the result is made absolute.
// It does not create anything.
func ResolveWorkspace(flagValue string) (Workspace, error) {
	dir := flagValue
	if dir == "" {
		dir = os.Getenv(WorkspaceEnv)
	}
	if dir == "" {
		dir = DefaultWorkspace
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return Workspace{}, fmt.Errorf("workspace: %w", err)
		}
		dir = filepath.Join(home, dir[1:])
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Workspace{}, fmt.Errorf("workspace: %w", err)
	}
	return Workspace{Dir: abs}, nil
}

// maxSocketPath is the longest unix socket path macOS accepts (sun_path is
// 104 bytes with the trailing NUL); Linux allows 107.
const maxSocketPath = 103

// ensure creates the workspace and its logs folder (0700). An existing
// workspace must be a real folder (not a symlink) owned by this user; if
// others have access it is tightened to 0700 and tightened is true.
func (w Workspace) ensure() (tightened bool, err error) {
	if n := len(w.SocketPath()); n > maxSocketPath {
		return false, fmt.Errorf("workspace path is too long for a unix socket (%d bytes, at most %d): %s", n, maxSocketPath, w.SocketPath())
	}
	if err := os.MkdirAll(w.Dir, 0o700); err != nil {
		return false, fmt.Errorf("workspace: %w", err)
	}
	if tightened, err = fsperm.PrivateDir(w.Dir); errors.Is(err, fsperm.ErrSymlink) {
		target, _ := filepath.EvalSymlinks(w.Dir)
		return false, fmt.Errorf("workspace %s is a symlink to %s; ferrybox needs the real folder, so point -workspace or %s at %s", w.Dir, target, WorkspaceEnv, target)
	} else if err != nil {
		return false, fmt.Errorf("workspace: %w", err)
	}
	if err := os.MkdirAll(w.LogDir(), 0o700); err != nil {
		return false, fmt.Errorf("workspace: %w", err)
	}
	if _, err := fsperm.PrivateDir(w.LogDir()); err != nil {
		return false, fmt.Errorf("workspace: %w", err)
	}
	return tightened, nil
}
