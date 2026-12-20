package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

// awsNow is the clock for backup names (a seam for tests).
var awsNow = time.Now

// awsCLI is the aws command for the current user's files.
func awsCLI() (*aws.CLI, error) {
	p, err := aws.DefaultPaths()
	if err != nil {
		return nil, err
	}
	path, err := awsLookPath("aws")
	if err != nil {
		return nil, errors.New("the aws CLI is not installed (" + prog + " aws tools -install)")
	}
	return &aws.CLI{Paths: p, Path: path, TempDir: awsTempDir()}, nil
}

// awsTempDir is where aws's private input files go: the workspace's tmp
// folder when the workspace exists, else the system's temp folder ("").
func awsTempDir() string {
	ws, err := daemon.ResolveWorkspace("")
	if err != nil {
		return ""
	}
	if fi, err := os.Stat(ws.Dir); err != nil || !fi.IsDir() {
		return ""
	}
	return filepath.Join(ws.Dir, "tmp")
}

// awsEdit applies change to a copy of ~/.aws/config, shows the diff, asks
// (unless yes) and saves it with a backup.
func awsEdit(name string, yes bool, stdout, stderr io.Writer, change func(*aws.Config, *aws.File) error) int {
	c, err := loadAWS()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws %s: %v\n", name, err)
		return exitError
	}
	f := c.Config.Clone()
	if err := change(c, f); err != nil {
		fmt.Fprintf(stderr, prog+" aws %s: %v\n", name, err)
		return exitError
	}
	diff := aws.Diff(c.Config, f)
	if diff == "" {
		fmt.Fprintln(stdout, "Nothing to change.")
		return exitOK
	}
	fmt.Fprintf(stderr, "%s:\n%s\n", f.Path, diff)
	if !yes && !confirm(stderr, "Write this to "+f.Path+"?") {
		fmt.Fprintln(stderr, "Nothing written.")
		return exitOK
	}
	action := strings.ReplaceAll(name, " ", ".")
	if ch := aws.SemanticDiff(c.Config, f); name == "sso add" && len(ch) == 1 && ch[0].Change == aws.Changed {
		action = "sso.edit"
	}
	saved, err := c.SaveChange(f, awsNow(), aws.Change{Action: action})
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws %s: %v\n", name, err)
		return exitError
	}
	if saved.HistoryErr != nil {
		fmt.Fprintf(stderr, "warning: not added to the history: %v\n", saved.HistoryErr)
	}
	backup := saved.Backup
	if backup != "" {
		fmt.Fprintf(stdout, "Saved %s (the old one is in %s).\n", f.Path, backup)
	} else {
		fmt.Fprintf(stdout, "Saved %s.\n", f.Path)
	}
	return exitOK
}

func awsSSO(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "ls":
			return awsSSOList(args[1:], stdout, stderr)
		case "add":
			return awsSSOAdd(args[1:], stdout, stderr)
		case "delete", "rm":
			return awsSSODelete(args[1:], stdout, stderr)
		case "help", "-h", "-help", "--help":
			fmt.Fprintln(stdout, "Usage: "+prog+" aws sso [ls [-json] | add -name n -start-url u -region r [-scopes a,b] [-y] | delete [-y] name]")
			return exitOK
		}
		if !strings.HasPrefix(args[0], "-") {
			fmt.Fprintf(stderr, prog+" aws sso: unknown command %q\n", args[0])
			return exitUsage
		}
	}
	return awsSSOList(args, stdout, stderr)
}

