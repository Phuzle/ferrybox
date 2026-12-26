package selfupdate

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

// Formula is the Homebrew formula ferrybox upgrades.
const Formula = Tap + "/ferrybox"

// Tap is the tap it is in.
const Tap = "phuzle/tap"

// Exec runs one command with env, its stdout and stderr going to out.
type Exec func(ctx context.Context, name string, args, env []string, out io.Writer) error

// RunExec runs a real command (no shell).
func RunExec(ctx context.Context, name string, args, env []string, out io.Writer) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env, cmd.Stdout, cmd.Stderr = env, out, out
	return cmd.Run()
}

// cancelGrace is how long what is cancelled has to stop by itself.
var cancelGrace = 5 * time.Second

// RunExecGroup is RunExec for the daemon, in a process group of its own: when
// ctx ends, the programs brew started (curl, git) stop too, not only brew.
func RunExecGroup(ctx context.Context, name string, args, env []string, out io.Writer) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env, cmd.Stdout, cmd.Stderr = env, out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGINT) }
	cmd.WaitDelay = cancelGrace
	err := cmd.Run()
	if ctx.Err() != nil && cmd.Process != nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // whatever ignored the interrupt
	}
	return err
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
// hints, no auto-update (the tap is updated first), and
// HOMEBREW_NO_INSTALL_CLEANUP dropped so the old version is cleaned up as
// brew upgrade normally does.
func BrewEnv(environ []string, brew string) []string {
	var env []string
	path := ""
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "HOMEBREW_NO_INSTALL_CLEANUP", "HOMEBREW_NO_AUTO_UPDATE", "HOMEBREW_NO_ENV_HINTS", "NONINTERACTIVE", "GIT_TERMINAL_PROMPT":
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
	return append(env, "PATH="+path, "HOMEBREW_NO_AUTO_UPDATE=1", "HOMEBREW_NO_ENV_HINTS=1", "NONINTERACTIVE=1", "GIT_TERMINAL_PROMPT=0")
}

// BrewSteps are the commands an upgrade runs, for the CLI and the dialog.
func BrewSteps() []string {
	return []string{`git -C "$(brew --repository ` + Tap + `)" pull --ff-only`, "brew upgrade " + Formula}
}

// RunBrew reads the tap's newest formula, then runs brew upgrade of it,
// writing what they print to out (each command line first, as "$ brew …").
// step, when set, is told before each of the two (api.UpdateStep…).
//
// Only ferrybox's own tap is updated: brew update also fetches Homebrew
// itself and every other tap, which takes minutes on a slow connection and
// shows no progress. It still runs when the tap cannot be updated alone.
func RunBrew(ctx context.Context, run Exec, brew string, out io.Writer, step func(string)) error {
	if brew == "" {
		return errNoBrew
	}
	if step == nil {
		step = func(string) {}
	}
	env := BrewEnv(os.Environ(), brew)
	do := func(name string, args ...string) error {
		label := filepath.Base(name) + " " + strings.Join(args, " ")
		fmt.Fprintf(out, "$ %s\n", label)
		if err := run(ctx, name, args, env, out); err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		return nil
	}
	step(api.UpdateStepFormula)
	if err := pullTap(ctx, run, brew, env, do); err != nil {
		if ctx.Err() != nil {
			return err
		}
		if err := do(brew, "update", "--quiet"); err != nil {
			return err
		}
	}
	step(api.UpdateStepDownload)
	return do(brew, "upgrade", Formula)
}

// pullTap updates the clone of ferrybox's tap alone. Git gives up on a
// connection that brings nothing for a minute.
func pullTap(ctx context.Context, run Exec, brew string, env []string, do func(string, ...string) error) error {
	dir, err := brewPath(ctx, run, brew, env, "--repository", Tap)
	if err != nil {
		return err
	}
	if !exists(filepath.Join(dir, ".git")) {
		return fmt.Errorf("%s is not a clone", dir)
	}
	return do("git", "-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "http.lowSpeedLimit=1", "-c", "http.lowSpeedTime=60",
		"pull", "--ff-only", "--quiet")
}

// brewPath is the folder brew answers args with (brew --cache …).
func brewPath(ctx context.Context, run Exec, brew string, env []string, args ...string) (string, error) {
	var b bytes.Buffer
	if err := run(ctx, brew, args, env, &b); err != nil {
		return "", err
	}
	p := strings.TrimSpace(b.String())
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("brew %s printed no folder", strings.Join(args, " "))
	}
	return p, nil
}

// execLookPath is exec.LookPath.
var execLookPath = exec.LookPath
