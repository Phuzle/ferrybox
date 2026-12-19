package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// Seams for tests: ssh -G reads the real user's ~/.ssh/config (ssh takes
// home from the password database, not $HOME), and the check dials out.
var (
	sshSettings = func(ctx context.Context, host string) (map[string]string, error) {
		return sshm.SSHSettings(ctx, "", host)
	}
	checkHostKey = sshm.CheckHostKey
)

var knownHostsCommands = []command{
	{"ls", "list known_hosts entries (all, or one host's)", knownHostsList},
	{"rm", "remove a host's entries from your known_hosts (asks first; backup kept)", knownHostsRemove},
	{"check", "compare a host's key with known_hosts; a changed key shows both fingerprints", knownHostsCheck},
}

func runKnownHosts(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("knownhosts", stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" knownhosts [ls | rm | check] ...")
		for _, c := range knownHostsCommands {
			fmt.Fprintf(stderr, "  %-6s %s\n", c.name, c.summary)
		}
		fmt.Fprintln(stderr, "ferrybox never adds or accepts a host key; ssh asks you when it meets a new one.")
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	args = fs.Args()
	if len(args) == 0 {
		return knownHostsList(nil, stdout, stderr)
	}
	for _, c := range knownHostsCommands {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, prog+" knownhosts: unknown command %q\n", args[0])
	return exitUsage
}

func knownHostsFail(stderr io.Writer, name string, err error) int {
	fmt.Fprintf(stderr, prog+" knownhosts %s: %v\n", name, err)
	return exitError
}

// knownTarget is how ssh names a host in known_hosts, and where it looks.
type knownTarget struct {
	name         string // HostKeyAlias, else HostName
	hostname     string
	port         int
	proxied      bool
	user, global []string
}

func resolveKnown(ctx context.Context, host string) (knownTarget, error) {
	cfg, err := sshSettings(ctx, host)
	if err != nil {
		return knownTarget{}, err
	}
	home, err := sshHome()
	if err != nil {
		return knownTarget{}, err
	}
	t := knownTarget{hostname: cfg["hostname"], name: cfg["hostkeyalias"]}
	if t.hostname == "" {
		t.hostname = host
	}
	if t.name == "" || t.name == "none" {
		t.name = t.hostname
	}
	t.port, _ = strconv.Atoi(cfg["port"])
	if t.port == 0 {
		t.port = 22
	}
	t.proxied = (cfg["proxyjump"] != "" && cfg["proxyjump"] != "none") || (cfg["proxycommand"] != "" && cfg["proxycommand"] != "none")
	t.user, t.global = sshm.KnownHostsFiles(cfg, home)
	return t, nil
}

func defaultKnownFiles() ([]string, error) {
	home, err := sshHome()
	if err != nil {
		return nil, err
	}
	return []string{
		filepath.Join(home, ".ssh", "known_hosts"), filepath.Join(home, ".ssh", "known_hosts2"),
		"/etc/ssh/ssh_known_hosts", "/etc/ssh/ssh_known_hosts2",
	}, nil
}

func knownHostsList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("knownhosts ls", stderr)
	host := fs.String("host", "", "only the entries for this `host` (as ssh resolves it)")
	asJSON := fs.Bool("json", false, "print JSON")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	ctx := context.Background()
	var files []string
	var t knownTarget
	if *host != "" {
		var err error
		if t, err = resolveKnown(ctx, *host); err != nil {
			return knownHostsFail(stderr, "ls", err)
		}
		files = append(append(files, t.user...), t.global...)
	} else {
		var err error
		if files, err = defaultKnownFiles(); err != nil {
			return knownHostsFail(stderr, "ls", err)
		}
	}
	entries, err := sshm.ReadKnownHosts(files...)
	if err != nil {
		return knownHostsFail(stderr, "ls", err)
	}
	if *host != "" {
		var mine []sshm.KnownHost
		for _, e := range entries {
			if e.Names(t.name, t.port) {
				mine = append(mine, e)
			}
		}
		entries = mine
	}
	if entries == nil {
		entries = []sshm.KnownHost{}
	}
	if *asJSON {
		return printJSON(stdout, stderr, map[string]any{"entries": entries})
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "HOSTS\tTYPE\tFINGERPRINT\tWHERE")
	for _, e := range entries {
		hosts := strings.Join(e.Hosts, ",")
		if e.Hashed {
			hosts = "(hashed)"
		}
		if e.Marker != "" {
			hosts = e.Marker + " " + hosts
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s:%d\n", hosts, e.Type, e.Fingerprint, e.File, e.Line)
	}
	tw.Flush()
	return exitOK
}