func awsSSOList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws sso ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	c, err := loadAWS()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws sso ls: %v\n", err)
		return exitError
	}
	awsWarnings(stderr, c)
	now := awsNow()
	views := []aws.SessionJSON{}
	for _, s := range c.SSOSessions() {
		st, err := c.Paths.Token(s.Name, now)
		if err != nil {
			fmt.Fprintln(stderr, "warning: "+err.Error())
		}
		views = append(views, aws.SessionJSON{SSOSession: s, Token: st})
	}
	if *asJSON {
		return printJSON(stdout, stderr, views)
	}
	if len(views) == 0 {
		fmt.Fprintf(stdout, "No SSO sessions in %s. Add one with %s aws sso add.\n", c.Config.Path, prog)
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tOWNER\tREGION\tSTART URL\tSIGNED IN")
	for _, v := range views {
		signed := "no"
		if v.Token.SignedIn {
			signed = "until " + v.Token.ExpiresAt.Local().Format("15:04 Jan 2")
		} else if !v.Token.ExpiresAt.IsZero() {
			signed = "expired"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", v.Name, v.Owner, v.Region, v.StartURL, signed)
	}
	tw.Flush()
	return exitOK
}

func awsSSOAdd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws sso add", stderr)
	name := fs.String("name", "", "session `name`")
	startURL := fs.String("start-url", "", "AWS access portal `URL` (https://….awsapps.com/start)")
	region := fs.String("region", "", "SSO `region` (where IAM Identity Center runs)")
	scopes := fs.String("scopes", "", "registration `scopes`, comma-separated (default "+aws.DefaultScopes+")")
	yes := fs.Bool("y", false, "write without asking")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) == 1 && *name == "" {
		*name = pos[0]
	} else if len(pos) > 0 {
		fmt.Fprintf(stderr, prog+" aws sso add: unexpected argument %q\n", pos[0])
		return exitUsage
	}
	if *name == "" || *startURL == "" || *region == "" {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws sso add -name n -start-url u -region r [-scopes a,b] [-y]")
		return exitUsage
	}
	s := aws.SSOSession{Name: *name, StartURL: *startURL, Region: *region}
	for _, sc := range strings.Split(*scopes, ",") {
		if sc = strings.TrimSpace(sc); sc != "" {
			s.Scopes = append(s.Scopes, sc)
		}
	}
	code = awsEdit("sso add", *yes, stdout, stderr, func(_ *aws.Config, f *aws.File) error { return f.SetSSOSession(s) })
	if code == exitOK {
		fmt.Fprintf(stdout, "Sign in with: %s aws login %s\n", prog, *name)
	}
	return code
}

func awsLogin(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws login", stderr)
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws login session")
		return exitUsage
	}
	session := fs.Arg(0)
	a, err := awsCLI()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws login: %v\n", err)
		return exitError
	}
	c, err := aws.Load(a.Paths)
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws login: %v\n", err)
		return exitError
	}
	if _, ok := c.SSOSession(session); !ok {
		fmt.Fprintf(stderr, prog+" aws login: no sso-session %q in %s (%s aws sso add)\n", session, c.Config.Path, prog)
		return exitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	st, err := a.Login(ctx, session, stderr)
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws login: %v\n", err)
		return exitError
	}
	fmt.Fprintf(stdout, "Signed in to %s until %s.\n", session, st.ExpiresAt.Local().Format("15:04 Jan 2"))
	return exitOK
}

func awsAccounts(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws accounts", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws accounts [-json] session")
		return exitUsage
	}
	out, code := listAccounts(pos[0], "accounts", stderr)
	if code != exitOK {
		return code
	}
	if *asJSON {
		return printJSON(stdout, stderr, out)
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ACCOUNT\tID\tROLE\tPROFILE")
	for _, a := range out.Accounts {
		if a.Error != "" {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", a.Name, a.ID, "(roles not listed)", "-")
		}
		for _, r := range a.Roles {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", a.Name, a.ID, r, dash(out.Profiles[a.ID+"/"+r]))
		}
	}
	tw.Flush()
	for _, a := range out.Accounts {
		if a.Error != "" {
			fmt.Fprintf(stderr, "warning: %s (%s): %s\n", a.Name, a.ID, a.Error)
		}
	}
	staleNote(stderr, out)
	return exitOK
}

func listAccounts(session, name string, stderr io.Writer) (aws.AccountsJSON, int) {
	a, err := awsCLI()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws %s: %v\n", name, err)
		return aws.AccountsJSON{}, exitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := a.AccountsJSON(ctx, session)
	if errors.Is(err, aws.ErrSignedOut) {
		fmt.Fprintf(stderr, prog+" aws %s: %v\n  sign in: %s aws login %s\n", name, err, prog, session)
		return out, exitError
	}
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws %s: %v\n", name, err)
		return out, exitError
	}
	return out, exitOK
}

