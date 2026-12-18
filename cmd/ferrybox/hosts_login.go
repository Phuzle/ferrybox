package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// hostKeyOptions are the lines `hosts add/edit -key` writes: IdentityFile
// and IdentitiesOnly (the caller adds IdentityAgent).
func hostKeyOptions(ref string, withAgent bool) ([]sshm.Option, error) {
	ws, err := daemon.ResolveWorkspace(hostsWorkspace)
	if err != nil {
		return nil, err
	}
	opts, err := keyIdentity(context.Background(), ws, ref, withAgent)
	if err != nil {
		return nil, err
	}
	var out []sshm.Option
	for _, o := range opts {
		if !strings.EqualFold(o.Keyword, "IdentityAgent") {
			out = append(out, o)
		}
	}
	return out, nil
}

func hostsLogin(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("hosts login", stderr)
	group := fs.String("group", "", "set or show this `group`'s login instead of a host's")
	var run, env listFlag
	fs.Var(&run, "run", "a `command` to run after logging in (replaces the list; repeat for more)")
	fs.Var(&env, "env", "an environment variable, `NAME=value` (replaces the list; repeat for more)")
	clear := fs.Bool("clear", false, "remove all login commands and variables")
	asJSON := fs.Bool("json", false, "print JSON")
	hostsUsage(fs, stderr, "login (name | -group g) [-run command]... [-env NAME=value]... [-clear] [-json]")
	usage := fs.Usage
	fs.Usage = func() {
		usage()
		fmt.Fprintln(stderr, "\nUsed by ferrybox ssh (not plain ssh): after logging in, the variables are")
		fmt.Fprintln(stderr, "exported and the commands run in sh, then your login shell (or the host's")
		fmt.Fprintln(stderr, "container) starts. A group's come first, then the host's.")
	}
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if (len(pos) == 1) == (*group != "") || len(pos) > 1 {
		fs.Usage()
		return exitUsage
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	changing := given["run"] || given["env"] || *clear

	ctx := context.Background()
	meta, closeFn, err := openMeta(ctx, changing)
	if err != nil {
		return hostsFail(stderr, "login", err)
	}
	defer closeFn()
	if meta == nil { // no database yet, and only showing
		return printLogin(stdout, stderr, *asJSON, loginView{})
	}
	store := sshm.NewLoginStore(meta.DB)

	var cur sshm.Login
	name := *group
	if name == "" {
		name = pos[0]
		cur, err = store.Host(ctx, name)
	} else {
		cur, err = store.Group(ctx, name)
	}
	if err != nil {
		return hostsFail(stderr, "login", err)
	}
	if changing {
		if *clear {
			cur = sshm.Login{}
		}
		if given["run"] {
			cur.Run = nil
			for _, r := range run {
				if r != "" {
					cur.Run = append(cur.Run, r)
				}
			}
		}
		if given["env"] {
			cur.Env = nil
			for _, e := range env {
				n, v, ok := strings.Cut(e, "=")
				if !ok {
					return hostsFail(stderr, "login", fmt.Errorf("-env %q: use NAME=value", e))
				}
				cur.Env = append(cur.Env, sshm.EnvVar{Name: n, Value: v})
			}
		}
		if *group != "" {
			err = store.SetGroup(ctx, name, cur)
		} else {
			err = store.SetHost(ctx, name, cur)
		}
		if err != nil {
			return hostsFail(stderr, "login", err)
		}
	}
	v := loginView{Login: cur}
	if *group == "" {
		v.Host = name
		m, err := meta.Get(ctx, name)
		if err != nil {
			return hostsFail(stderr, "login", err)
		}
		if m.Group != "" {
			g, err := store.Group(ctx, m.Group)
			if err != nil {
				return hostsFail(stderr, "login", err)
			}
			v.Group, v.GroupLogin = m.Group, &g
		}
	} else {
		v.Group = name
	}
	return printLogin(stdout, stderr, *asJSON, v)
}

type loginView struct {
	Host string `json:"host,omitempty"`
	sshm.Login
	Group string `json:"group,omitempty"`
	// GroupLogin is the host's group's login, which runs first.
	GroupLogin *sshm.Login `json:"group_login,omitempty"`
}

func printLogin(stdout, stderr io.Writer, asJSON bool, v loginView) int {
	if asJSON {
		return printJSON(stdout, stderr, v)
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	show := func(l sshm.Login) {
		for _, e := range l.Env {
			fmt.Fprintf(tw, "  env\t%s=%s\n", e.Name, e.Value)
		}
		for _, r := range l.Run {
			fmt.Fprintf(tw, "  run\t%s\n", strings.ReplaceAll(r, "\n", "\n\t"))
		}
		if l.Empty() {
			fmt.Fprintln(tw, "  (nothing)")
		}
	}
	if v.GroupLogin != nil && !v.GroupLogin.Empty() {
		fmt.Fprintf(tw, "Group %s (first):\n", v.Group)
		show(*v.GroupLogin)
	}
	switch {
	case v.Host != "":
		fmt.Fprintf(tw, "Host %s:\n", v.Host)
	case v.Group != "":
		fmt.Fprintf(tw, "Group %s:\n", v.Group)
	}
	show(v.Login)
	tw.Flush()
	return exitOK
}

func hostsKeepAlive(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("hosts keepalive", stderr)
	hostsUsage(fs, stderr, "keepalive [on|off [name...]]")
	usage := fs.Usage
	fs.Usage = func() {
		usage()
		fmt.Fprintln(stderr, "\nWith no arguments, shows which of ferrybox's hosts have keep-alive on.")
		fmt.Fprintln(stderr, "on writes ServerAliveInterval 60 and ServerAliveCountMax 3 to the hosts named")
		fmt.Fprintln(stderr, "(default: all of ferrybox's hosts); off removes them. Plain ssh uses them too.")
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	pos := fs.Args()
	c, err := loadSSH()
	if err != nil {
		return hostsFail(stderr, "keepalive", err)
	}
	var ours []string
	all := map[string]sshm.Host{}
	for _, h := range c.Hosts(sshm.LocalUser()) {
		if h.Shadowed {
			continue
		}
		all[h.Name] = h
		if h.Source == sshm.FromFerrybox {
			ours = append(ours, h.Name)
		}
	}
	if len(pos) == 0 {
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "HOST\tKEEP-ALIVE")
		for _, n := range ours {
			state := "off"
			if c.Ferrybox.KeepAlive(n) {
				state = "on"
			}
			fmt.Fprintf(tw, "%s\t%s\n", n, state)
		}
		tw.Flush()
		return exitOK
	}
	var on bool
	switch pos[0] {
	case "on":
		on = true
	case "off":
	default:
		fs.Usage()
		return exitUsage
	}
	names := pos[1:]
	if len(names) == 0 {
		names = ours
	}
	if len(names) == 0 {
		return hostsFail(stderr, "keepalive", errors.New("ferrybox has no hosts yet (ferrybox hosts add)"))
	}
	f := c.Ferrybox
	for _, n := range names {
		h, ok := all[n]
		switch {
		case !ok:
			return hostsFail(stderr, "keepalive", fmt.Errorf("no host named %q (names are case-sensitive)", n))
		case h.Source != sshm.FromFerrybox:
			return hostsFail(stderr, "keepalive", fmt.Errorf("%s is in your config (%s:%d), which ferrybox does not edit; move it into ferrybox first with: ferrybox hosts move %s", n, h.File, h.Line, n))
		}
		if f, err = f.SetKeepAlive(n, on); err != nil {
			return hostsFail(stderr, "keepalive", err)
		}
	}
	if err := c.SaveFerrybox(f); err != nil {
		return hostsFail(stderr, "keepalive", err)
	}
	state := "off"
	if on {
		state = "on"
	}
	fmt.Fprintf(stdout, "Keep-alive %s for %s\n", state, strings.Join(names, ", "))
	return exitOK
}
