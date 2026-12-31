package selfupdate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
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
	ownGroup(cmd)
	cmd.WaitDelay = cancelGrace
	err := cmd.Run()
	if ctx.Err() != nil && cmd.Process != nil {
		killGroup(cmd) // whatever ignored the interrupt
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

// RunBrew is BrewUpgrade with only a step hook.
func RunBrew(ctx context.Context, run Exec, brew string, out io.Writer, step func(string)) error {
	return (&BrewUpgrade{Run: run, Brew: brew, Out: out, Hooks: Hooks{Step: step}}).Do(ctx)
}

// Hooks are told how an upgrade goes; each may be nil.
type Hooks struct {
	// Step is told before each step (api.UpdateStep…).
	Step func(step string)
	// Archive is told the formula's archive, once read.
	Archive func(FormulaArchive)
	// Downloaded is told how far ferrybox's own download is; total is 0
	// while not known.
	Downloaded func(done, total int64)
	// ByBrew is told that brew downloads the archive itself, and why.
	ByBrew func(reason string)
}

// BrewUpgrade is one upgrade with Homebrew: it reads the tap's newest
// formula, downloads the formula's archive into Homebrew's cache itself
// (Download), then runs brew upgrade, which finds it there. When ferrybox
// cannot download it, brew does, as before, but a brew whose download has
// not grown for StallAfter is stopped and started once more.
//
// Only ferrybox's own tap is updated: brew update also fetches Homebrew
// itself and every other tap, which takes minutes on a slow connection and
// shows no progress. It still runs when the tap cannot be updated alone.
type BrewUpgrade struct {
	Run  Exec
	Brew string
	// Out gets what the commands print, each command line first, as
	// "$ brew …", and ferrybox's own lines as "==> …".
	Out io.Writer
	// Current is the running version: an archive that is not newer is not
	// downloaded. "" downloads any.
	Current string
	// Client is for the download; nil is NewDownloadClient.
	Client *http.Client
	// Log, when set, gets why ferrybox did not download the archive.
	Log *slog.Logger
	// StallAfter defaults to DefaultBrewStall.
	StallAfter time.Duration
	// Download, when set, changes the Download before it runs (tests).
	Download func(*Download)
	Hooks
}

// DefaultBrewStall is how long brew's download may bring nothing before
// brew is stopped and started again.
const DefaultBrewStall = 60 * time.Second

// brewPoll is how often brew's download is looked at.
var brewPoll = time.Second

// ErrBrewStalled: brew's download brought nothing twice in a row.
var ErrBrewStalled = errors.New("Nothing arrived from GitHub for a minute, twice; check the network or VPN") //nolint:staticcheck // a sentence for the dialog

var errStalled = errors.New("brew's download stalled")

// Do runs the upgrade.
func (b *BrewUpgrade) Do(ctx context.Context) error {
	if b.Brew == "" {
		return errNoBrew
	}
	if b.Log == nil {
		b.Log = slog.New(slog.DiscardHandler)
	}
	step := b.Step
	if step == nil {
		step = func(string) {}
	}
	env := BrewEnv(os.Environ(), b.Brew)
	step(api.UpdateStepFormula)
	if err := pullTap(ctx, b.Run, b.Brew, env, b.do(ctx, env, b.Out)); err != nil {
		if ctx.Err() != nil {
			return err
		}
		if err := b.do(ctx, env, b.Out)(b.Brew, "update", "--quiet"); err != nil {
			return err
		}
	}
	step(api.UpdateStepDownload)
	cache, _ := brewPath(ctx, b.Run, b.Brew, env, "--cache")
	archive, err := b.prefetch(ctx, env, cache)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		b.Log.Warn("ferrybox could not download the archive; brew downloads it", "err", err)
		fmt.Fprintf(b.Out, "==> ferrybox could not download it (%v); Homebrew downloads it now\n", err)
		if b.ByBrew != nil {
			b.ByBrew(err.Error())
		}
	}
	for try := 1; ; try++ {
		err := b.upgrade(ctx, env, cache, archive.URL)
		if !errors.Is(err, errStalled) {
			return err
		}
		if try == 2 {
			return ErrBrewStalled
		}
		b.Log.Warn("brew's download brought nothing; starting brew again", "after", b.stall())
		fmt.Fprintf(b.Out, "==> Nothing arrived for %s; starting brew again\n", span(int64(b.stall().Seconds())))
	}
}

