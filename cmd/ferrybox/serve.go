package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/backup"
	"github.com/Phuzle/ferrybox/internal/apps/code"
	"github.com/Phuzle/ferrybox/internal/apps/github"
	"github.com/Phuzle/ferrybox/internal/apps/ops"
	"github.com/Phuzle/ferrybox/internal/apps/proxy"
	"github.com/Phuzle/ferrybox/internal/apps/templates"
	"github.com/Phuzle/ferrybox/internal/cli"
	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/dns"
	"github.com/Phuzle/ferrybox/internal/docker"
	keysagent "github.com/Phuzle/ferrybox/internal/keys/agent"
	"github.com/Phuzle/ferrybox/internal/keys/keysapi"
	"github.com/Phuzle/ferrybox/internal/keys/rotate"
	"github.com/Phuzle/ferrybox/internal/kube"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/selfupdate"
	"github.com/Phuzle/ferrybox/internal/serversetup"
	"github.com/Phuzle/ferrybox/internal/setup"
	"github.com/Phuzle/ferrybox/internal/sshm"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/drill"
	"github.com/Phuzle/ferrybox/internal/sync/pull"
	ui "github.com/Phuzle/ferrybox/web"
)

func runServe(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("serve", stderr)
	wsFlag := fs.String("workspace", "", "workspace folder (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	httpAddr := fs.String("http", "", "dashboard listen address, a loopback host:port (default: http_addr in config.json)")
	quiet := fs.Bool("quiet", false, "log only to the workspace's log file, not to stderr")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" serve: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	ws, err := daemon.ResolveWorkspace(*wsFlag)
	if err != nil {
		fmt.Fprintf(stderr, prog+" serve: %v\n", err)
		return exitError
	}
	if self, err := setup.Self(); err == nil {
		cli.Use(self, ws.Dir)
	}
	sshConfig := &sshm.Watcher{}
	askpass := &sshm.Askpass{}
	forwards := &sshm.Forwards{Askpass: askpass, AWS: aws.AWSPath, AWSEnv: aws.ToolEnv,
		SSMPluginPath: func() string { return aws.ToolPath(sshm.SSMPlugin) }}
	awsSessions := &aws.Sessions{OnSignIn: forwards.AWSSignedIn}
	syncSvc := &syncapi.Service{}
	pulls := &pull.Puller{Sync: syncSvc, Askpass: askpass, Version: version,
		SSHHost: func(name string) (string, bool) {
			c, _ := sshConfig.Config()
			if c == nil {
				return "", false
			}
			h, ok := c.Host(name, sshm.LocalUser())
			return h.HostName, ok
		}}
	syncSvc.Late, syncSvc.Pulled = pulls.LateJobs, pulls.HasJob
	// Test restores: a finished one goes into the timeline.
	tests := &drill.Tester{Sync: syncSvc, Checker: databaseChecker()}
	health := &sshm.HealthChecker{Watcher: sshConfig}
	// The kubeconfig's contexts (T-43): kubectl runs with aws on its PATH,
	// for EKS contexts. kubectl forwards ask it which AWS profile a
	// context needs, and the EKS clusters list which context is theirs.
	kubectlPath := func() string { return aws.ToolPath(sshm.Kubectl) }
	kubeSvc := &kube.Service{KubectlPath: kubectlPath, Env: aws.ToolEnv}
	forwards.Kubectl, forwards.KubeEnv = kubectlPath, aws.ToolEnv
	forwards.KubeContext = func(name string) (sshm.KubeInfo, bool) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		c, ok := kubeSvc.Lookup(ctx, name)
		return sshm.KubeInfo{Profile: c.Profile, Cluster: c.EKSCluster, Region: c.Region}, ok
	}
	awsDatabases := &aws.Databases{Kube: kubeSvc}
	// Deleting an SSO session switches off its tunnels, and the database
	// cache forgets its profiles; a revert switches the tunnels back on.
	awsConfig := &aws.Watcher{Tunnels: forwards, OnProfilesRemoved: awsDatabases.Forget}
	forwards.AWSProfileExists = func(profile string) bool {
		c, _ := awsConfig.Config()
		if c == nil {
			return true // not read yet: do not say it is missing
		}
		_, ok := c.Profile(profile)
		return ok
	}
	drops := &sshm.Drops{Watcher: sshConfig, Askpass: askpass}
	keysSvc := &keysapi.Service{Askpass: askpass}
	rotations := &rotate.Service{Askpass: askpass}
	setups := &serversetup.Service{Askpass: askpass}
	terminals := newTerminals()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, restart := context.WithCancelCause(ctx)
	defer restart(nil)
	var restarting atomic.Bool
	updater := newUpdater(func() {
		restarting.Store(true)
		restart(errRestartForUpdate)
	})
	// What runs in the background (GET /v1/activity), each part from its
	// own state.
	dockerPlaces := &docker.Places{Unlocked: terminals.Unlocked, Known: func(host string) bool {
		c, _ := sshConfig.Config()
		if c == nil {
			return true // not read yet: ssh itself will say
		}
		_, ok := c.Host(host, sshm.LocalUser())
		return ok
	}, With: docker.WithCompose}
	monitoring := newMonitor(sshConfig, askpass)
	activitySources := []activity.Source{awsConfig, forwards, health, drops, awsSessions, updater, syncSvc, rotations, setups, pulls, tests, dockerPlaces, monitoring}
	// What a restart into a new version waits for (selfupdate.Busy): the
	// finite jobs in Activity (sign-ins, login and profile checks, backup
	// pulls, restores, verifies and test restores; not forwards and tunnels, which the new daemon starts again), key jobs
	// and backup uploads and downloads, and what a Docker rule does now. Held prompts, terminals in the dashboard and a scrub only for so long.
	updater.Busy = []selfupdate.Busy{selfupdate.ActivityBusy(activitySources...), keysSvc, syncSvc, dockerPlaces}
	updater.Soft = []selfupdate.Busy{askpass, terminals, selfupdate.BusyFunc(syncSvc.Scrubbing)}

	opts := daemon.Options{Workspace: ws, HTTPAddr: *httpAddr, Version: version, Commit: commit,
		Services: []daemon.Service{&keysagent.Service{}, syncSvc, sshConfig, health,
			askpass, kubeSvc, forwards, awsConfig, awsSessions, awsDatabases},
		Dashboard: ui.App(), Update: updater.Status, ShortName: hasShortName}
	opts.Services = append(opts.Services, keysSvc, rotations, setups, terminals)
	opts.Services = append(opts.Services, &sshm.HostEditor{Monitored: monitoring.Monitors}, &sshm.TerminalOpener{Executable: sshExecutable})
	opts.Services = append(opts.Services, pulls) // after sync and askpass, which it uses
	opts.Services = append(opts.Services, tests) // after sync and pulls, whose backups go first
	opts.Services = append(opts.Services, drops)
	opts.Services = append(opts.Services, dockerPlaces) // after terminals, whose unlock it asks for, and the ssh settings
	opts.Services = append(opts.Services, monitoring)   // after askpass and the ssh settings
	opts.Services = append(opts.Services, updater)
	appsDaemon := &apps.Daemon{Unlocked: terminals.Unlocked}
	appsCode := code.New(appsDaemon, aws.LookTool) // Apps part 12: image logins and code; before the engine starts
	appsCode.Unlocked = terminals.Unlocked
	appsGitHub := github.New(appsDaemon) // Apps part 12: ferrybox's own GitHub App
	appsGitHub.Unlocked = terminals.Unlocked
	appsCode.UseApp(appsGitHub)
	opts.Services = append(opts.Services, appsGitHub) // before the engine: it hears how deployments end
	opts.Services = append(opts.Services, appsDaemon) // Apps: the record and its routes (parts add theirs after it)
	opts.Services = append(opts.Services, &proxy.Service{Apps: appsDaemon, Setup: setups, Unlocked: terminals.Unlocked, SSHHosts: func() []string {
		c, err := sshConfig.Config()
		if err != nil || c == nil {
			return nil
		}
		var names []string
		for _, h := range c.Hosts(sshm.LocalUser()) {
			names = append(names, h.Name)
		}
		return names
	}, Addresses: proxy.SSHAddresses(func(host string) (name, jump, command string) {
		c, err := sshConfig.Config()
		if err != nil || c == nil {
			return "", "", ""
		}
		for _, h := range c.Hosts(sshm.LocalUser()) {
			if h.Name == host {
				return h.HostName, h.ProxyJump, h.ProxyCommand
			}
		}
		return "", "", ""
	}, nil)}) // Apps part 5: Caddy, hosts and domains
	opts.Services = append(opts.Services, &dns.Service{Apps: appsDaemon, Unlocked: terminals.Unlocked}) // Apps part 11: DNS records
	opts.Services = append(opts.Services, &templates.Service{Apps: appsDaemon})
	opts.Services = append(opts.Services, appsCode)
	opts.Services = append(opts.Services, &ops.Service{Apps: appsDaemon, Unlocked: terminals.Unlocked, Terminals: terminals}) // Apps part 8: logs, variables, commands
	// Apps part 9: databases, their Sync jobs, restores, on the engine's
	// host login (part 4).
	appsBackup := &backup.Service{Apps: appsDaemon.Store, Pull: pulls, SyncStore: syncSvc.Store, Link: func(host string) (apps.HostLink, error) {
		if l := appsDaemon.HostLink(host); l != nil {
			return l, nil
		}
		return nil, errors.New("ferrybox can't reach hosts for apps yet")
	}}
	opts.Services = append(opts.Services, appsBackup)
	updater.Busy = append(updater.Busy, appsBackup) // an app restore holds a restart back
	opts.Services = append(opts.Services, &activity.Registry{Sources: activitySources})
	alerting := newAlerts(health, dockerPlaces, pulls)
	joinMonitoring(monitoring, alerting)
	opts.Services = append([]daemon.Service{alerting}, opts.Services...) // before those it hears from
	opts.Services = withNotifications(withHistory(opts.Services))
	if !*quiet {
		opts.Stderr = stderr
	}
	if err := daemon.Run(ctx, opts); err != nil {
		fmt.Fprintf(stderr, prog+" serve: %v\n", err)
		return exitError
	}
	if restarting.Load() {
		// launchd (KeepAlive, SuccessfulExit false) and systemd
		// (Restart=on-failure) start the new binary after a failing exit.
		fmt.Fprintln(stderr, prog+" serve: restarting into the new version")
		return selfupdate.ExitRestart
	}
	return exitOK
}

// hasShortName says whether fbx runs this ferrybox: one on the PATH, or next
// to it.
func hasShortName() bool {
	self, err := setup.Self()
	if err != nil {
		return false
	}
	l, err := setup.PlanShortLink(self, exec.LookPath)
	return err == nil && l.Done
}

// errRestartForUpdate is the daemon's stop reason when it restarts into a
// new binary.
var errRestartForUpdate = errors.New("restarting into the new version")

// newUpdater is the self-update service: on for the installed ferrybox only
// (a release build in its own namespace), restarting itself only when it
// runs as its own launchd agent or systemd unit. restart stops the daemon.
func newUpdater(restart func()) *selfupdate.Updater {
	return &selfupdate.Updater{
		Version: version,
		Enabled: ns.Name() == ns.Release && ns.Default() == ns.Release,
		Managed: selfupdate.ServiceManaged(runtime.GOOS, os.Getenv, os.ReadFile),
		Argv0:   os.Args[0],
		Restart: restart,
	}
}
