package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/setup"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// Seams for tests: nothing is executed or opened in tests.
var (
	// sshExec replaces this process with ssh (so ssh owns the terminal and
	// signals, exactly as when run by hand).
	sshExec = func(path string, argv, env []string) error { return syscall.Exec(path, argv, env) }
	// sshLaunch runs a terminal app's launcher (osascript or open).
	sshLaunch = func(argv []string) error {
		out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
		if err != nil && len(out) > 0 {
			return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
		}
		return err
	}
	sshExecutable = setup.Self // the real binary, never an fbx link
	sshHome       = os.UserHomeDir
)

func runSSH(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("ssh", stderr)
	workspace := fs.String("workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	keyRef := fs.String("key", "", "log in with this ferrybox `key` (by name, ID or fingerprint), through the ferrybox agent: it is offered first and no other agent key is; IdentityFile lines of your ssh config for the host still follow it")
	keepAlive := fs.Bool("keepalive", false, "send a keep-alive every 60s, give up after 3 missed (for this connection)")
	plain := fs.Bool("plain", false, "skip the host's container and login commands: just ssh")
	tty := fs.Bool("t", false, "give the command a terminal, as ssh -t (for an interactive command)")
	open := fs.Bool("open", false, "open in a new window of your terminal app (the \"terminal\" setting in config.json)")
	in := fs.String("in", "", "open in a new window of this terminal `app`: "+terminalNames())
	printOnly := fs.Bool("print", false, "print the ssh command instead of running it")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" ssh [flags] host [--] [command...]")
		fmt.Fprintln(stderr, "Connects with the system ssh, your config and keys, like plain ssh. On top, a host's")
		fmt.Fprintln(stderr, "container (docker exec after login) and login commands and variables apply")
		fmt.Fprintln(stderr, "("+prog+" hosts edit -container, "+prog+" hosts login).")
		fs.PrintDefaults()
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	pos := fs.Args()
	if len(pos) == 0 {
		fs.Usage()
		return exitUsage
	}
	host, command := pos[0], pos[1:]
	if len(command) > 0 && command[0] == "--" {
		command = command[1:]
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, prog+" ssh: %v\n", err)
		return exitError
	}
	ws, err := daemon.ResolveWorkspace(*workspace)
	if err != nil {
		return fail(err)
	}
	if err := migrateLegacyKeyRefs(context.Background(), ws, stderr); err != nil {
		fmt.Fprintf(stderr, prog+": moving key files: %v\n", err)
	}

	if *open || *in != "" {
		// Open a terminal app that runs this same command there, without -open.
		var argv []string
		exe, err := sshExecutable()
		if err != nil {
			return fail(err)
		}
		// The new window's shell may not have $FERRYBOX_NAMESPACE: pass it
		// on when it is not the binary's own default.
		if ns.Overridden() {
			argv = append(argv, "/usr/bin/env", ns.Env+"="+ns.Name())
		}
		argv = append(argv, exe, "ssh")
		// The new window's shell may not have $FERRYBOX_WORKSPACE: name the
		// workspace unless it is the default one.
		if *workspace != "" || os.Getenv(daemon.WorkspaceEnv) != "" {
			argv = append(argv, "-workspace", ws.Dir)
		}
		if *keyRef != "" {
			argv = append(argv, "-key", *keyRef)
		}
		if *keepAlive {
			argv = append(argv, "-keepalive")
		}
		if *plain {
			argv = append(argv, "-plain")
		}
		if *tty {
			argv = append(argv, "-t")
		}
		argv = append(argv, "--", host)
		if len(command) > 0 {
			argv = append(append(argv, "--"), command...)
		}
		return openInTerminal(ws, *in, host, argv, stdout, stderr)
	}

	ctx := context.Background()
	conn := sshm.Connect{Host: host, Command: command, TTY: *tty}
	if *keyRef != "" {
		opts, err := keyIdentity(ctx, ws, *keyRef, true)
		if err != nil {
			return fail(err)
		}
		conn.Options = append(conn.Options, opts...)
		if _, err := os.Stat(ws.AgentSocketPath()); err != nil {
			fmt.Fprintf(stderr, prog+" ssh: the ferrybox agent is not running (%s); start it with: "+prog+" serve\n", ws.AgentSocketPath())
		}
	}
	if *keepAlive {
		conn.Options = append(conn.Options, sshm.KeepAliveOptions...)
	}
	if !*plain {
		if err := loadExtras(ctx, ws, &conn); err != nil {
			return fail(err)
		}
	}
	sshArgs, err := conn.SSHArgs()
	if err != nil {
		return fail(err)
	}
	argv := append([]string{"ssh"}, sshArgs...)
	if *printOnly {
		quoted := make([]string, len(argv))
		for i, a := range argv {
			quoted[i] = sshm.ShellQuote(a)
		}
		fmt.Fprintln(stdout, strings.Join(quoted, " "))
		return exitOK
	}
	path, err := exec.LookPath("ssh")
	if err != nil {
		return fail(err)
	}
	if err := sshExec(path, argv, os.Environ()); err != nil {
		return fail(err)
	}
	return exitOK
}

