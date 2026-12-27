// Command ferrybox is the ferrybox daemon and CLI: keys, SSH hosts and backups
// on your own machine.
//
// Each subcommand parses its own flags with the standard library flag package.
// Most are stubs until their milestone lands; see the plan on the HQ board.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/Phuzle/ferrybox/internal/cli"
	"github.com/Phuzle/ferrybox/internal/notify/notifier"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/setup"
	"github.com/Phuzle/ferrybox/internal/sync/drill/sqlitecheck"
)

// Set at release time with -ldflags "-X main.version=... -X main.commit=... -X main.date=...".
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// exit codes
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

type command struct {
	name    string
	summary string
	run     func(args []string, stdout, stderr io.Writer) int
}

// commands lists the subcommands in the order help shows them.
var commands = []command{
	{"serve", "run the daemon in the foreground", runServe},
	{"setup", "set up the workspace, service and local HTTPS", runSetup},
	{"status", "show what the daemon is doing", runStatus},
	{"doctor", "check this machine and explain what is wrong", runDoctor},
	{"keys", "generate, import, list and install SSH keys", runKeys},
	{"agent", "print the lines that point ssh at the ferrybox agent", runAgent},
	{"forwards", "save port forwards that run in the background", runForwards},
	{"apps", "all apps that have backups here; add one that sends its own, and get its token", runApps},
	{"sync", "fetch backups from your servers over ssh: connections, apps, jobs and runs", runSync},
	{"approve", "set up a backup that was filled in in the dashboard", runApprove},
	{"snapshots", "list, show, compare and verify backups, and set how long they are kept", runSnapshots},
	{"restore", "restore a backup into a folder or a tar stream", runRestore},
	{"setup-server", "turn a new server into a ready one: a user, firewall, safer SSH, addons", runSetupServer},
	{"plugins", "list and show the steps that setup-server can run", runPlugins},
	{"ssh", "connect to a host: like ssh, plus containers, login commands and terminal apps", runSSH},
	{"hosts", "list and edit SSH hosts", runHosts},
	{"knownhosts", "list, check and remove known_hosts entries", runKnownHosts},
	{"aws", "AWS profiles and tools: ~/.aws/config, aws, session-manager-plugin, kubectl", runAWS},
	{"kube", "kubeconfig contexts: list them with health, switch the current one", runKube},
	{"docker", "how Docker is, and its containers: usage, logs, start, stop, run", runDocker},
	{"alerts", "what is wrong with servers, hosts, Docker and backups, and who is told", runAlerts},
	{"drop", "copy files to a host's drop folder", runDrop},
	{"prompts", "answer the password and host key questions held by the daemon", runPrompts},
	{"activity", "list and manage what the daemon is doing in the background", runActivity},
	{"timeline", "show what happened: backups, tunnels, hosts, sign-ins, keys and changes", runTimeline},
	{"password", "set the dashboard password", runPassword},
	{"upgrade", "check for a newer ferrybox and upgrade a Homebrew install", runUpgrade},
	{"version", "print the version", runVersion},
	// run is set in completion.go's init: the completion script is built
	// from this table, and Go refuses an initializer that refers to itself.
	{"completion", "print a shell completion script: bash, zsh or fish", nil},
}

// oldNames are the names commands had before. They go on working, but help
// and completion do not list them.
var oldNames = map[string]string{"tenants": "apps"}

// findCommand is the command called name, by its name now or before.
func findCommand(name string) (command, bool) {
	if now, ok := oldNames[name]; ok {
		name = now
	}
	for _, c := range commands {
		if c.name == name {
			return c, true
		}
	}
	return command{}, false
}

// prog is the name usage, help and errors call the CLI by: the name it was
// run as, fbx or ferrybox. Anything that runs ferrybox itself (service units,
// askpass, terminal windows) uses setup.Self, the real binary, instead.
var prog = "ferrybox"

// progName is the name to show for a binary run as arg0.
func progName(arg0 string) string {
	base := strings.TrimSuffix(filepath.Base(arg0), ".exe")
	if base == setup.ShortName {
		return setup.ShortName
	}
	return "ferrybox"
}

