package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/selfupdate"
)

// Seams for tests: the brew runner, the release check and this binary's
// path, used when no daemon is running; how often the job is polled.
var (
	upgradeExec       selfupdate.Exec = selfupdate.RunExec
	upgradeChecker                    = func() *selfupdate.Checker { return &selfupdate.Checker{Version: version} }
	upgradeExecutable                 = os.Executable
	upgradePoll                       = 500 * time.Millisecond
	upgradeRelease                    = func() bool { return ns.Name() == ns.Release && ns.Default() == ns.Release }
)

func runUpgrade(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("upgrade", stderr)
	yes := fs.Bool("y", false, "upgrade without asking")
	check := fs.Bool("check", false, "only check for a newer release and print it")
	stop := fs.Bool("cancel", false, "stop the upgrade that is running, as long as nothing is installed yet")
	wsFlag := fs.String("workspace", "", "workspace folder (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage of %s upgrade:\n\n", prog)
		fmt.Fprintf(stderr, "Checks for a newer ferrybox and, for a Homebrew install, gets the newest formula and runs brew upgrade\n")
		fmt.Fprintf(stderr, "through the daemon, which then restarts into the new version once nothing is busy.\n\n")
		fs.PrintDefaults()
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" upgrade: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, prog+" upgrade: %v\n", err)
		return exitError
	}
	if !upgradeRelease() {
		return fail(selfupdate.ErrDevBuild)
	}
	ws, err := daemon.ResolveWorkspace(*wsFlag)
	if err != nil {
		return fail(err)
	}
	ctx := context.Background()
	c := api.NewSocketClient(ws.SocketPath())
	if *stop {
		if err := c.Do(ctx, http.MethodPost, "/v1/update/cancel", nil, nil); err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, "The upgrade is being stopped. Nothing was changed.")
		return exitOK
	}
	var st api.Update
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err = c.Do(cctx, http.MethodPost, "/v1/update/check", nil, &st)
	cancel()
	if errors.Is(err, api.ErrNotRunning) {
		return upgradeWithoutDaemon(ctx, *check, *yes, stdout, stderr)
	}
	if err != nil {
		return fail(err)
	}
	printVersions(stdout, st.Current, st.Latest, st.Error)
	if line := selfupdate.Describe(&st); line != "" {
		fmt.Fprintf(stdout, "  update     %s\n", line)
	}
	if *check {
		return exitOK
	}
	switch {
	case st.Upgrading:
		fmt.Fprintln(stdout, "An upgrade is running already; follow it on the dashboard or with "+prog+" status, or stop it with "+prog+" upgrade --cancel.")
		return exitOK
	case st.InstallMethod != "brew":
		printManual(stdout, st.NotesURL)
		return exitOK
	case st.PendingRestart || st.AvailableVersion != "":
		fmt.Fprintln(stdout, "The new version is installed already; nothing to upgrade.")
		return exitOK
	case !st.Available:
		fmt.Fprintln(stdout, "ferrybox is up to date.")
		return exitOK
	}
	printPlan(stdout, st.AutoRestart, st.BlockedBy)
	if !*yes && !confirm(stderr, "Upgrade now?") {
		fmt.Fprintln(stdout, "Nothing was changed.")
		return exitOK
	}
	if err := c.Do(ctx, http.MethodPost, "/v1/update/upgrade", nil, nil); err != nil {
		return fail(err)
	}
	res, err := followUpgrade(ctx, c, stdout)
	if err != nil {
		return fail(err)
	}
	if res.Job != nil && res.Job.Error != "" {
		fmt.Fprintf(stderr, prog+" upgrade: %s\n", res.Job.Error)
		fmt.Fprintf(stderr, "Start again with %s upgrade, or run in a terminal: %s\n", prog, selfupdate.TerminalCommand)
		return exitError
	}
	u := res.Update
	switch {
	case res.Job != nil && res.Job.Cancelled:
		fmt.Fprintln(stdout, "The upgrade was stopped. Nothing was changed.")
	case u.AvailableVersion == "":
		fmt.Fprintln(stdout, "Homebrew has no newer ferrybox yet (the tap can lag the release by a few minutes); nothing changed.")
	case u.PendingRestart && len(u.BlockedBy) > 0:
		fmt.Fprintf(stdout, "Installed %s. The daemon restarts into it once these finish: %s.\n", u.AvailableVersion, strings.Join(u.BlockedBy, ", "))
	case u.PendingRestart:
		fmt.Fprintf(stdout, "Installed %s. The daemon is restarting into it.\n", u.AvailableVersion)
	default:
		fmt.Fprintf(stdout, "Installed %s. Restart ferrybox to use it: %s setup\n", u.AvailableVersion, prog)
	}
	return exitOK
}

func printVersions(w io.Writer, current, latest, checkErr string) {
	fmt.Fprintf(w, "ferrybox %s\n", current)
	switch {
	case latest != "":
		fmt.Fprintf(w, "  latest     %s\n", latest)
	case checkErr != "":
		fmt.Fprintf(w, "  latest     unknown (%s)\n", checkErr)
	}
}

