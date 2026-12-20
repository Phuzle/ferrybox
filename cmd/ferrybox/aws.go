package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

var awsCommands = []command{
	{"profiles", "list, show and add AWS profiles: yours and ferrybox's", awsProfiles},
	{"sso", "list, add and delete SSO sessions ([sso-session] blocks)", awsSSO},
	{"login", "sign in to an SSO session (aws sso login; opens the browser)", awsLogin},
	{"accounts", "list the accounts and roles an SSO session can reach", awsAccounts},
	{"db", "RDS databases: list, tunnel through SSM, IAM token", awsDB},
	{"eks", "EKS clusters: list them, add one to the kubeconfig", awsEKS},
	{"status", "who each profile is, and when its sign-in expires", awsStatus},
	{"env", "print the line that sets AWS_PROFILE in new shells", awsEnv},
	{"default", "show or set the default profile and the sign-in alert time", awsDefault},
	{"keys", "move a profile's access keys from ~/.aws/credentials into the Keychain, or back", awsKeys},
	{"credentials", "print a profile's keys from the Keychain (the credential_process keys move writes)", awsCredentials},
	{"history", "list the changes ferrybox made to ~/.aws/config and ~/.aws/credentials", awsHistory},
	{"revert", "undo one of those changes (its backup is written back)", awsRevert},
	{"tools", "check aws, session-manager-plugin and kubectl; offer to install the missing ones", awsTools},
	{"doctor", "check the AWS tools and files (doctor's AWS lines)", awsDoctorCmd},
}

// Seams for tests: how tools are found, and how brew runs.
var (
	awsLookPath = aws.LookTool
	awsRunBrew  = func(args []string, stdout, stderr io.Writer) error {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = keysStdin, stdout, stderr
		return cmd.Run()
	}
)

func runAWS(args []string, stdout, stderr io.Writer) int {
	help := func(w io.Writer) {
		fmt.Fprintln(w, "Usage: "+prog+" aws <command> [flags]")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Commands:")
		writeCommands(w, awsCommands)
		fmt.Fprintln(w)
		fmt.Fprintln(w, "ferrybox drives the AWS CLI. It changes ~/.aws/config and ~/.aws/credentials only after")
		fmt.Fprintln(w, "asking, with a backup in ~/.aws/"+ns.Name()+"/backups.")
	}
	if len(args) == 0 {
		help(stderr)
		return exitUsage
	}
	switch args[0] {
	case "help", "-h", "-help", "--help":
		help(stdout)
		return exitOK
	}
	for _, c := range awsCommands {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, prog+" aws: unknown command %q\n", args[0])
	return exitUsage
}

func loadAWS() (*aws.Config, error) {
	p, err := aws.DefaultPaths()
	if err != nil {
		return nil, err
	}
	return aws.Load(p)
}

func awsProfiles(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "ls":
			return awsProfilesList(args[1:], stdout, stderr)
		case "show":
			return awsProfilesShow(args[1:], stdout, stderr)
		case "add":
			return awsProfilesAdd(args[1:], stdout, stderr)
		case "help", "-h", "-help", "--help":
			fmt.Fprintln(stdout, "Usage: "+prog+" aws profiles [ls [-json] | show [-json] name | add -session s (-all | -role account/role...) [-name n] [-region r] [-y]]")
			return exitOK
		}
		if !strings.HasPrefix(args[0], "-") {
			fmt.Fprintf(stderr, prog+" aws profiles: unknown command %q\n", args[0])
			return exitUsage
		}
	}
	return awsProfilesList(args, stdout, stderr)
}

func awsWarnings(stderr io.Writer, c *aws.Config) {
	for _, w := range c.Warnings() {
		fmt.Fprintln(stderr, "warning: "+w)
	}
}

