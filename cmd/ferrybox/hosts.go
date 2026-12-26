package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

var hostsCommands = []command{
	{"ls", "list hosts: yours from ~/.ssh/config and ferrybox's", hostsList},
	{"show", "show one host as ssh resolves it", hostsShow},
	{"add", "add a host to ferrybox's file (~/.ssh/" + ns.Name() + "/config)", hostsAdd},
	{"edit", "change one of ferrybox's hosts, or any host's group or container", hostsEdit},
	{"rm", "remove ferrybox's hosts (asks first)", hostsRemove},
	{"check", "log in to a host with ssh (no prompts) to see whether keys and host key work", hostsCheck},
	{"login", "commands and environment variables to run on login, per host or group", hostsLogin},
	{"keepalive", "switch keep-alive on or off for ferrybox's hosts", hostsKeepAlive},
	{"password", "save a host's password for the ssh runs of the daemon (secret store)", hostsPassword},
	{"move", "move a host from your ~/.ssh/config into ferrybox's file (asks first)", hostsMove},
	{"link", "add the Include line for ferrybox's file to ~/.ssh/config (asks first)", hostsLink},
	{"unlink", "remove that Include line again (asks first)", hostsUnlink},
	{"monitor", "measure a server: on, off or status (asks first)", hostsMonitor},
	{"usage", "what a monitored server uses, now and in the past", hostsUsageCmd},
	{"groups", "list, add, rename and remove groups", hostsGroups},
}

// hostsWorkspace is the -workspace flag of `ferrybox hosts`.
var hostsWorkspace string

// hostsNow is the clock for backup names (a seam for tests).
var hostsNow = time.Now

func runHosts(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("hosts", stderr)
	fs.StringVar(&hostsWorkspace, "workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	help := func(w io.Writer) {
		fmt.Fprintln(w, "Usage: "+prog+" hosts [-workspace dir] <command> [flags]")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Commands:")
		writeCommands(w, hostsCommands)
		fmt.Fprintln(w)
		fmt.Fprintln(w, "ferrybox only writes ~/.ssh/"+ns.Name()+"/config. It changes ~/.ssh/config only for")
		fmt.Fprintln(w, "link, unlink and move, after asking, with a backup in ~/.ssh/ferrybox/backups.")
		fmt.Fprintln(w)
		fmt.Fprintln(w, `Run "`+prog+` hosts <command> -h" for a command's flags.`)
	}
	fs.Usage = func() { help(stderr) }
	hostsWorkspace = ""
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	args = fs.Args()
	if ws, err := daemon.ResolveWorkspace(hostsWorkspace); err == nil {
		if err := migrateLegacyKeyRefs(context.Background(), ws, stderr); err != nil {
			fmt.Fprintf(stderr, prog+": moving key files: %v\n", err)
		}
	}
	if len(args) == 0 {
		return hostsList(nil, stdout, stderr)
	}
	if args[0] == "help" {
		help(stdout)
		return exitOK
	}
	for _, c := range hostsCommands {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, prog+" hosts: unknown command %q\n", args[0])
	return exitUsage
}

func hostsFail(stderr io.Writer, name string, err error) int {
	fmt.Fprintf(stderr, prog+" hosts %s: %v\n", name, err)
	return exitError
}

func hostsUsage(fs *flag.FlagSet, stderr io.Writer, line string) {
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" hosts "+line)
		fs.PrintDefaults()
	}
}