func printManual(w io.Writer, notes string) {
	if notes == "" {
		notes = selfupdate.ReleasesURL
	}
	fmt.Fprintln(w, "This ferrybox was not installed with Homebrew, so it does not upgrade itself.")
	fmt.Fprintf(w, "Download the new release from %s, replace the binary, then run: %s setup\n", notes, prog)
}

func printPlan(w io.Writer, autoRestart bool, blockedBy []string) {
	fmt.Fprintln(w, "This runs:")
	for _, s := range selfupdate.BrewSteps() {
		fmt.Fprintf(w, "  %s\n", s)
	}
	switch {
	case !autoRestart:
		fmt.Fprintf(w, "The daemon does not run as its service, so restart it afterwards (%s setup).\n", prog)
	case len(blockedBy) > 0:
		fmt.Fprintf(w, "Then the daemon restarts into the new version once these finish: %s.\n", strings.Join(blockedBy, ", "))
	default:
		fmt.Fprintln(w, "Then the daemon restarts into the new version.")
	}
	fmt.Fprintln(w, "Saved tunnels and forwards reconnect by themselves after the restart.")
	fmt.Fprintln(w, "macOS may ask again to allow ferrybox's Keychain items (release builds are signed ad hoc): choose Always Allow.")
}

// followUpgrade prints the job's output as it comes until the job ends. In
// a terminal the last line shows how far it is.
func followUpgrade(ctx context.Context, c *api.Client, w io.Writer) (api.UpdateResponse, error) {
	printed := 0
	live := stdoutIsTTY(w)
	const clear = "\r\x1b[K"
	for {
		var res api.UpdateResponse
		if err := c.Get(ctx, "/v1/update", &res); err != nil {
			return res, err
		}
		if j := res.Job; j != nil {
			if len(j.Log) < printed {
				printed = 0 // the kept tail moved on
			}
			if live && len(j.Log) > printed {
				io.WriteString(w, clear)
			}
			io.WriteString(w, j.Log[printed:])
			printed = len(j.Log)
			if p := res.Update.Progress; live && p != nil && j.Running && (printed == 0 || strings.HasSuffix(j.Log, "\n")) {
				io.WriteString(w, clear+"  "+selfupdate.ProgressText(*p))
			}
			if !j.Running {
				if live {
					io.WriteString(w, clear)
				}
				return res, nil
			}
		}
		time.Sleep(upgradePoll)
	}
}

// upgradeWithoutDaemon checks and upgrades in this process: no daemon to
// restart, so brew alone does it.
func upgradeWithoutDaemon(ctx context.Context, check, yes bool, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, prog+" upgrade: %v\n", err)
		return exitError
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	r, cerr := upgradeChecker().Latest(cctx)
	cancel()
	errText := ""
	if cerr != nil {
		errText = cerr.Error()
	}
	printVersions(stdout, version, r.Tag, errText)
	fmt.Fprintln(stdout, "  daemon     not running")
	newer := r.Tag != "" && selfupdate.Newer(r.Tag, version)
	if check {
		if newer {
			fmt.Fprintf(stdout, "  update     %s available\n", r.Tag)
		}
		return exitOK
	}
	exe, err := upgradeExecutable()
	if err != nil {
		return fail(err)
	}
	if _, ok := selfupdate.HomebrewStable(exe); !ok {
		printManual(stdout, r.URL)
		return exitOK
	}
	if cerr == nil && !newer {
		fmt.Fprintln(stdout, "ferrybox is up to date.")
		return exitOK
	}
	fmt.Fprintln(stdout, "This runs:")
	for _, s := range selfupdate.BrewSteps() {
		fmt.Fprintf(stdout, "  %s\n", s)
	}
	if !yes && !confirm(stderr, "Upgrade now?") {
		fmt.Fprintln(stdout, "Nothing was changed.")
		return exitOK
	}
	var shown func(done, total int64)
	out := stdout
	if stdoutIsTTY(stdout) {
		out = clearLine{stdout}
		const clear = "\r\x1b[K"
		shown = func(done, total int64) {
			p := api.UpdateProgress{Step: api.UpdateStepDownload, Done: done, Total: total, Connecting: done == 0}
			io.WriteString(stdout, clear+"  "+selfupdate.ProgressText(p))
			if total > 0 && done == total {
				io.WriteString(stdout, clear)
			}
		}
	}
	if err := selfupdate.UpgradeDirect(ctx, exe, version, upgradeExec, out, shown); err != nil {
		fmt.Fprintf(stderr, prog+" upgrade: %v\n", err)
		fmt.Fprintf(stderr, "Start again with %s upgrade, or run in a terminal: %s\n", prog, selfupdate.TerminalCommand)
		return exitError
	}
	fmt.Fprintf(stdout, "Upgraded. Start the daemon with: %s setup\n", prog)
	return exitOK
}

// clearLine clears the progress line before each write.
type clearLine struct{ w io.Writer }

func (c clearLine) Write(p []byte) (int, error) {
	if _, err := io.WriteString(c.w, "\r\x1b[K"); err != nil {
		return 0, err
	}
	return c.w.Write(p)
}
