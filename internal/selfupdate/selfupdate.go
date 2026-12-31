// Package selfupdate keeps an installed ferrybox up to date without
// `ferrybox setup`:
//
//   - It asks GitHub for the latest release every CheckEvery (and on
//     demand), and /v1/status says when a newer one is out.
//   - POST /v1/update/upgrade (the dashboard's Upgrade button, fbx upgrade)
//     updates ferrybox's tap and runs brew upgrade for a Homebrew install, as
//     a job whose output and progress GET /v1/update shows. Other installs get the release page.
//   - Whoever ran brew upgrade, the daemon notices: Homebrew moves the opt
//     link (<prefix>/opt/ferrybox/bin/ferrybox, the path the service runs)
//     to the new version, and the running daemon keeps the old file until it
//     restarts. Every Interval it looks behind the link; when another
//     executable is there and answers `version --short`, it restarts into it
//     once nothing that a restart would break is running (Busy), by exiting
//     with ExitRestart so launchd (KeepAlive, SuccessfulExit false) or
//     systemd (Restart=on-failure) starts the new binary.
//
// Only the installed ferrybox (release namespace, release build) does any of
// this, and it restarts itself only when it runs as its own service from
// that opt path: ferrybox serve in a terminal, or a development build, just
// reports "a newer binary is installed, restart to use it".
//
// Saved forwards and SSM tunnels are not blockers: they are kept in the
// database with their on/off state and the new daemon starts the ones that
// were on (sshm.Forwards.Start). The notifier app's copy of the binary is
// refreshed by the new daemon itself (notifier.Alerter writes the bundle
// when the binary changes), so nothing else of setup needs to run again.
package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/cli"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// Busy is something a restart would cut off: it answers what runs now, one
// short reason each ("AWS sign-in for lyzr"), or nothing when idle.
type Busy interface {
	Busy() []string
}

// BusyFunc makes a function a Busy.
type BusyFunc func() []string

func (f BusyFunc) Busy() []string { return f() }

// ExitRestart is the exit code of a daemon that stops to restart into a new
// binary: non-zero, so its service manager starts it again (EX_TEMPFAIL).
const ExitRestart = 75

// Defaults.
const (
	DefaultInterval   = 10 * time.Second
	DefaultCheckEvery = 6 * time.Hour
	DefaultCheckDelay = time.Minute
	// DefaultMaxWait is how long a restart waits for Soft blockers (a
	// password prompt can be held for hours) before it goes ahead anyway.
	// Busy blockers are always waited for: each of them ends by itself
	// (sign-ins and key jobs time out).
	DefaultMaxWait = 30 * time.Minute
	// minCheckGap keeps POST /v1/update/check from asking GitHub again and
	// again.
	minCheckGap = 10 * time.Second
	maxJobLog   = 64 << 10
	// LastVersionFile, in the workspace, is the version the daemon last
	// ran: a new daemon that finds an older one says it was updated.
	LastVersionFile = "last-version"
)

// Updater is the daemon service.
type Updater struct {
	// Version is the running ferrybox's.
	Version string
	// Enabled is false for a development build: no checks, no restarts,
	// and the routes answer that it does not update itself.
	Enabled bool
	// Managed says the daemon runs as its own launchd agent or systemd
	// unit (ServiceManaged), and Argv0 is the path it was started by: a
	// restart needs both, with Argv0 the Homebrew opt path (an old service
	// file that names a Cellar path would start a version brew removed).
	Managed bool
	Argv0   string
	// Busy is waited for before a restart; Soft only up to MaxWait.
	Busy []Busy
	Soft []Busy
	// Notify gets the ferrybox.update events; nil sends none.
	Notify notify.Poster
	// History, when set, gets a timeline line for each update.
	History history.Recorder
	// Restart stops the daemon so that it exits with ExitRestart.
	Restart func()

	// Seams for tests; nil means the real ones.
	Executable    func() (string, error)          // os.Executable
	Stable        func(exe string) (string, bool) // HomebrewStable
	BinaryVersion func(context.Context, string) (string, error)
	Checker       *Checker
	RunBrew       Exec                       // RunExec
	Client        *http.Client               // for the download; NewDownloadClient
	Download      func(*Download)            // changes each Download before it runs
	FindBrew      func(stable string) string // FindBrew with exec.LookPath
	Interval      time.Duration              // DefaultInterval
	CheckEvery    time.Duration              // DefaultCheckEvery
	CheckDelay    time.Duration              // first check after start; DefaultCheckDelay
	MaxWait       time.Duration              // DefaultMaxWait
	Now           func() time.Time

	mu         sync.Mutex
	log        *slog.Logger
	ctx        context.Context
	kick       chan struct{}
	wsDir      string
	binary     *Binary
	st         api.Update
	seenPath   string    // the new binary last looked at
	since      time.Time // when the pending restart was found
	restarting bool
	lastCheck  time.Time
	archive    Asset // the latest release's, for this computer
	job        *api.UpdateJob
	jobLog     []byte
	progress   *progress // of the running job
	cancelJob  context.CancelFunc
	wg         sync.WaitGroup
}