// parseAnyOrder parses flags given before, between or after the positional
// arguments ("add web -hostname x" as well as "add -hostname x web").
func parseAnyOrder(fs *flag.FlagSet, args []string) (pos []string, code int, ok bool) {
	for {
		if code, ok := parse(fs, args); !ok {
			return nil, code, false
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, exitOK, true
		}
		if args[0] == "--" {
			return append(pos, args[1:]...), exitOK, true
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

func sshPaths() (sshm.Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return sshm.Paths{}, err
	}
	return sshm.Paths{Home: home}, nil
}

func loadSSH() (*sshm.Config, error) {
	p, err := sshPaths()
	if err != nil {
		return nil, err
	}
	return sshm.Load(p)
}

// openMeta opens the metadata database. With create false and no database
// yet, it returns nil (no metadata) instead of making one.
func openMeta(ctx context.Context, create bool) (*sshm.MetaStore, func(), error) {
	ws, err := daemon.ResolveWorkspace(hostsWorkspace)
	if err != nil {
		return nil, nil, err
	}
	if !create {
		if _, err := os.Stat(filepath.Join(ws.Dir, db.FileName)); errors.Is(err, fs.ErrNotExist) {
			return nil, func() {}, nil
		}
	}
	d, err := db.Open(ctx, ws.Dir)
	if err != nil {
		return nil, nil, err
	}
	return sshm.NewMetaStore(d.DB), func() { d.Close() }, nil
}

// hostView is a host with its ferrybox metadata, as ls and show print it.
type hostView struct {
	sshm.Host
	Group     string `json:"group,omitempty"`
	Container string `json:"container,omitempty"`
	// IdentityAgent is the agent socket ssh uses for it ("" for the default).
	IdentityAgent string        `json:"identity_agent,omitempty"`
	Options       []sshm.Option `json:"options,omitempty"`
	// Health is the daemon's latest check (nil if the daemon is not running).
	Health *sshm.Health `json:"health,omitempty"`
}

// daemonHealth asks the running daemon for every host's health, by name; nil
// if no daemon answers.
func daemonHealth(ctx context.Context) map[string]sshm.Health {
	ws, err := daemon.ResolveWorkspace(hostsWorkspace)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var resp sshm.HostsResponse
	if err := api.NewSocketClient(ws.SocketPath()).Get(ctx, "/v1/hosts", &resp); err != nil {
		return nil
	}
	out := map[string]sshm.Health{}
	for _, h := range resp.Hosts {
		if !h.Shadowed {
			out[h.Name] = h.Health
		}
	}
	return out
}

// healthCell is the STATUS column: a dot and a word, the dot coloured on a
// terminal.
func healthCell(h *sshm.Health, color bool) string {
	if h == nil {
		return "-"
	}
	paint := func(code, s string) string {
		if !color {
			return s
		}
		return "\x1b[" + code + "m" + s + "\x1b[0m"
	}
	switch h.State {
	case sshm.Up:
		return paint("32", "●") + fmt.Sprintf(" up %dms", h.LatencyMS)
	case sshm.Slow:
		return paint("33", "●") + fmt.Sprintf(" slow %dms", h.LatencyMS)
	case sshm.Down:
		return paint("31", "●") + " down: " + h.Error
	}
	if h.Via != "" && h.Jump != nil {
		return paint("2", "○") + " via " + h.Via + " (" + string(h.Jump.State) + ")"
	}
	return paint("2", "○") + " unknown"
}

func hostsList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("hosts ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	group := fs.String("group", "", "only hosts in this `group`")
	hostsUsage(fs, stderr, "ls [-json] [-group name]")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return exitUsage
	}
	c, err := loadSSH()
	if err != nil {
		return hostsFail(stderr, "ls", err)
	}
	ctx := context.Background()
	meta, closeFn, err := openMeta(ctx, false)
	if err != nil {
		return hostsFail(stderr, "ls", err)
	}
	defer closeFn()
	all := map[string]sshm.Meta{}
	if meta != nil {
		if all, err = meta.All(ctx); err != nil {
			return hostsFail(stderr, "ls", err)
		}
	}
	health := daemonHealth(ctx)
	views := []hostView{}
	for _, h := range c.Hosts(sshm.LocalUser()) {
		m := all[h.Name]
		if *group != "" && m.Group != *group {
			continue
		}
		v := hostView{Host: h, Group: m.Group, Container: m.Container}
		if hh, ok := health[h.Name]; ok && !h.Shadowed {
			v.Health = &hh
		}
		views = append(views, v)
	}
	for _, w := range c.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}
	if *asJSON {
		return printJSON(stdout, stderr, views)
	}
	if len(views) == 0 {
		fmt.Fprintln(stderr, `No hosts yet. Add one with: `+prog+` hosts add <name> -hostname <address>`)
	} else {
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		color := stdoutIsTTY(stdout)
		fmt.Fprintln(tw, "NAME\tGROUP\tFROM\tADDRESS\tJUMP\tSTATUS")
		for _, v := range views {
			from := string(v.Source)
			name := v.Name
			if v.Shadowed {
				name += " (unused: an earlier block wins)"
			}
			addr := ""
			if !v.Shadowed {
				addr = fmt.Sprintf("%s@%s:%d", v.User, v.HostName, v.Port)
			}
			status := ""
			if !v.Shadowed {
				status = healthCell(v.Health, color)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", name, dash(v.Group), from, addr, dash(v.ProxyJump), status)
		}
		tw.Flush()
		if health == nil {
			fmt.Fprintln(stderr, "Health needs the daemon: "+prog+" serve (or "+prog+" setup).")
		}
	}
	if st := c.Link(); !st.Linked && c.Ferrybox != nil && len(c.Ferrybox.Entries) > 0 {
		fmt.Fprintln(stderr, `Note: plain ssh does not see ferrybox's hosts yet. Run "`+prog+` hosts link" to add the Include line.`)
	} else if st.Problem != "" {
		fmt.Fprintln(stderr, "Note: "+st.Problem)
	}
	return exitOK
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func printJSON(stdout, stderr io.Writer, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(stderr, prog+": %v\n", err)
		return exitError
	}
	return exitOK
}

func hostsShow(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("hosts show", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	hostsUsage(fs, stderr, "show [-json] name")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fs.Usage()
		return exitUsage
	}
	c, err := loadSSH()
	if err != nil {
		return hostsFail(stderr, "show", err)
	}
	h, found := c.Host(pos[0], sshm.LocalUser())
	if !found {
		return hostsFail(stderr, "show", fmt.Errorf("no host named %q (names are case-sensitive)", pos[0]))
	}
	ctx := context.Background()
	meta, closeFn, err := openMeta(ctx, false)
	if err != nil {
		return hostsFail(stderr, "show", err)
	}
	defer closeFn()
	v := hostView{Host: h}
	if meta != nil {
		m, err := meta.Get(ctx, h.Name)
		if err != nil {
			return hostsFail(stderr, "show", err)
		}
		v.Group, v.Container = m.Group, m.Container
	}
	if f := c.Files[h.File]; f != nil {
		v.Options, _ = f.HostOptions(h.Name)
	}
	for _, o := range v.Options {
		if strings.EqualFold(o.Keyword, "IdentityAgent") {
			v.IdentityAgent = strings.Join(o.Args, " ")
		}
	}
	if *asJSON {
		return printJSON(stdout, stderr, v)
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "Name:\t%s\n", v.Name)
	fmt.Fprintf(tw, "From:\t%s (%s:%d)\n", v.Source, v.File, v.Line)
	fmt.Fprintf(tw, "Address:\t%s@%s:%d\n", v.User, v.HostName, v.Port)
	if v.ProxyJump != "" {
		fmt.Fprintf(tw, "Jump:\t%s\n", v.ProxyJump)
	}
	if len(v.IdentityFiles) > 0 {
		fmt.Fprintf(tw, "Keys:\t%s\n", strings.Join(v.IdentityFiles, ", "))
	}
	fmt.Fprintf(tw, "Group:\t%s\n", dash(v.Group))
	if v.Container != "" {
		fmt.Fprintf(tw, "Container:\t%s\n", v.Container)
	}
	tw.Flush()
	if len(v.Options) > 0 {
		fmt.Fprintln(stdout, "Lines in its Host block:")
		for _, o := range v.Options {
			fmt.Fprintln(stdout, "  "+o.String())
		}
	}
	for _, u := range v.Uncertain {
		fmt.Fprintf(stderr, "note: %s\n", u)
	}
	return exitOK
}

// hostFlags are the flags add and edit share.
type hostFlags struct {
	fs                         *flag.FlagSet
	hostname, user, jump       string
	port                       int
	identities, options, unset listFlag
	group, container, key      string
	agent                      bool
}

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ", ") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

