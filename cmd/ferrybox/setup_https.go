package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os/exec"
	"strconv"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/setup"
)

// Seams for tests, so none runs the real alm.
var (
	almLookPath              = func() (string, error) { return exec.LookPath("alm") }
	almRunner   setup.Runner = setup.ExecRunner{}
)

// httpsHost is the dashboard's local name: ferrybox.localhost, or
// ferrybox-dev.localhost for a development build.
func httpsHost() string { return ns.Name() + ".localhost" }

// almPort is the port alm proxy must reach the dashboard on. alm connects
// to 127.0.0.1, so http_addr must listen there.
func almPort(cfg daemon.Config) (int, error) {
	host, p, err := net.SplitHostPort(cfg.HTTPAddr)
	if err != nil {
		return 0, err
	}
	port, err := strconv.Atoi(p)
	if err != nil || port < 1 || (host != "127.0.0.1" && host != "localhost") {
		return 0, fmt.Errorf("alm proxy reaches 127.0.0.1 and a fixed port only, and http_addr in config.json is %s", cfg.HTTPAddr)
	}
	return port, nil
}

// readConfig is ws's config, or the defaults when it has none yet. It
// creates nothing.
func readConfig(ws daemon.Workspace) (daemon.Config, error) {
	return daemon.ReadConfig(ws.ConfigPath())
}

// almNotice is what the user agrees to.
func almNotice(w io.Writer, alm setup.Alm, port int) {
	fmt.Fprintf(w, "ferrybox can serve the dashboard at https://%s through alm proxy, next to http://127.0.0.1:%d.\n", httpsHost(), port)
	fmt.Fprintf(w, "It reads alm's links (an existing link of that name is left alone), then runs:\n  %s\n", alm.LinkStep(port, httpsHost()))
	fmt.Fprintln(w, "Then it restarts the background service, if that runs: open tunnels close for a moment and reconnect, and a backup in progress stops.")
	fmt.Fprintln(w, "The first time you use alm proxy, alm makes its own certificate authority and asks for your password to trust it.")
	fmt.Fprintf(w, "Undo it at any time with: %s setup --remove-https\n", prog)
}

// httpsHowTo says how to get HTTPS without alm installed.
func httpsHowTo(w io.Writer) {
	fmt.Fprintf(w, "alm is not installed, so https://%s is not set up. Either:\n", httpsHost())
	fmt.Fprintf(w, "  - install alm (https://github.com/shivamdevs/alm) and run: %s setup --https\n", prog)
	fmt.Fprintf(w, "  - or use a local HTTPS proxy of your own: have it keep the Host and set X-Forwarded-Proto: https itself,\n")
	fmt.Fprintf(w, "    put \"dashboard_url\": \"https://%s\" in config.json, and restart ferrybox\n", httpsHost())
}

// linkHTTPS makes the alm link, then writes dashboard_url to the config.
// The user has agreed. If the config cannot be written, a link it made goes
// again.
func linkHTTPS(ctx context.Context, ws daemon.Workspace, alm setup.Alm, port int, stdout io.Writer) error {
	u, made, err := alm.Link(ctx, port, httpsHost())
	if errors.Is(err, setup.ErrLinkTaken) {
		return fmt.Errorf("%w. Nothing was changed. If you don't need that link, remove it with: alm proxy rm %s", err, httpsHost())
	}
	if err == nil {
		err = ws.EditConfig(func(c *daemon.Config) { c.DashboardURL = u })
	}
	if err != nil {
		if made {
			if _, uerr := alm.Unlink(ctx, port, httpsHost()); uerr != nil {
				err = fmt.Errorf("%w (and removing the link again failed: %v)", err, uerr)
			}
		}
		return err
	}
	if made {
		fmt.Fprintf(stdout, "Linked %s to 127.0.0.1:%d with alm proxy.\n", u, port)
	} else {
		fmt.Fprintf(stdout, "alm proxy already links %s to 127.0.0.1:%d.\n", u, port)
	}
	return nil
}

// offerHTTPS is plain setup's HTTPS step, before the service (re)starts: it
// asks on a terminal when alm is installed, and otherwise says how. It is
// quiet once dashboard_url is set.
func offerHTTPS(ctx context.Context, ws daemon.Workspace, dryRun bool, stdout, stderr io.Writer) error {
	cfg, err := readConfig(ws)
	if err != nil || cfg.DashboardURL != "" {
		return nil // a broken config is the daemon's to report
	}
	path, err := almLookPath()
	if err != nil {
		if !dryRun {
			fmt.Fprintf(stdout, "Tip: %s setup --https says how to serve the dashboard at https://%s.\n", prog, httpsHost())
		}
		return nil
	}
	port, err := almPort(cfg)
	if err != nil {
		return nil
	}
	alm := setup.Alm{Path: path, Run: almRunner}
	switch {
	case dryRun:
		fmt.Fprintf(stdout, "Would ask whether to serve the dashboard at https://%s too, with:\n  %s\n", httpsHost(), alm.LinkStep(port, httpsHost()))
		return nil
	case !stdinIsTTY():
		fmt.Fprintf(stdout, "Tip: %s setup --https serves the dashboard at https://%s through alm proxy.\n", prog, httpsHost())
		return nil
	}
	almNotice(stdout, alm, port)
	if !confirm(stderr, "Set it up?") {
		fmt.Fprintf(stdout, "Skipped. You can do it later with: %s setup --https\n", prog)
		return nil
	}
	return linkHTTPS(ctx, ws, alm, port, stdout)
}