var (
	_ daemon.Service = (*Updater)(nil)
	_ daemon.Router  = (*Updater)(nil)
)

// Name implements daemon.Service.
func (u *Updater) Name() string { return "selfupdate" }

func (u *Updater) now() time.Time {
	if u.Now != nil {
		return u.Now()
	}
	return time.Now()
}

// Start implements daemon.Service.
func (u *Updater) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if !u.Enabled {
		return nil, nil
	}
	if u.Interval <= 0 {
		u.Interval = DefaultInterval
	}
	if u.CheckEvery <= 0 {
		u.CheckEvery = DefaultCheckEvery
	}
	if u.CheckDelay <= 0 {
		u.CheckDelay = DefaultCheckDelay
	}
	if u.MaxWait <= 0 {
		u.MaxWait = DefaultMaxWait
	}
	if u.Checker == nil {
		u.Checker = &Checker{Version: u.Version}
	}
	if u.Executable == nil {
		u.Executable = os.Executable
	}
	if u.Stable == nil {
		u.Stable = HomebrewStable
	}
	if u.BinaryVersion == nil {
		u.BinaryVersion = BinaryVersion
	}
	if u.RunBrew == nil {
		u.RunBrew = RunExecGroup
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	u.mu.Lock()
	u.log = h.Logger().With("service", u.Name())
	u.ctx = ctx
	u.kick = make(chan struct{}, 1)
	u.wsDir = h.Workspace().Dir
	u.st = api.Update{Current: u.Version, InstallMethod: "other"}
	if exe, err := u.Executable(); err == nil {
		if stable, ok := u.Stable(exe); ok {
			u.st.InstallMethod = "brew"
			if b, err := NewBinary(exe, stable); err == nil {
				u.binary = b
			} else {
				u.log.Warn("cannot watch for upgrades", "err", err)
			}
		}
	}
	u.st.AutoRestart = u.canRestart()
	u.mu.Unlock()

	u.announce(ctx)
	u.wg.Go(func() { u.loop(ctx) })
	return func(stopCtx context.Context) error {
		cancel()
		done := make(chan struct{})
		go func() { u.wg.Wait(); close(done) }()
		select {
		case <-done:
			return nil
		case <-stopCtx.Done():
			return stopCtx.Err()
		}
	}, nil
}

// canRestart: run by the service manager, from the opt path. u.mu is held.
func (u *Updater) canRestart() bool {
	return u.Managed && u.binary != nil && u.Restart != nil && filepath.Clean(u.Argv0) == u.binary.Stable
}

// announce posts "updated" when the last version the workspace ran differs
// from this one, and writes this one down.
func (u *Updater) announce(ctx context.Context) {
	if u.wsDir == "" {
		return
	}
	path := filepath.Join(u.wsDir, LastVersionFile)
	old, err := os.ReadFile(path)
	prev := strings.TrimSpace(string(old))
	if err == nil && prev != "" && !Same(prev, u.Version) {
		u.log.Info("ferrybox was updated", "from", prev, "to", u.Version)
		u.record(history.OK, "Updated to "+vee(u.Version), "It was "+vee(prev))
		u.post(ctx, notify.Event{Kind: notify.Update, Severity: notify.Success, Key: "ferrybox:update",
			Title: "ferrybox updated to " + vee(u.Version), Body: "It was " + vee(prev) + "."})
	}
	if err != nil || !Same(prev, u.Version) {
		if err := os.WriteFile(path, []byte(u.Version+"\n"), 0o600); err != nil {
			u.log.Warn("cannot write the running version down", "err", err)
		}
	}
}