func newHostFlags(name string, stderr io.Writer, edit bool) *hostFlags {
	f := &hostFlags{fs: newFlagSet("hosts "+name, stderr)}
	f.fs.StringVar(&f.hostname, "hostname", "", "the `address` to connect to (HostName)")
	f.fs.StringVar(&f.user, "user", "", "the remote `user` (User)")
	f.fs.IntVar(&f.port, "port", 0, "the SSH `port` (Port)")
	f.fs.Var(&f.identities, "i", "an identity `file` (IdentityFile); repeat for more")
	f.fs.StringVar(&f.jump, "jump", "", "jump `host`s, comma-separated (ProxyJump)")
	f.fs.Var(&f.options, "o", `any other ssh_config `+"`option`"+`, as "Keyword value"; repeat for more`)
	f.fs.StringVar(&f.group, "group", "", "put the host in this `group` (made if new)")
	f.fs.StringVar(&f.container, "container", "", "a Docker `container` to open after logging in")
	f.fs.StringVar(&f.key, "key", "", "log in with this ferrybox `key` only (IdentityFile its .pub, IdentitiesOnly yes, through the agent)")
	agentHelp := "point ssh at the ferrybox agent for this host (IdentityAgent)"
	if edit {
		f.fs.Var(&f.unset, "unset", "remove an ssh_config `keyword` from the host; repeat for more")
		agentHelp += "; -agent=false removes it"
	}
	f.fs.BoolVar(&f.agent, "agent", true, agentHelp)
	return f
}

