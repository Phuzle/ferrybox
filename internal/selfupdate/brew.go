package selfupdate

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Formula is the Homebrew formula ferrybox upgrades.
const Formula = "phuzle/tap/ferrybox"

// Exec runs one command with env, its stdout and stderr going to out.
type Exec func(ctx context.Context, name string, args, env []string, out io.Writer) error

// RunExec runs a real command (no shell).
func RunExec(ctx context.Context, name string, args, env []string, out io.Writer) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env, cmd.Stdout, cmd.Stderr = env, out, out
	return cmd.Run()
}

// FindBrew is the brew to upgrade with: the one of the Homebrew prefix that
// installed ferrybox (stable is its opt path), else brew on PATH, else the
// usual places. launchd starts the daemon with a short PATH, so the prefix's
// own brew is the one found first. "" when there is none.
func FindBrew(stable string, lookPath func(string) (string, error), exists func(string) bool) string {
	if stable != "" {
		if b := BrewFor(stable); exists(b) {
			return b
		}
	}
	if p, err := lookPath("brew"); err == nil {
		return p
	}
	for _, p := range []string{"/opt/homebrew/bin/brew", "/usr/local/bin/brew", "/home/linuxbrew/.linuxbrew/bin/brew"} {
		if exists(p) {
			return p
		}
	}
	return ""
}

// BrewEnv is environ for brew: its own folder first on PATH, no prompts or
// hints, no second auto-update (brew update runs first), and
// HOMEBREW_NO_INSTALL_CLEANUP dropped so the old version is cleaned up as
// brew upgrade normally does.
func BrewEnv(environ []string, brew string) []string {
	var env []string
	path := ""
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "HOMEBREW_NO_INSTALL_CLEANUP", "HOMEBREW_NO_AUTO_UPDATE", "HOMEBREW_NO_ENV_HINTS", "NONINTERACTIVE":
			continue
		case "PATH":
			path = v
			continue
		}
		env = append(env, kv)
	}
	dir := filepath.Dir(brew)
	path = strings.Trim(dir+":"+filepath.Join(filepath.Dir(dir), "sbin")+":"+path, ":")
	if !strings.Contains(":"+path+":", ":/usr/bin:") {
		path += ":/usr/bin:/bin:/usr/sbin:/sbin"
	}
	return append(env, "PATH="+path, "HOMEBREW_NO_AUTO_UPDATE=1", "HOMEBREW_NO_ENV_HINTS=1", "NONINTERACTIVE=1")
}

// BrewSteps are the commands an upgrade runs, for the CLI and the dialog.
func BrewSteps() [][]string {
	return [][]string{{"update", "--quiet"}, {"upgrade", Formula}}
}

// RunBrew runs brew update, then brew upgrade of the formula, writing what
// they print to out (each command line first, as "$ brew …").
func RunBrew(ctx context.Context, run Exec, brew string, out io.Writer) error {
	if brew == "" {
		return errNoBrew
	}
	env := BrewEnv(os.Environ(), brew)
	for _, args := range BrewSteps() {
		fmt.Fprintf(out, "$ brew %s\n", strings.Join(args, " "))
		if err := run(ctx, brew, args, env, out); err != nil {
			return fmt.Errorf("brew %s: %w", strings.Join(args, " "), err)
		}
	}
	return nil
}

// execLookPath is exec.LookPath.
var execLookPath = exec.LookPath