func (b *BrewUpgrade) stall() time.Duration {
	if b.StallAfter > 0 {
		return b.StallAfter
	}
	return DefaultBrewStall
}

// do runs one command, its line first.
func (b *BrewUpgrade) do(ctx context.Context, env []string, out io.Writer) func(string, ...string) error {
	return func(name string, args ...string) error {
		label := filepath.Base(name) + " " + strings.Join(args, " ")
		fmt.Fprintf(b.Out, "$ %s\n", label)
		if err := b.Run(ctx, name, args, env, out); err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		return nil
	}
}

// errSkip: there is nothing for ferrybox to download (brew decides).
var errSkip = errors.New("skip")

// prefetch downloads the formula's archive into Homebrew's cache. It
// returns the archive whenever the formula names one, also on error.
func (b *BrewUpgrade) prefetch(ctx context.Context, env []string, cache string) (FormulaArchive, error) {
	tap, err := brewPath(ctx, b.Run, b.Brew, env, "--repository", Tap)
	if err != nil {
		return FormulaArchive{}, fmt.Errorf("no tap folder: %w", err)
	}
	text, err := os.ReadFile(filepath.Join(tap, "Formula", "ferrybox.rb"))
	if err != nil {
		return FormulaArchive{}, fmt.Errorf("no formula: %w", err)
	}
	a, err := ParseFormula(string(text), runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return FormulaArchive{}, err
	}
	if b.Archive != nil {
		b.Archive(a)
	}
	if b.Current != "" && !Newer(a.Tag, b.Current) {
		return a, nil // brew has nothing to upgrade
	}
	if getenv(env, "HOMEBREW_ARTIFACT_DOMAIN") != "" {
		return a, errors.New("HOMEBREW_ARTIFACT_DOMAIN is set, so Homebrew downloads from there")
	}
	if cache == "" {
		return a, errors.New("brew --cache printed no folder")
	}
	d := &Download{URL: a.URL, SHA256: a.SHA256, Name: a.Name, Dir: filepath.Join(cache, "downloads"),
		Client: b.Client, UserAgent: "ferrybox", Progress: b.Downloaded,
		Logf: func(f string, args ...any) { fmt.Fprintf(b.Out, "==> "+f+"\n", args...) }}
	if b.Download != nil {
		b.Download(d)
	}
	b.Log.Info("downloading the archive", "url", a.URL)
	fmt.Fprintf(b.Out, "==> Connecting to GitHub for %s\n", a.Name)
	start := time.Now()
	path, err := d.Run(ctx)
	if err != nil {
		return a, err
	}
	b.Log.Info("downloaded the archive", "path", path, "took", time.Since(start).Round(100*time.Millisecond), "asked_again", d.dropped.Load())
	fmt.Fprintf(b.Out, "==> Downloaded in %s; SHA-256 matches the formula: %s\n", span(max(1, int64(time.Since(start).Seconds()))), path)
	return a, nil
}

func getenv(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, _ := strings.Cut(env[i], "="); k == key {
			return v
		}
	}
	return ""
}

// upgrade runs brew upgrade once. It stops brew, and answers errStalled,
// when brew's download of url has not grown, and brew has printed nothing,
// for StallAfter. On failure the error has brew's own Error: line.
func (b *BrewUpgrade) upgrade(ctx context.Context, env []string, cache, url string) error {
	wctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	tail := &tailWriter{w: b.Out}
	var wg sync.WaitGroup
	if cache != "" {
		wg.Go(func() { b.watchBrew(wctx, cancel, filepath.Join(cache, "downloads"), url, tail) })
	}
	err := b.do(wctx, env, tail)(b.Brew, "upgrade", Formula)
	cancel(nil)
	wg.Wait()
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return err
	case errors.Is(context.Cause(wctx), errStalled):
		return errStalled
	}
	return brewError(err, tail.lines())
}