// changes turns the flags that were given into Options to set and
// keywords to unset, and reports whether the metadata flags were given.
func (f *hostFlags) changes() (set []sshm.Option, unset []string, meta bool, err error) {
	given := map[string]bool{}
	f.fs.Visit(func(fl *flag.Flag) { given[fl.Name] = true })
	add := func(kw string, args ...string) { set = append(set, sshm.Option{Keyword: kw, Args: args}) }
	if given["hostname"] {
		add("HostName", f.hostname)
	}
	if given["user"] {
		add("User", f.user)
	}
	if given["port"] {
		if f.port < 1 || f.port > 65535 {
			return nil, nil, false, fmt.Errorf("-port %d: use 1 to 65535", f.port)
		}
		add("Port", strconv.Itoa(f.port))
	}
	if given["key"] && len(f.identities) > 0 {
		return nil, nil, false, errors.New("give -key or -i, not both")
	}
	for _, i := range f.identities {
		add("IdentityFile", i)
	}
	if given["jump"] {
		add("ProxyJump", f.jump)
	}
	for _, s := range f.options {
		o, err := sshm.ParseOption(s)
		if err != nil {
			return nil, nil, false, err
		}
		set = append(set, o)
	}
	unset = append(unset, f.unset...)
	if given["agent"] && !f.agent {
		unset = append(unset, "IdentityAgent")
	}
	return set, unset, given["group"] || given["container"], nil
}

func (f *hostFlags) agentWanted() bool {
	given := false
	f.fs.Visit(func(fl *flag.Flag) { given = given || fl.Name == "agent" })
	return f.agent && given
}

// agentOption is the IdentityAgent line for the workspace's agent.
func agentOption() (sshm.Option, error) {
	ws, err := daemon.ResolveWorkspace(hostsWorkspace)
	if err != nil {
		return sshm.Option{}, err
	}
	return sshm.AgentOption(ws.AgentSocketPath())
}

func saveMeta(ctx context.Context, name string, f *hostFlags) error {
	meta, closeFn, err := openMeta(ctx, true)
	if err != nil {
		return err
	}
	defer closeFn()
	m, err := meta.Get(ctx, name)
	if err != nil {
		return err
	}
	f.fs.Visit(func(fl *flag.Flag) {
		switch fl.Name {
		case "group":
			m.Group = f.group
		case "container":
			m.Container = f.container
		}
	})
	return meta.Put(ctx, m)
}