func terminalNames() string {
	names := make([]string, len(sshm.Terminals))
	for i, t := range sshm.Terminals {
		names[i] = string(t)
	}
	return strings.Join(names, ", ")
}

// openInTerminal opens argv in a new window of app ("" : the "terminal"
// setting in config.json).
func openInTerminal(ws daemon.Workspace, app, host string, argv []string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, prog+" ssh: %v\n", err)
		return exitError
	}
	if app == "" {
		// Read the setting without making a config.json if there is none.
		if _, err := os.Stat(ws.ConfigPath()); err == nil {
			cfg, err := daemon.LoadConfig(ws.ConfigPath())
			if err != nil {
				return fail(err)
			}
			app = cfg.Terminal
		}
	}
	t, err := sshm.ParseTerminal(app)
	if err != nil {
		return fail(err)
	}
	if t == sshm.PrintOnly {
		line, err := sshm.CommandLine(argv)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, line)
		return exitOK
	}
	home, err := sshHome()
	if err != nil {
		return fail(err)
	}
	l, err := sshm.OpenIn(t, argv, home, host)
	if err != nil {
		return fail(err)
	}
	if err := sshm.WriteLaunchFile(l); err != nil {
		return fail(err)
	}
	if err := sshLaunch(l.Argv); err != nil {
		return fail(fmt.Errorf("opening %s: %w", t, err))
	}
	return exitOK
}

// openWorkspaceDB opens the workspace's metadata database; nil (and no
// error) if there is none yet.
func openWorkspaceDB(ctx context.Context, ws daemon.Workspace) (*db.DB, error) {
	if _, err := os.Stat(filepath.Join(ws.Dir, db.FileName)); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return db.Open(ctx, ws.Dir)
}

// loadExtras fills in conn's container and login from the workspace's
// metadata for the host alias conn.Host.
func loadExtras(ctx context.Context, ws daemon.Workspace, conn *sshm.Connect) error {
	d, err := openWorkspaceDB(ctx, ws)
	if err != nil || d == nil {
		return err
	}
	defer d.Close()
	m, err := sshm.NewMetaStore(d.DB).Get(ctx, conn.Host)
	if err != nil {
		return err
	}
	conn.Container = m.Container
	conn.Login, err = sshm.NewLoginStore(d.DB).For(ctx, conn.Host, m.Group)
	return err
}

// keyIdentity returns the options that make ssh log in with ferrybox key
// ref: IdentityFile (the key's .pub in ~/.ssh/ferrybox/pubkeys, or a
// security key's handle), IdentitiesOnly yes and, with withAgent, the
// IdentityAgent line for the workspace's agent. See IdentityOptions for
// what they do not rule out.
func keyIdentity(ctx context.Context, ws daemon.Workspace, ref string, withAgent bool) ([]sshm.Option, error) {
	d, err := openWorkspaceDB(ctx, ws)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, fmt.Errorf("no keys in %s yet ("+prog+" keys new)", ws.Dir)
	}
	defer d.Close()
	k, err := (&keys.Manager{Repo: keys.NewSQLRepo(d.DB)}).Resolve(ref)
	if err != nil {
		return nil, err
	}
	home, err := sshHome()
	if err != nil {
		return nil, err
	}
	file, err := keys.IdentityFile(home, k)
	if err != nil {
		return nil, err
	}
	sock := ""
	if k.Location != keys.OnSecurityKey {
		if !withAgent {
			return nil, fmt.Errorf("key %s is used through the ferrybox agent; leave -agent on", k.Name)
		}
		sock = ws.AgentSocketPath()
	}
	return sshm.IdentityOptions(file, sock)
}