// vee puts a "v" before a version that has none.
func vee(v string) string {
	if v == "" || strings.HasPrefix(v, "v") {
		return v
	}
	return "v" + v
}

func (u *Updater) record(result history.Result, text, detail string) {
	if u.History != nil {
		u.History.Record(history.Event{Kind: history.Change, Object: "ferrybox", Result: result, Text: text, Detail: detail, Link: updatesPage})
	}
}

func (u *Updater) post(ctx context.Context, e notify.Event) {
	if u.Notify == nil {
		return
	}
	if err := u.Notify.Post(ctx, e); err != nil && u.log != nil {
		u.log.Warn("could not post", "err", err)
	}
}

func (u *Updater) loop(ctx context.Context) {
	t := time.NewTicker(u.Interval)
	defer t.Stop()
	next := u.now().Add(u.CheckDelay)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-u.kick:
		}
		if !u.now().Before(next) {
			u.Check(ctx)
			next = u.now().Add(u.CheckEvery)
		}
		u.Step(ctx)
	}
}

// Kick makes the loop look again now.
func (u *Updater) Kick() {
	select {
	case u.kick <- struct{}{}:
	default:
	}
}

// Step looks for a new binary and restarts into it when it can (the loop
// runs it every Interval).
func (u *Updater) Step(ctx context.Context) {
	u.watch(ctx)
	u.maybeRestart()
}

func (u *Updater) watch(ctx context.Context) {
	u.mu.Lock()
	b := u.binary
	u.mu.Unlock()
	if b == nil {
		return
	}
	path, changed := b.Changed()
	u.mu.Lock()
	if !changed {
		u.seenPath = ""
		u.st.AvailableVersion, u.st.PendingRestart, u.st.BlockedBy, u.st.RestartError = "", false, nil, ""
		u.mu.Unlock()
		return
	}
	if path == u.seenPath {
		u.mu.Unlock()
		return
	}
	u.seenPath = path
	u.mu.Unlock()

	v, err := u.BinaryVersion(ctx, path)
	if ctx.Err() != nil {
		return
	}
	u.mu.Lock()
	if err != nil {
		u.st.AvailableVersion, u.st.PendingRestart, u.st.BlockedBy = "", false, nil
		u.st.RestartError = err.Error()
		u.mu.Unlock()
		u.log.Error("a new ferrybox is installed but does not run; not restarting into it", "path", path, "err", err)
		u.record(history.Failed, "The new ferrybox does not start", "")
		u.post(ctx, notify.Event{Kind: notify.Update, Severity: notify.Error, Key: "ferrybox:update",
			Title: "The new ferrybox does not start",
			Body:  err.Error() + ". ferrybox keeps running " + vee(u.Version) + "; try brew reinstall ferrybox."})
		return
	}
	if Same(v, u.Version) {
		// brew reinstall of the same version: nothing to restart for.
		u.st.AvailableVersion, u.st.PendingRestart, u.st.RestartError = "", false, ""
		u.mu.Unlock()
		return
	}
	u.st.AvailableVersion, u.st.RestartError = v, ""
	u.st.PendingRestart = u.canRestart()
	u.since = u.now()
	auto := u.st.PendingRestart
	u.mu.Unlock()
	hard, soft := u.blockers()
	all := slices.Concat(hard, soft)
	u.log.Info("a new ferrybox is installed", "version", v, "path", path, "auto_restart", auto, "blocked_by", all)
	e := notify.Event{Kind: notify.Update, Severity: notify.Info, Key: "ferrybox:update", Title: "ferrybox " + vee(v) + " installed"}
	switch {
	case !auto:
		e.Body = "Restart ferrybox to use it: " + cli.Command("setup") + "."
	case len(all) > 0:
		e.Body = "Restarting when idle (waiting for: " + strings.Join(all, ", ") + "). Tunnels reconnect by themselves."
	default:
		e.Body = "Restarting now. Tunnels reconnect by themselves."
	}
	u.post(ctx, e)
}