func hostsAdd(args []string, stdout, stderr io.Writer) int {
	f := newHostFlags("add", stderr, false)
	ssm, awsProfile := ssmHostFlags(f.fs)
	hostsUsage(f.fs, stderr, "add name [-hostname address | -ssm i-… [-aws-profile p]] [-user user] [-port n] [-i file]... [-key name] [-jump hosts] [-o 'Keyword value']... [-group g] [-container c] [-agent=false]")
	pos, code, ok := parseAnyOrder(f.fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		f.fs.Usage()
		return exitUsage
	}
	name := pos[0]
	set, _, meta, err := f.changes()
	if err != nil {
		return hostsFail(stderr, "add", err)
	}
	if *ssm == "" && *awsProfile != "" {
		return hostsFail(stderr, "add", errors.New("-aws-profile goes with -ssm"))
	}
	if *ssm != "" {
		o, err := ssmHostOptions(*ssm, *awsProfile, set)
		if err != nil {
			return hostsFail(stderr, "add", err)
		}
		set = append(set, o...)
	}
	if f.agent {
		o, err := agentOption()
		if err != nil {
			return hostsFail(stderr, "add", err)
		}
		set = append(set, o)
	}
	if f.key != "" {
		o, err := hostKeyOptions(f.key, f.agent)
		if err != nil {
			return hostsFail(stderr, "add", err)
		}
		set = append(set, o...)
	}
	c, err := loadSSH()
	if err != nil {
		return hostsFail(stderr, "add", err)
	}
	for _, h := range c.Hosts(sshm.LocalUser()) {
		if h.Name != name {
			continue
		}
		if h.Source == sshm.FromFerrybox {
			return hostsFail(stderr, "add", fmt.Errorf("ferrybox already has a host named %s; change it with: "+prog+" hosts edit %s", name, name))
		}
		return hostsFail(stderr, "add", fmt.Errorf("%s is already in your config (%s:%d); to manage it in ferrybox run: "+prog+" hosts move %s", name, h.File, h.Line, name))
	}
	nf, err := c.Ferrybox.SetHost(name, set, nil)
	if err != nil {
		return hostsFail(stderr, "add", err)
	}
	if err := c.SaveFerrybox(nf); err != nil {
		return hostsFail(stderr, "add", err)
	}
	if meta {
		if err := saveMeta(context.Background(), name, f); err != nil {
			return hostsFail(stderr, "add", fmt.Errorf("the host was added, but not its group or container: %w", err))
		}
	}
	fmt.Fprintf(stdout, "Added %s to %s\n", name, c.Paths.FerryboxConfig())
	if !c.Link().Linked {
		fmt.Fprintln(stderr, `Plain ssh will see it once you run "`+prog+` hosts link".`)
	}
	return exitOK
}

func hostsEdit(args []string, stdout, stderr io.Writer) int {
	f := newHostFlags("edit", stderr, true)
	hostsUsage(f.fs, stderr, "edit name [-hostname address] [-user user] [-port n] [-i file]... [-key name] [-jump hosts] [-o 'Keyword value']... [-unset Keyword]... [-group g] [-container c] [-agent[=false]]")
	pos, code, ok := parseAnyOrder(f.fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		f.fs.Usage()
		return exitUsage
	}
	name := pos[0]
	set, unset, meta, err := f.changes()
	if err != nil {
		return hostsFail(stderr, "edit", err)
	}
	agentOff := slices.Contains(unset, "IdentityAgent")
	if f.agentWanted() || (f.key != "" && !agentOff) {
		o, err := agentOption()
		if err != nil {
			return hostsFail(stderr, "edit", err)
		}
		set = append(set, o)
	}
	if f.key != "" {
		o, err := hostKeyOptions(f.key, !agentOff)
		if err != nil {
			return hostsFail(stderr, "edit", err)
		}
		set = append(set, o...)
	}
	if len(set) == 0 && len(unset) == 0 && !meta {
		return hostsFail(stderr, "edit", errors.New("nothing to change; see "+prog+" hosts edit -h"))
	}
	c, err := loadSSH()
	if err != nil {
		return hostsFail(stderr, "edit", err)
	}
	h, found := c.Host(name, sshm.LocalUser())
	if !found {
		return hostsFail(stderr, "edit", fmt.Errorf("no host named %q (names are case-sensitive)", name))
	}
	if len(set) > 0 || len(unset) > 0 {
		if h.Source != sshm.FromFerrybox {
			return hostsFail(stderr, "edit", fmt.Errorf("%s is in your config (%s:%d), which ferrybox does not edit; move it into ferrybox first with: "+prog+" hosts move %s", name, h.File, h.Line, name))
		}
		ssmEditWarning(stderr, h, set)
		nf, err := c.Ferrybox.SetHost(name, set, unset)
		if err != nil {
			return hostsFail(stderr, "edit", err)
		}
		if err := c.SaveFerrybox(nf); err != nil {
			return hostsFail(stderr, "edit", err)
		}
	}
	if meta {
		if err := saveMeta(context.Background(), name, f); err != nil {
			return hostsFail(stderr, "edit", err)
		}
	}
	fmt.Fprintf(stdout, "Updated %s\n", name)
	return exitOK
}

