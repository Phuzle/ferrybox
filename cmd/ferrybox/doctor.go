package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/fsperm"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/setup"
)

// A doctor check reports one line: ok, warn (works, but look) or fail.
type checkResult struct {
	level string // "ok", "warn", "fail"
	what  string
	fix   string // what to run or do; empty when nothing
}

func runDoctor(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("doctor", stderr)
	wsFlag := fs.String("workspace", "", "workspace folder (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" doctor: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	ws, err := daemon.ResolveWorkspace(*wsFlag)
	if err != nil {
		fmt.Fprintf(stderr, prog+" doctor: %v\n", err)
		return exitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var results []checkResult
	add := func(level, what, fix string) { results = append(results, checkResult{level, what, fix}) }

	// Namespace: which ferrybox this is.
	switch name := ns.Name(); {
	case ns.DevAsRelease():
		add("warn", "namespace "+name+": a development build running as the installed ferrybox ($"+ns.Env+"="+name+")", "unset "+ns.Env)
	case name == ns.Release:
		add("ok", "namespace "+name, "")
	default:
		add("ok", "namespace "+name+" ("+namespaceSummary()+")", "")
	}

	// Workspace and secrets folder. Doctor only reads: it creates and
	// changes nothing.
	for _, dir := range []struct{ what, path string }{{"workspace", ws.Dir}, {"secrets folder", filepath.Join(ws.Dir, "secrets")}} {
		err := fsperm.Check(dir.path)
		switch {
		case errors.Is(err, os.ErrNotExist) && dir.what == "workspace":
			add("fail", "workspace "+ws.Dir+" does not exist", prog+" setup --service-only")
		case errors.Is(err, os.ErrNotExist):
			// no file-backed secrets yet
		case errors.Is(err, fsperm.ErrOpen):
			add("warn", err.Error(), "chmod 700 "+dir.path+" (ferrybox does it when it next opens the folder)")
		case err != nil:
			add("fail", dir.what+": "+err.Error(), "")
		default:
			add("ok", dir.what+" "+dir.path, "")
		}
	}
	if _, err := os.Stat(ws.ConfigPath()); err == nil {
		if _, err := daemon.LoadConfig(ws.ConfigPath()); err != nil {
			add("fail", err.Error(), "fix "+ws.ConfigPath())
		} else {
			add("ok", "config "+ws.ConfigPath(), "")
		}
	}

	// Secret store. Described, not opened: opening the file store would
	// create its folder.
	switch backend := os.Getenv(keys.SecretStoreEnv); {
	case (backend == "" || backend == "keychain") && store.KeychainBuilt():
		if err := store.CheckHome(); err != nil {
			add("fail", err.Error(), "")
		} else {
			add("ok", "secret store: macOS Keychain", "")
		}
	case backend == "keychain":
		add("fail", "secret store: "+keys.SecretStoreEnv+"=keychain, but this build has no Keychain", "install a release build of ferrybox")
	case backend == "" && runtime.GOOS == "darwin":
		add("fail", store.ErrNoKeychain.Error(), "")
	case backend == "" || backend == "file":
		add("warn", "secret store: unencrypted files in "+filepath.Join(ws.Dir, "secrets")+" (0600, only you can read them)", "")
	default:
		add("fail", fmt.Sprintf("secret store: %s=%q is not keychain or file", keys.SecretStoreEnv, backend), "")
	}

	// Daemon.
	running := false
	if st, err := api.NewSocketClient(ws.SocketPath()).Status(ctx); err == nil {
		running = true
		add("ok", fmt.Sprintf("daemon %s running (pid %d), dashboard http://%s", st.Version, st.PID, st.HTTPAddr), "")
	} else if errors.Is(err, api.ErrNotRunning) {
		add("fail", "daemon is not running", prog+" setup --service-only")
	} else {
		add("fail", "daemon: "+err.Error(), "see "+ws.LogPath())
	}

	// SSH config: does plain ssh see ferrybox's hosts?
	if c, err := loadSSH(); err != nil {
		add("fail", "ssh config: "+err.Error(), "fix the line it names")
	} else {
		st := c.Link()
		hasHosts := c.Ferrybox != nil && len(c.Ferrybox.Entries) > 0
		switch {
		case st.Problem != "":
			add("warn", "ssh config: "+st.Problem, "")
		case st.Linked:
			add("ok", fmt.Sprintf("ssh config: %s:%d Includes ferrybox's hosts", st.File, st.Line), "")
		case hasHosts:
			add("warn", "ssh config: "+c.Paths.UserConfig()+" does not Include ferrybox's hosts, so plain ssh does not see them", prog+" hosts link")
		default:
			add("ok", "ssh config: ferrybox has no hosts yet ("+prog+" hosts link adds the Include line when you want it)", "")
		}
	}

	// AWS tools and ~/.aws/config.
	awsDoctor(ctx, add)

	// Service.
	svc, err := serviceState(ctx, ws)
	switch {
	case err != nil:
		add("warn", "service: "+err.Error(), "")
	case svc == nil:
		add("warn", "no background service on this OS; run "+prog+" serve yourself", "")
	case !svc.Installed || !svc.Loaded:
		level := "fail"
		if running {
			level = "warn" // running by hand is fine, but it won't survive a reboot
		}
		add(level, fmt.Sprintf("%s service %s: %s", svc.Manager, svc.Name, svc.Summary()), prog+" setup --service-only")
	case !svc.Running:
		add("fail", fmt.Sprintf("%s service %s: %s", svc.Manager, svc.Name, svc.Summary()), "see "+ws.LogPath()+" and "+ws.Dir+"/logs/service.log")
	case !svc.UpToDate:
		add("warn", fmt.Sprintf("%s service %s runs a different binary or workspace than this ferrybox", svc.Manager, svc.Name), prog+" setup --service-only")
	default:
		add("ok", fmt.Sprintf("%s service %s: %s", svc.Manager, svc.Name, svc.Summary()), "")
	}
	if svc != nil && svc.Installed && serviceOS == "linux" {
		if u := os.Getenv("USER"); u != "" {
			if on, err := setup.Linger(ctx, serviceRunner, u); err == nil && !on {
				add("warn", "user services stop when "+u+" logs out", setup.LingerHint(u))
			}
		}
	}

	failed := false
	for _, r := range results {
		fmt.Fprintf(stdout, "%-4s  %s\n", r.level, r.what)
		if r.fix != "" {
			fmt.Fprintf(stdout, "      → %s\n", r.fix)
		}
		failed = failed || r.level == "fail"
	}
	if failed {
		return exitError
	}
	return exitOK
}
