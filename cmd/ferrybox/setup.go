package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/setup"
)

// Seams for tests: the OS, the runner for launchctl/systemctl, how long
// setup waits for a freshly started daemon to answer, the binary's
// permission check, and how paths are resolved (Homebrew's opt path).
var (
	serviceOS                  = runtime.GOOS
	serviceRunner setup.Runner = setup.ExecRunner{}
	serviceWait                = 5 * time.Second
	checkBinary                = setup.CheckBinary
	binaryPaths                = setup.OSPaths
	selfBinary                 = setup.Self
)

// newService describes the service for this user, workspace and binary.
func newService(ws daemon.Workspace, binary string) (*setup.Service, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	spec := setup.Spec{
		Namespace:  serviceNamespace(),
		Binary:     binary,
		Workspace:  ws.Dir,
		Home:       home,
		ConfigHome: os.Getenv("XDG_CONFIG_HOME"),
		UID:        os.Getuid(),
		User:       name,
	}
	return setup.New(serviceOS, spec, serviceRunner)
}

// serviceNamespace is the namespace a service file must set: "" when it is
// the binary's own default, else $FERRYBOX_NAMESPACE's.
func serviceNamespace() string {
	if ns.Overridden() {
		return ns.Name()
	}
	return ""
}

// namespaceSummary says what a namespace other than ferrybox uses, so its
// setup and doctor show it is not the installed ferrybox's.
func namespaceSummary() string {
	http, push := ns.PortsFor(ns.Name())
	return fmt.Sprintf("not the installed ferrybox: workspace %s, ~/.ssh/%s, ~/.aws/%s, Keychain service %s, %s %s, ports %d and %d",
		daemon.DefaultWorkspace, ns.Name(), ns.Name(), store.Service, serviceKind(), serviceName(), http, push)
}

// serviceKind and serviceName are the service manager and the service's
// name on this OS.
func serviceKind() string {
	if serviceOS == "linux" {
		return "systemd unit"
	}
	return "launchd label"
}

func serviceName() string {
	if serviceOS == "linux" {
		return setup.SystemdUnit
	}
	return setup.LaunchdLabel
}

// currentBinary is the path a service should run: this executable with
// symlinks (an fbx link) resolved, mapped to Homebrew's opt path for a
// Homebrew install.
func currentBinary() (string, error) {
	exe, err := selfBinary()
	if err != nil {
		return "", err
	}
	return setup.StableBinary(exe, binaryPaths)
}