// watchBrew cancels with errStalled when nothing moves for StallAfter:
// neither brew's .incomplete file of url nor its output. Without a known
// url it watches only while any .incomplete file is there. It stops for
// good once the whole file is there or brew says it installs: brew must
// not be cut off then.
func (b *BrewUpgrade) watchBrew(ctx context.Context, cancel context.CancelCauseFunc, dir, url string, out *tailWriter) {
	pattern := filepath.Join(dir, "*.incomplete")
	whole := ""
	if url != "" {
		prefix := strings.TrimSuffix(CachePath(dir, url, "x"), "x")
		pattern, whole = prefix+"*.incomplete", prefix+"*"
	}
	// size is what brew has downloaded; any says an .incomplete is there.
	size := func() (n int64, any, done bool) {
		if whole != "" {
			files, _ := filepath.Glob(whole)
			for _, f := range files {
				if !strings.HasSuffix(f, ".incomplete") {
					return 0, false, true
				}
			}
		}
		files, _ := filepath.Glob(pattern)
		for _, f := range files {
			if fi, err := os.Stat(f); err == nil {
				n += fi.Size()
				any = true
			}
		}
		return n, any, false
	}
	t := time.NewTicker(brewPoll)
	defer t.Stop()
	last, _, _ := size()
	lastOut := out.written()
	moved := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			n, any, done := size()
			if done || out.installing.Load() {
				return
			}
			if o := out.written(); n != last || o != lastOut || url == "" && !any {
				last, lastOut, moved = n, o, now
			}
			if now.Sub(moved) >= b.stall() {
				cancel(errStalled)
				return
			}
		}
	}
}

// brewInstalls is a line brew prints when it begins to install. Older
// versions print "==> Upgrading 1 outdated package:" before they
// download, which is not one.
var brewInstalls = regexp.MustCompile(`(?m)^==> (?:Upgrading [^\d\s]|Installing |Pouring )`)

// BrewError is a failed brew command with what brew said.
type BrewError struct {
	// Line is brew's last "Error:" line, else its last line.
	Line string
	// Tail is its last lines.
	Tail []string
	Err  error
}

func (e *BrewError) Error() string {
	if e.Line == "" {
		return e.Err.Error()
	}
	return e.Line + " (" + e.Err.Error() + ")"
}

func (e *BrewError) Unwrap() error { return e.Err }

// tailLines is how many of brew's last lines a BrewError keeps.
const tailLines = 12

func brewError(err error, lines []string) error {
	e := &BrewError{Err: err, Tail: lines}
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "Error:") {
			e.Line = lines[i]
			break
		}
	}
	if e.Line == "" {
		for i := len(lines) - 1; i >= 0; i-- {
			if l := strings.TrimSpace(lines[i]); l != "" && !strings.HasPrefix(l, "$ ") {
				e.Line = l
				break
			}
		}
	}
	return e
}

// tailWriter passes writes on and keeps the last lines.
type tailWriter struct {
	w   io.Writer
	mu  sync.Mutex
	buf []byte
	n   int64
	// installing: brew has said it installs (brewInstalls).
	installing atomic.Bool
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.mu.Lock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - 16<<10; over > 0 {
		t.buf = append([]byte(nil), t.buf[over:]...)
	}
	t.n += int64(len(p))
	if !t.installing.Load() && brewInstalls.Match(t.buf) {
		t.installing.Store(true)
	}
	t.mu.Unlock()
	return t.w.Write(p)
}

func (t *tailWriter) written() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.n
}

func (t *tailWriter) lines() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	text := strings.ReplaceAll(string(t.buf), "\r", "\n")
	var out []string
	for l := range strings.Lines(text) {
		if l = strings.TrimRight(l, "\n "); l != "" {
			out = append(out, l)
		}
	}
	if len(out) > tailLines {
		out = out[len(out)-tailLines:]
	}
	return out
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