func hostsRemove(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("hosts rm", stderr)
	yes := fs.Bool("y", false, "do not ask for confirmation")
	hostsUsage(fs, stderr, "rm [-y] name...")
	names, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(names) == 0 {
		fs.Usage()
		return exitUsage
	}
	c, err := loadSSH()
	if err != nil {
		return hostsFail(stderr, "rm", err)
	}
	nf := c.Ferrybox
	for _, name := range names {
		if h, found := c.Host(name, sshm.LocalUser()); found && h.Source != sshm.FromFerrybox {
			return hostsFail(stderr, "rm", fmt.Errorf("%s is in your config (%s:%d), which ferrybox does not edit; remove it there", name, h.File, h.Line))
		}
		if nf, err = nf.RemoveHost(name); err != nil {
			return hostsFail(stderr, "rm", err)
		}
	}
	for _, name := range monitoredOf(names) {
		fmt.Fprintf(stderr, "%s is monitored, and the program for that stays there. To take it away first: %s hosts monitor %s off\n", name, prog, name)
	}
	if !*yes {
		if !confirm(stderr, fmt.Sprintf("Remove %s from %s?", strings.Join(names, ", "), c.Paths.FerryboxConfig())) {
			fmt.Fprintln(stderr, "Nothing removed.")
			return exitError
		}
	}
	if err := c.SaveFerrybox(nf); err != nil {
		return hostsFail(stderr, "rm", err)
	}
	ctx := context.Background()
	if meta, closeFn, err := openMeta(ctx, false); err == nil && meta != nil {
		logins := sshm.NewLoginStore(meta.DB)
		for _, name := range names {
			meta.Delete(ctx, name)
			logins.DeleteHost(ctx, name)
		}
		closeFn()
	}
	fmt.Fprintf(stdout, "Removed %s\n", strings.Join(names, ", "))
	return exitOK
}

func hostsMove(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("hosts move", stderr)
	yes := fs.Bool("y", false, "do not ask for confirmation")
	hostsUsage(fs, stderr, "move [-y] name")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fs.Usage()
		return exitUsage
	}
	c, err := loadSSH()
	if err != nil {
		return hostsFail(stderr, "move", err)
	}
	plan, err := c.PlanMove(pos[0], sshm.LocalUser())
	if err != nil {
		return hostsFail(stderr, "move", err)
	}
	if !*yes {
		fmt.Fprintf(stderr, "Move %s into ferrybox's file:\n", plan.Name)
		fmt.Fprintf(stderr, "  copy its Host block to %s\n", c.Paths.FerryboxConfig())
		fmt.Fprintf(stderr, "  comment out lines %d-%d of %s (a backup is made first)\n", plan.Header, plan.End, plan.File)
		if len(plan.Changes) > 0 {
			fmt.Fprintln(stderr, "ferrybox's file is read before yours, so ssh would then resolve these differently:")
			for _, ch := range plan.Changes {
				fmt.Fprintln(stderr, "  "+ch)
			}
		}
		if !confirm(stderr, "Move it?") {
			fmt.Fprintln(stderr, "Nothing changed.")
			return exitError
		}
	}
	backup, err := c.Move(plan, hostsNow())
	if err != nil {
		return hostsFail(stderr, "move", err)
	}
	fmt.Fprintf(stdout, "Moved %s into %s\n", plan.Name, c.Paths.FerryboxConfig())
	fmt.Fprintf(stdout, "Backup of %s: %s\n", plan.File, backup)
	return exitOK
}

func hostsLink(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("hosts link", stderr)
	yes := fs.Bool("y", false, "do not ask for confirmation")
	hostsUsage(fs, stderr, "link [-y]")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return exitUsage
	}
	c, err := loadSSH()
	if err != nil {
		return hostsFail(stderr, "link", err)
	}
	if st := c.Link(); st.Linked && st.Problem == "" {
		fmt.Fprintf(stdout, "Already linked: %s:%d Includes ferrybox's file.\n", st.File, st.Line)
		return exitOK
	}
	if !*yes {
		fmt.Fprintf(stderr, "Add this line at the top of %s, so plain ssh sees ferrybox's hosts:\n  %s\n", c.Paths.UserConfig(), sshm.IncludeLine)
		fmt.Fprintln(stderr, `A backup of the file is made first; "`+prog+` hosts unlink" takes the line out again.`)
		if !confirm(stderr, "Add it?") {
			fmt.Fprintln(stderr, "Nothing changed.")
			return exitError
		}
	}
	backup, err := c.AddInclude(hostsNow())
	if err != nil {
		return hostsFail(stderr, "link", err)
	}
	fmt.Fprintf(stdout, "Linked: %s now Includes %s\n", c.Paths.UserConfig(), c.Paths.FerryboxConfig())
	if backup != "" {
		fmt.Fprintf(stdout, "Backup: %s\n", backup)
	}
	return exitOK
}