func awsProfilesList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws profiles ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" aws profiles ls: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	c, err := loadAWS()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws profiles ls: %v\n", err)
		return exitError
	}
	awsWarnings(stderr, c)
	profiles := c.Profiles()
	if *asJSON {
		views := make([]aws.ProfileJSON, 0, len(profiles))
		for _, p := range profiles {
			views = append(views, c.JSON(p, false))
		}
		return printJSON(stdout, stderr, views)
	}
	if len(profiles) == 0 {
		fmt.Fprintf(stdout, "No AWS profiles in %s or %s.\n", c.Config.Path, c.Credentials.Path)
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tKIND\tOWNER\tREGION\tDETAILS")
	for _, p := range profiles {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", p.Name, p.Kind, p.Owner, dash(p.Region), dash(profileDetails(p)))
	}
	tw.Flush()
	return exitOK
}

func profileDetails(p aws.Profile) string {
	switch p.Kind {
	case aws.KindSSO:
		parts := []string{}
		if p.SSOSession != "" {
			parts = append(parts, "session "+p.SSOSession)
		}
		if p.AccountID != "" {
			parts = append(parts, p.AccountID)
		}
		if p.RoleName != "" {
			parts = append(parts, p.RoleName)
		}
		return strings.Join(parts, " / ")
	case aws.KindRole:
		return p.RoleARN
	}
	switch p.Keys {
	case aws.KeysPlaintext:
		if p.Credentials != nil {
			if _, ok := p.Credentials.Get("aws_access_key_id"); ok {
				return "keys in the credentials file (plaintext)"
			}
		}
		return "keys in the config file (plaintext)"
	case aws.KeysFerrybox:
		return "keys in the Keychain (via ferrybox)"
	}
	return ""
}

func awsProfilesShow(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws profiles show", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws profiles show [-json] name")
		return exitUsage
	}
	c, err := loadAWS()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws profiles show: %v\n", err)
		return exitError
	}
	awsWarnings(stderr, c)
	p, found := c.Profile(pos[0])
	if !found {
		fmt.Fprintf(stderr, prog+" aws profiles show: no profile %q\n", pos[0])
		return exitError
	}
	v := c.JSON(p, true)
	if *asJSON {
		return printJSON(stdout, stderr, v)
	}
	fmt.Fprintf(stdout, "%s (%s, %s)\n", p.Name, p.Kind, p.Owner)
	for _, f := range v.Files {
		fmt.Fprintf(stdout, "  in %s\n", f)
	}
	for _, st := range v.Settings {
		fmt.Fprintf(stdout, "  %s = %s\n", st.Key, st.Value)
		for _, sub := range st.Sub {
			fmt.Fprintf(stdout, "    %s\n", strings.TrimSpace(sub))
		}
	}
	return exitOK
}

func awsTools(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws tools", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	install := fs.Bool("install", false, "offer to install the missing tools with brew (asks first)")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" aws tools: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tools := aws.DetectTools(ctx, awsLookPath)
	if *asJSON && !*install {
		return printJSON(stdout, stderr, tools)
	}
	for _, t := range tools {
		switch {
		case t.Problem == "":
			fmt.Fprintf(stdout, "ok    %s %s (%s)\n", t.Name, t.Version, t.Path)
		case t.Installed():
			fmt.Fprintf(stdout, "warn  %s %s: %s\n", t.Name, t.Version, t.Problem)
		default:
			fmt.Fprintf(stdout, "-     %s: not installed (needed for %s)\n", t.Name, t.NeededFor)
		}
	}
	cmds := aws.InstallCommands(tools)
	if cmds == nil {
		return exitOK
	}
	lines := make([]string, len(cmds))
	for i, c := range cmds {
		lines[i] = strings.Join(c, " ")
	}
	line := strings.Join(lines, " && ")
	if !*install {
		fmt.Fprintf(stdout, "\nTo install: %s (or %s aws tools -install)\n", line, prog)
		return exitOK
	}
	if _, err := awsLookPath("brew"); err != nil {
		fmt.Fprintf(stderr, prog+" aws tools: brew is not installed; install the tools another way (%s)\n", line)
		return exitError
	}
	fmt.Fprintf(stderr, "\nThis runs: %s\n", line)
	if !confirm(stderr, "Install now?") {
		fmt.Fprintln(stderr, "Nothing installed.")
		return exitOK
	}
	for i, c := range cmds {
		if err := awsRunBrew(c, stdout, stderr); err != nil {
			fmt.Fprintf(stderr, prog+" aws tools: %s: %v\n", lines[i], err)
			return exitError
		}
	}
	return exitOK
}