// blockers asks every Busy and Soft.
func (u *Updater) blockers() (hard, soft []string) {
	for _, b := range u.Busy {
		hard = append(hard, b.Busy()...)
	}
	for _, b := range u.Soft {
		soft = append(soft, b.Busy()...)
	}
	return hard, soft
}

func (u *Updater) maybeRestart() {
	u.mu.Lock()
	if !u.st.PendingRestart || u.restarting {
		u.mu.Unlock()
		return
	}
	since := u.since
	u.mu.Unlock()
	hard, soft := u.blockers()
	waited := u.now().Sub(since)
	now := len(hard) == 0 && (len(soft) == 0 || waited >= u.MaxWait)
	u.mu.Lock()
	u.st.BlockedBy = slices.Concat(hard, soft)
	if now {
		u.restarting = true
	}
	v := u.st.AvailableVersion
	u.mu.Unlock()
	if !now {
		return
	}
	if len(soft) > 0 {
		u.log.Warn("restarting for the update after waiting", "waited", waited.Round(time.Second), "cutting_off", soft)
	}
	u.log.Info("restarting into the new ferrybox", "version", v)
	u.Restart()
}

// Check asks GitHub for the latest release now (at most every 10 s).
func (u *Updater) Check(ctx context.Context) {
	u.mu.Lock()
	if !u.lastCheck.IsZero() && u.now().Sub(u.lastCheck) < minCheckGap {
		u.mu.Unlock()
		return
	}
	u.lastCheck = u.now()
	u.mu.Unlock()
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r, err := u.Checker.Latest(cctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	if err != nil {
		u.st.Error = err.Error()
		if u.log != nil {
			u.log.Debug("update check failed", "err", err)
		}
		return
	}
	t := u.now().UTC().Truncate(time.Second)
	u.st.Latest, u.st.NotesURL, u.st.CheckedAt, u.st.Error = r.Tag, r.URL, &t, ""
	u.archive = r.archive(runtime.GOOS, runtime.GOARCH)
}

// Status is the update part of /v1/status; nil for a development build.
func (u *Updater) Status() *api.Update {
	if u == nil || !u.Enabled {
		return nil
	}
	st := u.snapshot().Update
	return &st
}

func (u *Updater) snapshot() api.UpdateResponse {
	u.mu.Lock()
	defer u.mu.Unlock()
	st := u.st
	st.Current = u.Version
	st.BlockedBy = slices.Clone(st.BlockedBy)
	if st.InstallMethod == "" {
		st.InstallMethod = "other"
	}
	st.Available = st.Latest != "" && Newer(st.Latest, u.Version) &&
		(st.AvailableVersion == "" || Newer(st.Latest, st.AvailableVersion))
	r := api.UpdateResponse{Update: st}
	if u.job != nil {
		j := *u.job
		j.Log = string(u.jobLog)
		r.Job = &j
		r.Update.Upgrading = j.Running
		if j.Running && u.progress != nil {
			p := u.progress.report(u.now())
			r.Update.Progress = &p
		}
	}
	return r
}

// ErrNotBrew is the upgrade's answer for an install Homebrew did not make.
var ErrNotBrew = errors.New("this ferrybox was not installed with Homebrew, so it cannot upgrade itself: download the new release from " + ReleasesURL)

// ErrUpgradeRunning means an upgrade job runs already.
var ErrUpgradeRunning = errors.New("an upgrade is running already")

// ErrNoUpgrade: there is no upgrade to cancel.
var ErrNoUpgrade = errors.New("no upgrade is running")

// ErrInstalling: Homebrew is replacing files, so stopping it could leave
// ferrybox half installed.
var ErrInstalling = errors.New("Homebrew is installing the new version already; it finishes in a moment")

// Cancel stops the running upgrade, unless Homebrew installs already.
func (u *Updater) Cancel() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.job == nil || !u.job.Running {
		return ErrNoUpgrade
	}
	u.progress.sample(u.now())
	if !u.progress.cancellable() {
		return ErrInstalling
	}
	u.job.Cancelled = true
	u.cancelJob()
	return nil
}

