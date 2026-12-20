package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/daemon"
	keysagent "github.com/Phuzle/ferrybox/internal/keys/agent"
	"github.com/Phuzle/ferrybox/internal/keys/keysapi"
	"github.com/Phuzle/ferrybox/internal/sshm"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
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
	sshConfig := &sshm.Watcher{}
	askpass := &sshm.Askpass{}
	forwards := &sshm.Forwards{Askpass: askpass, AWS: aws.AWSPath, AWSEnv: aws.ToolEnv,
		SSMPluginPath: func() string { return aws.ToolPath(sshm.SSMPlugin) }}
	awsSessions := &aws.Sessions{OnSignIn: forwards.AWSSignedIn}
	awsDatabases := &aws.Databases{}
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
	health := &sshm.HealthChecker{Watcher: sshConfig}
	opts := daemon.Options{Workspace: ws, HTTPAddr: *httpAddr, Version: version, Commit: commit,
		Services: []daemon.Service{&keysagent.Service{}, &syncapi.Service{}, sshConfig, health,
			askpass, forwards, awsConfig, awsSessions, awsDatabases},
		Dashboard: ui.App()}
	opts.Services = append(opts.Services, &keysapi.Service{Askpass: askpass})
	opts.Services = append(opts.Services, &sshm.HostEditor{})
	// What runs in the background (GET /v1/activity), each part from its
	// own state.
	opts.Services = append(opts.Services, &activity.Registry{Sources: []activity.Source{awsConfig, forwards, health, awsSessions}})
	opts.Services = withNotifications(opts.Services)
	if !*quiet {
		opts.Stderr = stderr
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := daemon.Run(ctx, opts); err != nil {
		fmt.Fprintf(stderr, prog+" serve: %v\n", err)
		return exitError
	}
	return exitOK
}