func main() {
	if exe, err := os.Executable(); err == nil && notifier.InBundle(exe) {
		// The copy of ferrybox in the macOS notifier app: the daemon posts
		// through it, and macOS starts it, without arguments, for a click.
		os.Exit(notifier.Main(os.Args[1:], os.Stdin, os.Stderr))
	}
	if len(os.Args) == 2 && os.Args[1] == sqlitecheck.Command {
		// The daemon started ferrybox to open one database of a backup.
		os.Exit(sqlitecheck.Main(os.Stdin, os.Stdout))
	}
	prog = progName(os.Args[0])
	if err := ns.Check(); err != nil {
		fmt.Fprintln(os.Stderr, prog+": "+err.Error())
		os.Exit(exitUsage)
	}
	if askpassCall(os.Args[1:]) {
		// ssh started ferrybox as SSH_ASKPASS for an ssh the daemon runs.
		os.Exit(runAskpass(os.Args[1:], os.Stdout, os.Stderr))
	}
	if self, err := setup.Self(); err == nil {
		cli.Use(self, "")
	}
	if w := ns.Warning(); w != "" {
		fmt.Fprint(os.Stderr, w)
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// askpassCall reports whether this is ssh calling its askpass helper: the
// environment says so and the one argument is a prompt, not a command (a
// ferrybox command run under such an ssh, e.g. as ProxyCommand, still runs).
func askpassCall(args []string) bool {
	if !askpassMode() || len(args) != 1 {
		return false
	}
	_, ok := findCommand(args[0])
	return !ok
}

// run dispatches args (without the program name) to a subcommand and returns
// the process exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return exitUsage
	}
	name := args[0]
	switch name {
	case "help", "-h", "-help", "--help":
		usage(stdout)
		return exitOK
	case "-v", "-version", "--version":
		return runVersion(nil, stdout, stderr)
	case completeCommand:
		// Hidden: the completion scripts ask it for host, key and other names.
		return runComplete(args[1:], stdout, stderr)
	}
	if c, ok := findCommand(name); ok {
		return c.run(args[1:], stdout, stderr)
	}
	fmt.Fprintf(stderr, prog+": unknown command %q\n\n", name)
	usage(stderr)
	return exitUsage
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "Usage: "+prog+" <command> [flags]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	writeCommands(w, commands)
	fmt.Fprintln(w)
	fmt.Fprintln(w, `Run "`+prog+` <command> -h" for a command's flags.`)
}

// writeCommands lists cmds for help, one per line, with every summary in the
// same column however long the longest name is.
func writeCommands(w io.Writer, cmds []command) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, c := range cmds {
		fmt.Fprintf(tw, "  %s\t%s\n", c.name, c.summary)
	}
	tw.Flush()
}

// flagSetHook, when set, sees every flag set newFlagSet makes. The
// completion script uses it to read each command's flags (completion.go).
var flagSetHook func(*flag.FlagSet)

// newFlagSet returns a flag set for a subcommand that writes its output to
// stderr and returns errors instead of exiting.
func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(prog+" "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	dockerOnFlag(fs, name)
	if flagSetHook != nil {
		flagSetHook(fs)
	}
	return fs
}

// parse parses args and maps the result to an exit code; ok is false when the
// caller should return code straight away (help asked for, or bad flags).
func parse(fs *flag.FlagSet, args []string) (code int, ok bool) {
	err := fs.Parse(args)
	switch {
	case err == nil:
		return exitOK, true
	case errors.Is(err, flag.ErrHelp):
		return exitOK, false
	default:
		return exitUsage, false
	}
}

// stub returns a subcommand that accepts -h and otherwise reports that it is
// not built yet.
func stub(name string) func([]string, io.Writer, io.Writer) int {
	return func(args []string, stdout, stderr io.Writer) int {
		fs := newFlagSet(name, stderr)
		if code, ok := parse(fs, args); !ok {
			return code
		}
		fmt.Fprintf(stderr, prog+" %s: not implemented yet\n", name)
		return exitError
	}
}

func runVersion(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("version", stderr)
	short := fs.Bool("short", false, "print only the version number")
	namespace := fs.Bool("namespace", false, "print only the namespace (ferrybox, or ferrybox-dev for a development build)")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" version: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	switch {
	case *short && *namespace:
		fmt.Fprintln(stderr, prog+" version: -short and -namespace do not go together")
		return exitUsage
	case *short:
		fmt.Fprintln(stdout, version)
		return exitOK
	case *namespace:
		fmt.Fprintln(stdout, ns.Name())
		return exitOK
	}
	fmt.Fprintf(stdout, "ferrybox %s (commit %s, built %s)\n", version, commit, date)
	fmt.Fprintf(stdout, "namespace %s\n", ns.Name())
	return exitOK
}