// Upgrade starts reading the newest formula and brew upgrade in the
// background. When they install a new version, the loop restarts into it as soon as nothing is
// busy (the user asked, so there is no other wait).
func (u *Updater) Upgrade() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.st.InstallMethod != "brew" {
		return ErrNotBrew
	}
	if u.job != nil && u.job.Running {
		return ErrUpgradeRunning
	}
	stable := ""
	if u.binary != nil {
		stable = u.binary.Stable
	}
	var brew string
	if u.FindBrew != nil {
		brew = u.FindBrew(stable)
	} else {
		brew = FindBrew(stable, execLookPath, exists)
	}
	u.job = &api.UpdateJob{Running: true, Started: u.now().UTC()}
	u.jobLog = nil
	job := u.job
	ctx := u.ctx
	bctx, cancel := context.WithCancel(ctx)
	u.cancelJob = cancel
	u.progress = newProgress(u.now(), u.archive)
	u.wg.Go(func() {
		defer cancel()
		u.log.Info("upgrading with brew", "brew", brew)
		u.wg.Go(func() { u.follow(bctx, brew) })
		locked := func(f func(p *progress, now time.Time)) {
			u.mu.Lock()
			defer u.mu.Unlock()
			f(u.progress, u.now())
		}
		b := &BrewUpgrade{Run: u.RunBrew, Brew: brew, Out: jobWriter{u}, Current: u.Version, Log: u.log, Client: u.Client,
			Hooks: Hooks{
				Step:       func(step string) { locked(func(p *progress, now time.Time) { p.start(step, now) }) },
				Archive:    func(a FormulaArchive) { locked(func(p *progress, _ time.Time) { p.formulaArchive(a) }) },
				Downloaded: func(done, total int64) { locked(func(p *progress, now time.Time) { p.downloaded(now, done, total) }) },
				ByBrew:     func(reason string) { locked(func(p *progress, _ time.Time) { p.byBrew(reason) }) },
			}}
		b.Download = u.Download
		err := b.Do(bctx)
		cancel()
		u.watch(ctx) // what brew installed, now
		u.mu.Lock()
		t := u.now().UTC()
		job.Running, job.Ended = false, &t
		switch {
		case err == nil:
			job.Cancelled = false // it was done before it could be stopped
			job.Installed = u.st.AvailableVersion
		case job.Cancelled:
			err = nil // as asked
			u.log.Info("upgrade cancelled")
		default:
			job.Error = err.Error()
		}
		u.mu.Unlock()
		if err != nil {
			var be *BrewError
			if errors.As(err, &be) {
				u.log.Warn("upgrade failed", "err", err, "last_lines", strings.Join(be.Tail, "\n"))
			} else {
				u.log.Warn("upgrade failed", "err", err)
			}
			u.record(history.Failed, "Upgrade failed", err.Error())
			u.post(ctx, notify.Event{Kind: notify.Update, Severity: notify.Error, Key: "ferrybox:update",
				Title: "ferrybox upgrade failed", Body: err.Error() + ". Start again, or run in a terminal: " + TerminalCommand + "."})
		}
		u.Kick()
	})
	return nil
}

// jobWriter keeps the tail of the job's output.
type jobWriter struct{ u *Updater }

func (w jobWriter) Write(p []byte) (int, error) {
	w.u.mu.Lock()
	defer w.u.mu.Unlock()
	w.u.jobLog = append(w.u.jobLog, p...)
	if over := len(w.u.jobLog) - maxJobLog; over > 0 {
		w.u.jobLog = append([]byte(nil), w.u.jobLog[over:]...)
	}
	return len(p), nil
}

var _ io.Writer = jobWriter{}