// staleNote flags profiles whose role is gone. ferrybox never removes them.
func staleNote(stderr io.Writer, out aws.AccountsJSON) {
	for _, n := range out.Stale {
		fmt.Fprintf(stderr, "warning: profile %s: its account or role is no longer offered by this session (kept; remove it yourself if it is gone for good)\n", n)
	}
}

// repeated is a flag that can be given more than once.
type repeated []string

func (r *repeated) String() string     { return strings.Join(*r, ",") }
func (r *repeated) Set(v string) error { *r = append(*r, v); return nil }

var _ flag.Value = (*repeated)(nil)

func awsProfilesAdd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws profiles add", stderr)
	session := fs.String("session", "", "SSO `session` the roles come from")
	all := fs.Bool("all", false, "every account and role the session can reach")
	var roles repeated
	fs.Var(&roles, "role", "`account/role` to add (account id or name); repeat for more")
	name := fs.String("name", "", "profile `name` (one role only; default <account>-<role>)")
	region := fs.String("region", "", "the profiles' `region` (default the session's SSO region)")
	yes := fs.Bool("y", false, "write without asking")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) > 0 || *session == "" || *all == (len(roles) > 0) || *name != "" && (*all || len(roles) != 1) {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws profiles add -session s (-all | -role account/role...) [-name n] [-region r] [-y]")
		return exitUsage
	}
	out, code := listAccounts(*session, "profiles add", stderr)
	if code != exitOK {
		return code
	}
	c, err := loadAWS()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws profiles add: %v\n", err)
		return exitError
	}
	s, _ := c.SSOSession(*session)
	if *region == "" {
		*region = s.Region
	}
	var want []aws.RoleProfile
	add := func(a aws.Account, role string) {
		key := a.ID + "/" + role
		if have := out.Profiles[key]; have != "" && *name == "" {
			fmt.Fprintf(stderr, "%s %s: already profile %s\n", a.Name, role, have)
			return
		}
		n := *name
		if n == "" {
			n = aws.DefaultProfileName(a, role)
		}
		want = append(want, aws.RoleProfile{Name: n, Session: *session, AccountID: a.ID, RoleName: role, Region: *region})
	}
	if *all {
		for _, a := range out.Accounts {
			if a.Error != "" {
				fmt.Fprintf(stderr, "warning: %s (%s): its roles could not be listed, so none were added: %s\n", a.Name, a.ID, a.Error)
				continue
			}
			for _, r := range a.Roles {
				add(a, r)
			}
		}
	}
	for _, spec := range roles {
		acct, role, ok := strings.Cut(spec, "/")
		i := slices.IndexFunc(out.Accounts, func(a aws.Account) bool { return a.ID == acct })
		if i < 0 {
			var named []int
			for j, a := range out.Accounts {
				if strings.EqualFold(a.Name, acct) {
					named = append(named, j)
				}
			}
			if len(named) > 1 {
				fmt.Fprintf(stderr, prog+" aws profiles add: %s: %d accounts are called %q; use the account id\n", spec, len(named), acct)
				return exitError
			}
			if len(named) == 1 {
				i = named[0]
			}
		}
		if ok && i >= 0 && out.Accounts[i].Error != "" {
			fmt.Fprintf(stderr, prog+" aws profiles add: %s: the roles of %s could not be listed: %s\n", spec, out.Accounts[i].ID, out.Accounts[i].Error)
			return exitError
		}
		if !ok || i < 0 || !slices.Contains(out.Accounts[i].Roles, role) {
			fmt.Fprintf(stderr, prog+" aws profiles add: %s: no such account and role for this session (%s aws accounts %s)\n", spec, prog, *session)
			return exitError
		}
		add(out.Accounts[i], role)
	}
	staleNote(stderr, out)
	if len(want) == 0 {
		fmt.Fprintln(stdout, "Nothing to add.")
		return exitOK
	}
	return awsEdit("profiles add", *yes, stdout, stderr, func(c *aws.Config, f *aws.File) error {
		if err := c.CheckRoleProfiles(want, *name != ""); err != nil {
			return err
		}
		for _, r := range want {
			if err := f.SetRoleProfile(r); err != nil {
				return err
			}
		}
		return nil
	})
}