// setupHTTPS is setup --https.
func setupHTTPS(ws daemon.Workspace, yes, dryRun bool, stdout, stderr io.Writer) int {
	ctx := context.Background()
	fail := func(err error) int {
		fmt.Fprintf(stderr, prog+" setup: %v\n", err)
		return exitError
	}
	path, err := almLookPath()
	if err != nil {
		httpsHowTo(stderr)
		return exitError
	}
	cfg, err := readConfig(ws)
	if err != nil {
		return fail(err)
	}
	port, err := almPort(cfg)
	if err != nil {
		return fail(err)
	}
	alm := setup.Alm{Path: path, Run: almRunner}
	almNotice(stdout, alm, port)
	if dryRun {
		fmt.Fprintf(stdout, "Would set dashboard_url in %s to https://%s and restart the background service.\n", ws.ConfigPath(), httpsHost())
		return exitOK
	}
	if !yes && !confirm(stderr, "Set it up?") {
		fmt.Fprintln(stdout, "Nothing was changed.")
		return exitError
	}
	if err := linkHTTPS(ctx, ws, alm, port, stdout); err != nil {
		return fail(err)
	}
	return reloadDaemon(ctx, ws, stdout, stderr)
}

// removeHTTPS is setup --remove-https: it removes the alm link setup made
// and dashboard_url. A link of that name to anything else stays.
func removeHTTPS(ws daemon.Workspace, dryRun bool, stdout, stderr io.Writer) int {
	ctx := context.Background()
	fail := func(err error) int {
		fmt.Fprintf(stderr, prog+" setup: %v\n", err)
		return exitError
	}
	cfg, err := readConfig(ws)
	if err != nil {
		return fail(err)
	}
	host := httpsHost()
	path, lookErr := almLookPath()
	port, portErr := almPort(cfg)
	alm := setup.Alm{Path: path, Run: almRunner}
	if dryRun {
		if lookErr == nil && portErr == nil {
			fmt.Fprintf(stdout, "Would run, if that link is ferrybox's:\n  %s\n", alm.UnlinkStep(host))
		}
		fmt.Fprintf(stdout, "Would remove dashboard_url from %s and restart the background service.\n", ws.ConfigPath())
		return exitOK
	}
	// The link first: if alm fails, running this again tries again.
	switch {
	case lookErr != nil:
		fmt.Fprintf(stdout, "alm is not installed, so there is no link to remove.\n")
	case portErr != nil:
		fmt.Fprintf(stderr, "Leaving alm's links alone: %v. To remove one: alm proxy rm %s\n", portErr, host)
	default:
		removed, err := alm.Unlink(ctx, port, host)
		switch {
		case errors.Is(err, setup.ErrLinkTaken):
			fmt.Fprintf(stderr, "Left the link alone: %v (ferrybox's dashboard is on port %d). To remove it: alm proxy rm %s\n", err, port, host)
		case err != nil:
			return fail(err)
		case removed:
			fmt.Fprintf(stdout, "Removed the alm proxy link %s.\n", host)
		default:
			fmt.Fprintf(stdout, "alm proxy has no link named %s.\n", host)
		}
	}
	if cfg.DashboardURL == "" {
		fmt.Fprintf(stdout, "The dashboard is at http://%s.\n", cfg.HTTPAddr)
		return exitOK
	}
	if err := ws.EditConfig(func(c *daemon.Config) { c.DashboardURL = "" }); err != nil {
		return fail(err)
	}
	return reloadDaemon(ctx, ws, stdout, stderr)
}

// reloadDaemon restarts ws's background service so it reads config.json
// again, and says where the dashboard is. A daemon the user started by hand
// is theirs to restart.
func reloadDaemon(ctx context.Context, ws daemon.Workspace, stdout, stderr io.Writer) int {
	cfg, err := readConfig(ws)
	if err != nil {
		fmt.Fprintf(stderr, prog+" setup: %v\n", err)
		return exitError
	}
	where := dashboardAt(cfg.DashboardURL, cfg.HTTPAddr)
	if binary, err := setup.Self(); err == nil {
		// The binary only matters for writing a service file, not here.
		if svc, err := newService(ws, binary); err == nil {
			if st, err := svc.Status(ctx); err == nil && st.Installed && st.Loaded && st.Workspace == ws.Dir {
				if err := svc.Restart(ctx); err != nil {
					fmt.Fprintf(stderr, prog+" setup: %v\n", err)
					return exitError
				}
				fmt.Fprintf(stdout, "Restarted the %s service %s. Dashboard: %s\n", svc.Manager(), svc.Name(), where)
				return exitOK
			}
		}
	}
	if _, err := api.NewSocketClient(ws.SocketPath()).Status(ctx); err == nil {
		fmt.Fprintf(stdout, "Restart %s serve for this to take effect. Dashboard then: %s\n", prog, where)
	} else {
		fmt.Fprintf(stdout, "Dashboard, once ferrybox runs: %s\n", where)
	}
	return exitOK
}

// dashboardAt is where to open the dashboard, for people: the HTTPS address
// when there is one, and the plain one that always works.
func dashboardAt(dashboardURL, httpAddr string) string {
	plain := "http://" + httpAddr
	if u, err := url.Parse(dashboardURL); err != nil || u.Scheme != "https" {
		return plain
	}
	return dashboardURL + " (also " + plain + ")"
}