func runSetup(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("setup", stderr)
	serviceOnly := fs.Bool("service-only", false, "install and start the background service (launchd on macOS, systemd user unit on Linux); the same as "+prog+" setup with no mode, without its HTTPS question")
	uninstall := fs.Bool("uninstall-service", false, "stop the background service and remove its file")
	https := fs.Bool("https", false, "serve the dashboard at https://"+httpsHost()+" through alm proxy (asks first, never replaces a link)")
	noHTTPS := fs.Bool("remove-https", false, "undo --https: remove the alm proxy link and go back to plain http://127.0.0.1")
	yes := fs.Bool("y", false, "with --https: do not ask")
	dryRun := fs.Bool("dry-run", false, "print the service file and commands without changing anything")
	wsFlag := fs.String("workspace", "", "workspace folder (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	binFlag := fs.String("binary", "", "ferrybox executable the service runs (default: this one)")
	replace := fs.Bool("replace", false, "install or uninstall even if the service runs another workspace (there is one service per user)")
	linkFbx := fs.Bool("link-fbx", false, "add the short name "+setup.ShortName+": a symlink next to the ferrybox binary (never replaces a file, skipped if "+setup.ShortName+" is on PATH)")
	allowGroup := fs.Bool(strings.TrimPrefix(setup.AllowGroupWritableFlag, "--"), false, "accept a binary in folders its group can write to, with a warning (never folders anyone can write to, or another user's). On macOS, folders you own with the group admin, as Homebrew makes them, are accepted without it")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage of %s setup:\n\n", prog)
		fmt.Fprintf(stderr, "With no mode flag, setup installs and starts the background service (the same as --service-only)\n")
		fmt.Fprintf(stderr, "and, when alm is installed, asks whether to serve the dashboard at https://%s too. After brew\n", httpsHost())
		fmt.Fprintf(stderr, "upgrade the daemon restarts itself into the new version once idle, so setup is only needed for the first\n")
		fmt.Fprintf(stderr, "install or when ferrybox asks for it.\n\n")
		fs.PrintDefaults()
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" setup: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	modes := 0
	for _, on := range []bool{*serviceOnly, *uninstall, *linkFbx, *https, *noHTTPS} {
		if on {
			modes++
		}
	}
	if modes > 1 {
		fmt.Fprintln(stderr, prog+" setup: pick one of:")
		fmt.Fprintln(stderr, "  "+prog+" setup                       install and start the background service (also --service-only)")
		fmt.Fprintln(stderr, "  "+prog+" setup --uninstall-service   remove it")
		fmt.Fprintln(stderr, "  "+prog+" setup --link-fbx            add the short name "+setup.ShortName+" next to the binary")
		fmt.Fprintln(stderr, "  "+prog+" setup --https               serve the dashboard at https://"+httpsHost()+" through alm proxy")
		fmt.Fprintln(stderr, "  "+prog+" setup --remove-https        undo that")
		return exitUsage
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, prog+" setup: %v\n", err)
		return exitError
	}
	if *linkFbx {
		return linkShortName(*binFlag, *dryRun, stdout, stderr)
	}
	if ns.Name() != ns.Release {
		fmt.Fprintf(stdout, "Namespace %s: %s.\n", ns.Name(), namespaceSummary())
	}

	ws, err := daemon.ResolveWorkspace(*wsFlag)
	if err != nil {
		return fail(err)
	}
	if *https {
		return setupHTTPS(ws, *yes, *dryRun, stdout, stderr)
	}
	if *noHTTPS {
		return removeHTTPS(ws, *dryRun, stdout, stderr)
	}
	binary := *binFlag
	if binary == "" {
		if binary, err = currentBinary(); err != nil {
			return fail(err)
		}
	} else if binary, err = setup.StableBinary(binary, binaryPaths); err != nil {
		return fail(err)
	} else if binary != *binFlag {
		fmt.Fprintf(stdout, "Using %s, Homebrew's path for ferrybox that survives brew upgrade and brew cleanup.\n", binary)
	}
	if !*uninstall {
		res, err := checkBinary(binary, *allowGroup)
		if err != nil {
			return fail(err)
		}
		for _, n := range res.Notes {
			fmt.Fprintln(stdout, n)
		}
		for _, w := range res.Warnings {
			fmt.Fprintln(stderr, w)
		}
	}
	svc, err := newService(ws, binary)
	if err != nil {
		return fail(err)
	}
	ctx := context.Background()

	// One service per user: don't switch or remove another workspace's
	// service by accident.
	if other, err := svc.InstalledWorkspace(); err != nil {
		return fail(err)
	} else if other != "" && other != ws.Dir && !*replace {
		action := "switch it to"
		if *uninstall {
			action = "remove it, not"
		}
		return fail(fmt.Errorf("the %s service %s runs the workspace %s. Pass -workspace %s, or -replace to %s %s",
			svc.Manager(), svc.Name(), other, other, action, ws.Dir))
	}

	if *uninstall {
		if *dryRun {
			fmt.Fprintf(stdout, "Would run:\n")
			for _, s := range svc.UninstallSteps() {
				fmt.Fprintf(stdout, "  %s\n", s)
			}
			fmt.Fprintf(stdout, "Would remove %s\n", svc.Path())
			for _, s := range svc.AfterUninstall() {
				fmt.Fprintf(stdout, "  %s\n", s)
			}
			return exitOK
		}
		if err := svc.Uninstall(ctx); err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "Stopped and removed the %s service %s (%s).\n", svc.Manager(), svc.Name(), svc.Path())
		fmt.Fprintf(stdout, "The workspace %s is untouched.\n", ws.Dir)
		if cfg, err := readConfig(ws); err == nil && cfg.DashboardURL != "" {
			fmt.Fprintf(stdout, "To remove %s too: %s setup --remove-https\n", cfg.DashboardURL, prog)
		}
		return exitOK
	}

	// Before the service starts, so it starts with the new config. A failure
	// here does not keep the service from being installed.
	code := exitOK
	if !*serviceOnly {
		if err := offerHTTPS(ctx, ws, *dryRun, stdout, stderr); err != nil {
			fmt.Fprintf(stderr, prog+" setup: HTTPS: %v\n", err)
			code = exitError
		}
	}

	if *dryRun {
		fmt.Fprintf(stdout, "Would write %s:\n\n%s\nWould run:\n", svc.Path(), svc.Render())
		for _, s := range svc.InstallSteps() {
			fmt.Fprintf(stdout, "  %s\n", s)
		}
		return exitOK
	}
	if err := svc.Install(ctx); err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "Wrote %s\n", svc.Path())
	fmt.Fprintf(stdout, "Loaded the %s service %s: %s %s\n", svc.Manager(), svc.Name(), binary, strings.Join(svc.Spec.Args(), " "))

	if st, err := waitForDaemon(ctx, ws); err == nil {
		fmt.Fprintf(stdout, "ferrybox %s is running (pid %d). Dashboard: %s\n", st.Version, st.PID, dashboardAt(st.DashboardURL, st.HTTPAddr))
	} else {
		fmt.Fprintf(stderr, "The service is loaded but the daemon is not answering yet (%v).\nSee %s and run: "+prog+" doctor\n", err, svc.Spec.ServiceLogPath())
	}
	if l, err := setup.PlanShortLink(binary, exec.LookPath); err == nil && !l.Done && l.Taken == "" {
		fmt.Fprintf(stdout, "Tip: %s setup --link-fbx lets you type %s instead of ferrybox.\n", prog, setup.ShortName)
	}
	if serviceOS == "linux" {
		if on, err := setup.Linger(ctx, serviceRunner, svc.Spec.User); err == nil && !on {
			fmt.Fprintf(stdout, "Note: user services stop when %s logs out. On a server, keep it running with:\n  %s\n", svc.Spec.User, setup.LingerHint(svc.Spec.User))
		}
	}
	return code
}

