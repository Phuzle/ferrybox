package main

import (
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
)

// runAgent prints how to point ssh at the ferrybox agent, which `ferrybox
// serve` runs on <workspace>/agent.sock.
func runAgent(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("agent", stderr)
	wsFlag := fs.String("workspace", "", "workspace folder (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	csh := fs.Bool("c", false, "print csh commands")
	sh := fs.Bool("s", false, "print sh commands (the default)")
	config := fs.Bool("config", false, "print only the IdentityAgent line for ~/.ssh/config")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: ferrybox agent [-workspace dir] [-s | -c | -config]")
		fmt.Fprintln(stderr, `Prints the lines that point ssh at the ferrybox agent, e.g. eval "$(ferrybox agent)".`)
		fs.PrintDefaults()
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "ferrybox agent: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	if *csh && (*sh || *config) || *sh && *config {
		fmt.Fprintln(stderr, "ferrybox agent: use one of -s, -c and -config")
		return exitUsage
	}
	ws, err := daemon.ResolveWorkspace(*wsFlag)
	if err != nil {
		fmt.Fprintf(stderr, "ferrybox agent: %v\n", err)
		return exitError
	}
	sock := ws.AgentSocketPath()
	if c, err := net.DialTimeout("unix", sock, 2*time.Second); err != nil {
		fmt.Fprintf(stderr, "ferrybox agent: nothing is listening on %s yet; start it with: ferrybox serve\n", sock)
	} else {
		c.Close()
	}
	identityAgent := "IdentityAgent " + configQuote(sock)
	switch {
	case *config:
		fmt.Fprintln(stdout, identityAgent)
	case *csh:
		fmt.Fprintf(stdout, "setenv SSH_AUTH_SOCK %s;\n", shQuote(sock))
		// csh's eval does not take # comments, so the hint goes to stderr.
		fmt.Fprintf(stderr, "In ~/.ssh/config, per host or under Host *:  %s\n", identityAgent)
	default:
		fmt.Fprintf(stdout, "SSH_AUTH_SOCK=%s; export SSH_AUTH_SOCK;\n", shQuote(sock))
		fmt.Fprintf(stdout, "# In ~/.ssh/config, per host or under Host *:  %s\n", identityAgent)
	}
	return exitOK
}

// shQuote quotes s for sh and csh when it needs it.
func shQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-./@:+,=") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// configQuote quotes s for ssh_config when it has spaces.
func configQuote(s string) string {
	if strings.ContainsAny(s, " \t\"") {
		return `"` + s + `"`
	}
	return s
}