// Routes implements daemon.Router: GET /v1/update, POST /v1/update/check,
// POST /v1/update/upgrade and /v1/update/cancel, on the socket and (behind the dashboard
// session) on the HTTP address.
func (u *Updater) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/update", Handler: http.HandlerFunc(u.serveGet)},
		{Pattern: "POST /v1/update/check", Handler: http.HandlerFunc(u.serveCheck)},
		{Pattern: "POST /v1/update/upgrade", Handler: http.HandlerFunc(u.serveUpgrade)},
		{Pattern: "POST /v1/update/cancel", Handler: http.HandlerFunc(u.serveCancel)},
	}
}

// ErrDevBuild is the routes' answer in a development build.
var ErrDevBuild = errors.New("a development build does not update itself")

func (u *Updater) disabled(w http.ResponseWriter) bool {
	if u.Enabled {
		return false
	}
	api.WriteJSON(w, http.StatusConflict, api.Error{Error: ErrDevBuild.Error()})
	return true
}

func (u *Updater) serveGet(w http.ResponseWriter, r *http.Request) {
	if u.disabled(w) {
		return
	}
	api.WriteJSON(w, http.StatusOK, u.snapshot())
}

func (u *Updater) serveCheck(w http.ResponseWriter, r *http.Request) {
	if u.disabled(w) {
		return
	}
	u.Check(r.Context())
	api.WriteJSON(w, http.StatusOK, u.snapshot().Update)
}

func (u *Updater) serveUpgrade(w http.ResponseWriter, r *http.Request) {
	if u.disabled(w) {
		return
	}
	if err := u.Upgrade(); err != nil {
		api.WriteJSON(w, http.StatusConflict, api.Error{Error: err.Error()})
		return
	}
	api.WriteJSON(w, http.StatusAccepted, u.snapshot())
}

func (u *Updater) serveCancel(w http.ResponseWriter, r *http.Request) {
	if u.disabled(w) {
		return
	}
	if err := u.Cancel(); err != nil {
		api.WriteJSON(w, http.StatusConflict, api.Error{Error: err.Error()})
		return
	}
	api.WriteJSON(w, http.StatusAccepted, u.snapshot())
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// TerminalCommand is the upgrade to run in a terminal instead.
const TerminalCommand = "brew upgrade " + Formula

// UpgradeDirect runs the upgrade without a daemon (fbx upgrade when none is
// running), printing brew's output to out. exe is os.Executable, current
// the running version; downloaded, when set, is told how far ferrybox's own
// download is (total 0 while not known).
func UpgradeDirect(ctx context.Context, exe, current string, run Exec, out io.Writer, downloaded func(done, total int64)) error {
	stable, ok := HomebrewStable(exe)
	if !ok {
		return ErrNotBrew
	}
	b := &BrewUpgrade{Run: run, Brew: FindBrew(stable, execLookPath, exists), Out: out, Current: current,
		Hooks: Hooks{Downloaded: downloaded}}
	return b.Do(ctx)
}

// Describe is one line about st for ferrybox status, or "" when there is
// nothing to say.
func Describe(st *api.Update) string {
	if st == nil {
		return ""
	}
	switch {
	case st.Upgrading:
		if st.Progress != nil {
			return "upgrading: " + ProgressText(*st.Progress)
		}
		return "upgrading (brew upgrade is running)"
	case st.RestartError != "":
		return "a new version is installed but does not run: " + st.RestartError
	case st.PendingRestart && len(st.BlockedBy) > 0:
		return fmt.Sprintf("%s installed, restarting when idle (waiting for: %s)", vee(st.AvailableVersion), strings.Join(st.BlockedBy, ", "))
	case st.PendingRestart:
		return vee(st.AvailableVersion) + " installed, restarting now"
	case st.AvailableVersion != "":
		return vee(st.AvailableVersion) + " installed; restart ferrybox to use it (" + cli.Command("setup") + ")"
	case st.Available && st.InstallMethod == "brew":
		return vee(st.Latest) + " available (run: " + cli.Command("upgrade") + ")"
	case st.Available:
		return vee(st.Latest) + " available: " + ReleasesURL
	}
	return ""
}