// awsDoctor adds doctor's AWS lines: tool versions and the config files.
// Nothing here is required, so a missing tool is never a failure.
func awsDoctor(ctx context.Context, add func(level, what, fix string)) {
	for _, t := range aws.DetectTools(ctx, awsLookPath) {
		switch {
		case t.Problem == "":
			add("ok", fmt.Sprintf("%s %s", t.Name, t.Version), "")
		case t.Installed():
			add("warn", fmt.Sprintf("%s %s: %s", t.Name, t.Version, t.Problem), strings.Join(t.Brew("upgrade"), " "))
		default:
			add("ok", fmt.Sprintf("%s not installed (needed only for %s)", t.Name, t.NeededFor), t.Install+" when you want it")
		}
	}
	c, err := loadAWS()
	if err != nil {
		add("warn", "aws config: "+err.Error(), "")
		return
	}
	for _, w := range c.Warnings() {
		add("warn", "aws config: "+w, "fix the line it names")
	}
	if profiles := c.Profiles(); len(profiles) > 0 {
		mine := 0
		for _, p := range profiles {
			if p.Owner == aws.OwnerFerrybox {
				mine++
			}
		}
		add("ok", fmt.Sprintf("aws config: %d profiles (%d written by ferrybox)", len(profiles), mine), "")
	}
	for _, p := range c.Profiles() {
		if p.Keys == aws.KeysPlaintext {
			add("warn", fmt.Sprintf("aws profile %s keeps its access keys in plaintext in %s", p.Name, p.KeysFile),
				prog+" aws keys move "+p.Name+" (moves them into the Keychain)")
		}
	}
}

// awsToolPath finds aws and session-manager-plugin for a ProxyCommand (a
// seam for tests).
var awsToolPath = aws.ToolPath

// ssmHostFlags adds hosts add's SSM flags.
func ssmHostFlags(fs *flag.FlagSet) (ssm, profile *string) {
	ssm = fs.String("ssm", "", "reach the host through AWS Session Manager: this `instance` id (i-…) is its HostName, the ProxyCommand runs aws ssm start-session")
	profile = fs.String("aws-profile", "", "the AWS `profile` for -ssm (default: aws's default profile)")
	return ssm, profile
}

// ssmHostOptions are the options of a host reached through SSM: HostName
// the instance, ProxyCommand aws ssm start-session (AWS-StartSSHSession).
// set is what the other flags set: an address or jump host of its own
// cannot be combined with it.
func ssmHostOptions(instance, profile string, set []sshm.Option) ([]sshm.Option, error) {
	if err := sshm.ValidInstanceID(instance); err != nil {
		return nil, err
	}
	for _, o := range set {
		switch strings.ToLower(o.Keyword) {
		case "hostname", "proxyjump", "proxycommand":
			return nil, fmt.Errorf("-ssm sets HostName and ProxyCommand; leave out %s", o.Keyword)
		}
	}
	pc, err := aws.SSMProxyCommand(awsToolPath("aws"), awsToolPath("session-manager-plugin"), profile)
	if err != nil {
		return nil, err
	}
	return []sshm.Option{{Keyword: "HostName", Args: []string{instance}}, {Keyword: "ProxyCommand", Args: []string{pc}}}, nil
}

// ssmEditWarning warns when an edit sets HostName or ProxyJump on a host
// reached through SSM (its HostName is an instance id): that breaks the
// ProxyCommand, which connects to %h through Session Manager.
func ssmEditWarning(stderr io.Writer, h sshm.Host, set []sshm.Option) {
	if sshm.ValidInstanceID(h.HostName) != nil {
		return
	}
	for _, o := range set {
		if k := strings.ToLower(o.Keyword); k == "hostname" || k == "proxyjump" {
			fmt.Fprintf(stderr, "warning: %s reaches instance %s through SSM; a new %s stops that (its ProxyCommand connects to %%h through Session Manager)\n", h.Name, h.HostName, o.Keyword)
		}
	}
}