func hostsUnlink(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("hosts unlink", stderr)
	yes := fs.Bool("y", false, "do not ask for confirmation")
	hostsUsage(fs, stderr, "unlink [-y]")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return exitUsage
	}
	c, err := loadSSH()
	if err != nil {
		return hostsFail(stderr, "unlink", err)
	}
	if !c.Link().Linked {
		fmt.Fprintln(stdout, "Not linked: nothing to remove.")
		return exitOK
	}
	if !*yes {
		fmt.Fprintf(stderr, "Remove %q from %s? Plain ssh will stop seeing ferrybox's hosts; ferrybox's file stays.\n", sshm.IncludeLine, c.Paths.UserConfig())
		if !confirm(stderr, "Remove it?") {
			fmt.Fprintln(stderr, "Nothing changed.")
			return exitError
		}
	}
	backup, err := c.RemoveInclude(hostsNow())
	if err != nil {
		return hostsFail(stderr, "unlink", err)
	}
	fmt.Fprintf(stdout, "Unlinked. Backup: %s\n", backup)
	return exitOK
}

func hostsGroups(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("hosts groups", stderr)
	asJSON := fs.Bool("json", false, "print JSON (ls)")
	hostsUsage(fs, stderr, "groups [ls [-json] | add name | rename old new | rm name]")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	sub := "ls"
	if len(pos) > 0 {
		sub, pos = pos[0], pos[1:]
	}
	want := map[string]int{"ls": 0, "add": 1, "rm": 1, "rename": 2}
	n, known := want[sub]
	if !known || len(pos) != n {
		fs.Usage()
		return exitUsage
	}
	ctx := context.Background()
	meta, closeFn, err := openMeta(ctx, sub != "ls")
	if err != nil {
		return hostsFail(stderr, "groups", err)
	}
	defer closeFn()
	switch sub {
	case "ls":
		groups := []sshm.Group{}
		if meta != nil {
			if groups, err = meta.Groups(ctx); err != nil {
				return hostsFail(stderr, "groups", err)
			}
		}
		if *asJSON {
			return printJSON(stdout, stderr, groups)
		}
		if len(groups) == 0 {
			fmt.Fprintln(stderr, "No groups yet. Make one with: "+prog+" hosts groups add <name>, or "+prog+" hosts edit <host> -group <name>")
			return exitOK
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "GROUP\tHOSTS")
		for _, g := range groups {
			fmt.Fprintf(tw, "%s\t%d\n", g.Name, g.Hosts)
		}
		tw.Flush()
		return exitOK
	case "add":
		err = meta.AddGroup(ctx, pos[0])
	case "rm":
		err = meta.RemoveGroup(ctx, pos[0])
	case "rename":
		err = meta.RenameGroup(ctx, pos[0], pos[1])
	}
	if err != nil {
		return hostsFail(stderr, "groups "+sub, err)
	}
	return exitOK
}

// hostsCheckSSH is the ssh binary hosts check runs (a seam for tests).
var hostsCheckSSH = "ssh"

func hostsCheck(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("hosts check", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	hostsUsage(fs, stderr, "check [-json] name")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fs.Usage()
		return exitUsage
	}
	c, err := loadSSH()
	if err != nil {
		return hostsFail(stderr, "check", err)
	}
	if _, found := c.Host(pos[0], sshm.LocalUser()); !found {
		return hostsFail(stderr, "check", fmt.Errorf("no host named %q (names are case-sensitive)", pos[0]))
	}
	res := sshm.Handshake(context.Background(), hostsCheckSSH, pos[0])
	if *asJSON {
		if code := printJSON(stdout, stderr, res); code != exitOK {
			return code
		}
	} else {
		say := map[string]string{
			"ok":          "logged in",
			"auth_failed": "the server refused every key ssh offered",
			"host_key":    "the host key is unknown or has changed (see ~/.ssh/known_hosts); nothing was accepted",
			"unreachable": "could not connect",
			"error":       "ssh failed",
		}[res.Result]
		fmt.Fprintf(stdout, "%s: %s (%d ms)\n", pos[0], say, res.DurationMS)
		if res.Message != "" && res.Result != "ok" {
			fmt.Fprintf(stdout, "  ssh said: %s\n", res.Message)
		}
	}
	if res.Result != "ok" {
		return exitError
	}
	return exitOK
}
