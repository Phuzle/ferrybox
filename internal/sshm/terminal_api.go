package sshm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/ns"
)

// TerminalOpener is the daemon service behind the dashboard's "Open in
// terminal": it opens a window of the terminal app in config.json that runs
// `ferrybox ssh -- <host>`, on the computer ferrybox runs on.
//
// Route: POST /v1/hosts/{name}/open, without a body. A request can only name
// a host of the ssh config: not a command, an option or an app.
type TerminalOpener struct {
	// Paths default to the current user's home folder.
	Paths Paths
	// Executable is the ferrybox that the window runs.
	Executable func() (string, error)
	// Run starts the app (tests replace it; default: exec, 15 s at most).
	Run func(ctx context.Context, argv []string) error
	// OS defaults to runtime.GOOS.
	OS string

	log *slog.Logger
	ws  daemon.Workspace
	mu  sync.Mutex // one launch file at a time
}

// OpenResponse is the body of POST /v1/hosts/{name}/open.
type OpenResponse struct {
	// Terminal is the app that was opened. For "print" nothing was: Command
	// is what to type.
	Terminal Terminal `json:"terminal"`
	Command  string   `json:"command,omitempty"`
}

// Name implements daemon.Service.
func (o *TerminalOpener) Name() string { return "ssh-terminal" }

// Start implements daemon.Service.
func (o *TerminalOpener) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if o.Paths.Home == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("ssh terminal: %w", err)
		}
		o.Paths.Home = home
	}
	if o.Run == nil {
		o.Run = runLaunch
	}
	if o.OS == "" {
		o.OS = runtime.GOOS
	}
	o.ws = h.Workspace()
	o.log = h.Logger().With("service", o.Name())
	return func(context.Context) error { return nil }, nil
}

// LoginArgv is the command that logs in to host as the user would by hand:
// exe is ferrybox, host a name of the ssh config.
func LoginArgv(exe, workspace, host string) []string {
	return []string{exe, "ssh", "-workspace", workspace, "--", host}
}

func runLaunch(ctx context.Context, argv []string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
	if said := strings.TrimSpace(string(out)); err != nil && said != "" {
		return errors.New(said)
	}
	return err
}

// Routes implements daemon.Router.
func (o *TerminalOpener) Routes() []api.Route {
	return []api.Route{{Pattern: "POST /v1/hosts/{name}/open", Handler: http.HandlerFunc(o.serveOpen)}}
}

func (o *TerminalOpener) serveOpen(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	fail := func(code int, err error) { api.WriteJSON(w, code, api.Error{Error: err.Error()}) }
	c, err := Load(o.Paths)
	if err != nil {
		fail(http.StatusInternalServerError, err)
		return
	}
	if _, ok := c.Host(name, LocalUser()); !ok {
		fail(http.StatusNotFound, fmt.Errorf("no host named %q", name))
		return
	}
	cfg, err := daemon.ReadConfig(o.ws.ConfigPath())
	if err != nil {
		fail(http.StatusInternalServerError, err)
		return
	}
	t, err := ParseTerminal(cfg.Terminal)
	if err != nil {
		fail(http.StatusInternalServerError, err)
		return
	}
	exe, err := o.Executable()
	if err != nil {
		fail(http.StatusInternalServerError, err)
		return
	}
	argv := LoginArgv(exe, o.ws.Dir, name)
	if ns.Overridden() {
		argv = append([]string{"/usr/bin/env", ns.Env + "=" + ns.Name()}, argv...)
	}
	if t == PrintOnly {
		line, err := CommandLine(argv)
		if err != nil {
			fail(http.StatusUnprocessableEntity, err)
			return
		}
		api.WriteJSON(w, http.StatusOK, OpenResponse{Terminal: t, Command: line})
		return
	}
	if o.OS != "darwin" {
		fail(http.StatusNotImplemented, errors.New("ferrybox opens a terminal only on macOS; copy the ssh command instead"))
		return
	}
	l, err := OpenFileIn(t, argv, o.Paths.Home, name)
	if err != nil {
		fail(http.StatusUnprocessableEntity, err)
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := WriteLaunchFile(l); err != nil {
		fail(http.StatusInternalServerError, err)
		return
	}
	if err := o.Run(r.Context(), l.Argv); err != nil {
		fail(http.StatusBadGateway, fmt.Errorf("opening %s: %w; pick another terminal in Settings, General", t, err))
		return
	}
	o.log.Info("opened a terminal", "host", name, "terminal", string(t))
	api.WriteJSON(w, http.StatusOK, OpenResponse{Terminal: t})
}