func knownHostsRemove(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("knownhosts rm", stderr)
	yes := fs.Bool("y", false, "do not ask")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" knownhosts rm [-y] host")
		fmt.Fprintln(stderr, "Removes the host's entries (hashed ones too) from your known_hosts files, as")
		fmt.Fprintln(stderr, "ssh-keygen -R does; a copy of each file goes to ~/.ssh/"+ns.Name()+"/backups first.")
		fs.PrintDefaults()
	}
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fs.Usage()
		return exitUsage
	}
	ctx := context.Background()
	t, err := resolveKnown(ctx, pos[0])
	if err != nil {
		return knownHostsFail(stderr, "rm", err)
	}
	entries, err := sshm.ReadKnownHosts(t.user...)
	if err != nil {
		return knownHostsFail(stderr, "rm", err)
	}
	var found []sshm.KnownHost
	for _, e := range entries {
		if e.Marker == "" && e.Names(t.name, t.port) {
			found = append(found, e)
		}
	}
	addr := net.JoinHostPort(t.name, strconv.Itoa(t.port))
	if len(found) == 0 {
		fmt.Fprintf(stdout, "No entries for %s in %s\n", addr, strings.Join(t.user, ", "))
		return exitOK
	}
	for _, e := range found {
		fmt.Fprintf(stderr, "  %s:%d  %s %s\n", e.File, e.Line, e.Type, e.Fingerprint)
	}
	if !*yes && !confirm(stderr, fmt.Sprintf("Remove these %d entries for %s?", len(found), addr)) {
		fmt.Fprintln(stderr, "Nothing removed.")
		return exitError
	}
	home, err := sshHome()
	if err != nil {
		return knownHostsFail(stderr, "rm", err)
	}
	backups := sshm.Paths{Home: home}.BackupDir()
	total := 0
	for _, f := range t.user {
		n, backup, err := sshm.RemoveKnownHost(f, t.name, t.port, backups, time.Now())
		if err != nil {
			return knownHostsFail(stderr, "rm", err)
		}
		if n > 0 {
			total += n
			fmt.Fprintf(stderr, "Backup of %s: %s\n", f, backup)
		}
	}
	fmt.Fprintf(stdout, "Removed %d entries for %s\n", total, addr)
	return exitOK
}

func knownHostsCheck(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("knownhosts check", stderr)
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "Usage: "+prog+" knownhosts check host")
		return exitUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	t, err := resolveKnown(ctx, fs.Arg(0))
	if err != nil {
		return knownHostsFail(stderr, "check", err)
	}
	if t.proxied {
		return knownHostsFail(stderr, "check", fmt.Errorf("%s is reached through ProxyJump or ProxyCommand, which this check does not follow; ssh itself checks the key when you connect", fs.Arg(0)))
	}
	res, err := checkHostKey(ctx, net.JoinHostPort(t.hostname, strconv.Itoa(t.port)), t.name, t.port, append(append([]string(nil), t.user...), t.global...))
	if err != nil {
		return knownHostsFail(stderr, "check", err)
	}
	switch res.Status {
	case "known":
		fmt.Fprintf(stdout, "%s: the host key is the known one (%s %s)\n", res.Address, res.NowType, res.Now)
		return exitOK
	case "unknown":
		fmt.Fprintf(stdout, "%s: no known key yet. The server shows %s %s.\nssh will ask you to trust it the first time you connect; compare the fingerprint first.\n", res.Address, res.NowType, res.Now)
		return exitOK
	case "revoked":
		fmt.Fprintf(stderr, "WARNING: %s shows a REVOKED host key: %s %s\n", res.Address, res.NowType, res.Now)
		return exitError
	}
	fmt.Fprintf(stderr, "WARNING: THE HOST KEY OF %s HAS CHANGED.\n", res.Address)
	fmt.Fprintf(stderr, "  The server now shows: %s %s\n", res.NowType, res.Now)
	for _, k := range res.Known {
		fmt.Fprintf(stderr, "  known_hosts has:      %s\n", k)
	}
	fmt.Fprintln(stderr, "Someone may be intercepting the connection, or the server was reinstalled. ferrybox")
	fmt.Fprintf(stderr, "never accepts it for you. If you are sure it is expected: "+prog+" knownhosts rm %s\n", fs.Arg(0))
	return exitError
}