// waitForDaemon polls the socket until the daemon answers or serviceWait
// passes.
func waitForDaemon(ctx context.Context, ws daemon.Workspace) (api.Status, error) {
	deadline := time.Now().Add(serviceWait)
	c := api.NewSocketClient(ws.SocketPath())
	for {
		cctx, cancel := context.WithTimeout(ctx, time.Second)
		st, err := c.Status(cctx)
		cancel()
		if err == nil || !errors.Is(err, api.ErrNotRunning) || time.Now().After(deadline) {
			return st, err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// serviceState asks the service manager about the service for ws. It is nil
// on an OS without service support.
func serviceState(ctx context.Context, ws daemon.Workspace) (*setup.State, error) {
	binary, err := currentBinary()
	if err != nil {
		binary, _ = setup.Self() // only used to tell whether the file is up to date
	}
	svc, err := newService(ws, binary)
	if errors.Is(err, setup.ErrUnsupported) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	st, err := svc.Status(ctx)
	return &st, err
}

// shortLinkLookPath finds fbx on PATH; tests replace it.
var shortLinkLookPath = exec.LookPath

// linkShortName makes the fbx symlink next to the ferrybox binary (this one,
// symlinks resolved, or -binary). It never replaces a file, and does nothing
// if an fbx is already on PATH.
func linkShortName(binFlag string, dryRun bool, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, prog+" setup: %v\n", err)
		return exitError
	}
	binary := binFlag
	if binary == "" {
		var err error
		if binary, err = setup.Self(); err != nil {
			return fail(err)
		}
	}
	l, err := setup.PlanShortLink(binary, shortLinkLookPath)
	if err != nil {
		return fail(err)
	}
	switch {
	case l.Done:
		fmt.Fprintf(stdout, "%s already runs this ferrybox.\n", setup.ShortName)
		return exitOK
	case l.Taken != "":
		fmt.Fprintf(stdout, "Not adding %s: %s. Nothing was changed.\n", setup.ShortName, l.Taken)
		return exitOK
	case dryRun:
		fmt.Fprintf(stdout, "Would link %s -> %s\n", l.Path, l.Target)
		return exitOK
	}
	if err := l.Create(); err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "Linked %s -> %s. You can type %s instead of ferrybox.\n", l.Path, l.Target, setup.ShortName)
	if !l.OnPath {
		fmt.Fprintf(stdout, "Note: %s is not on your PATH, so add it there to type %s alone.\n", filepath.Dir(l.Path), setup.ShortName)
	}
	return exitOK
}
