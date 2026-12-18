package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"runtime"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/setup"
)

// Seams for tests: the OS, the runner for launchctl/systemctl, and how long
// setup waits for a freshly started daemon to answer.
var (
	serviceOS                  = runtime.GOOS
	serviceRunner setup.Runner = setup.ExecRunner{}
	serviceWait                = 5 * time.Second
	checkBinary                = setup.CheckBinary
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
		Binary:     binary,
		Workspace:  ws.Dir,
		Home:       home,
		ConfigHome: os.Getenv("XDG_CONFIG_HOME"),
		UID:        os.Getuid(),
		User:       name,
	}
	return setup.New(serviceOS, spec, serviceRunner)
}

// currentBinary is the path a service should run: this executable, mapped
// off a versioned Homebrew path.
func currentBinary() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return setup.StableBinary(exe, func(p string) bool { _, err := os.Stat(p); return err == nil })
}

func runSetup(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("setup", stderr)
	serviceOnly := fs.Bool("service-only", false, "install and start the background service (launchd on macOS, systemd user unit on Linux)")
	uninstall := fs.Bool("uninstall-service", false, "stop the background service and remove its file")
	dryRun := fs.Bool("dry-run", false, "print the service file and commands without changing anything")
	wsFlag := fs.String("workspace", "", "workspace folder (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	binFlag := fs.String("binary", "", "ferrybox executable the service runs (default: this one)")
	replace := fs.Bool("replace", false, "install or uninstall even if the service runs another workspace (there is one service per user)")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "ferrybox setup: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	if *serviceOnly == *uninstall {
		fmt.Fprintln(stderr, "ferrybox setup: the full setup is not built yet. For now, use one of:")
		fmt.Fprintln(stderr, "  ferrybox setup --service-only        install and start the background service")
		fmt.Fprintln(stderr, "  ferrybox setup --uninstall-service   remove it")
		return exitUsage
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "ferrybox setup: %v\n", err)
		return exitError
	}

	ws, err := daemon.ResolveWorkspace(*wsFlag)
	if err != nil {
		return fail(err)
	}
	binary := *binFlag
	if binary == "" {
		if binary, err = currentBinary(); err != nil {
			return fail(err)
		}
	} else if binary, err = setup.StableBinary(binary, func(string) bool { return false }); err != nil {
		return fail(err)
	}
	if err := checkBinary(binary); err != nil {
		return fail(err)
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
		return exitOK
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
		fmt.Fprintf(stdout, "ferrybox %s is running (pid %d). Dashboard: http://%s\n", st.Version, st.PID, st.HTTPAddr)
	} else {
		fmt.Fprintf(stderr, "The service is loaded but the daemon is not answering yet (%v).\nSee %s and run: ferrybox doctor\n", err, svc.Spec.ServiceLogPath())
	}
	if serviceOS == "linux" {
		if on, err := setup.Linger(ctx, serviceRunner, svc.Spec.User); err == nil && !on {
			fmt.Fprintf(stdout, "Note: user services stop when %s logs out. On a server, keep it running with:\n  %s\n", svc.Spec.User, setup.LingerHint(svc.Spec.User))
		}
	}
	return exitOK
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
		binary, _ = os.Executable() // only used to tell whether the file is up to date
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
