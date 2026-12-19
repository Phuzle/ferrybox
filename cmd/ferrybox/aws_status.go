package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/ns"
)

func awsSessions() (*aws.Sessions, error) {
	a, err := awsCLI()
	if err != nil {
		return nil, err
	}
	return &aws.Sessions{Paths: a.Paths, AWSPath: a.Path}, nil
}

// awsStatus is `fbx aws status`: each profile's identity and expiries,
// asked of aws now.
func awsStatus(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws status", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws status [-json] [profile]")
		fmt.Fprintln(stderr, "Checks each profile with aws sts get-caller-identity (aws renews an SSO token if it")
		fmt.Fprintln(stderr, "can) and shows when its sign-in and role session expire.")
		fs.PrintDefaults()
	}
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) > 1 {
		fs.Usage()
		return exitUsage
	}
	only := ""
	if len(pos) == 1 {
		only = pos[0]
	}
	s, err := awsSessions()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws status: %v\n", err)
		return exitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	st, err := s.Status(ctx, only, aws.Refresh)
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws status: %v\n", err)
		return exitError
	}
	if *asJSON {
		if st.Profiles == nil {
			st.Profiles = []aws.ProfileStatus{}
		}
		return printJSON(stdout, stderr, st)
	}
	if len(st.Profiles) == 0 {
		fmt.Fprintln(stdout, "No AWS profiles.")
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PROFILE\tSTATE\tACCOUNT\tROLE\tSIGN-IN\tROLE SESSION")
	signIn := map[string]bool{}
	for _, p := range st.Profiles {
		name := p.Profile
		if p.Default {
			name += " *"
		}
		state := "ok"
		switch {
		case p.NeedsSignIn:
			state = "sign in"
			if p.SSOSession != "" {
				signIn[p.SSOSession] = true
			}
		case !p.Healthy:
			state = "error"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", name, state, dash(p.Account), dash(p.Role),
			countdown(p.SignInExpiresIn), countdown(p.RoleExpiresIn))
	}
	tw.Flush()
	for _, p := range st.Profiles {
		if !p.Healthy && !p.NeedsSignIn && p.Error != "" && p.Kind != aws.KindOther {
			fmt.Fprintf(stderr, "%s: %s\n", p.Profile, p.Error)
		}
	}
	for _, p := range st.Profiles {
		if p.SSOSession != "" && signIn[p.SSOSession] {
			fmt.Fprintf(stderr, "Sign in again with: "+prog+" aws login %s\n", p.SSOSession)
			delete(signIn, p.SSOSession)
		}
	}
	return exitOK
}

// countdown shows seconds left as "1h05m", "expired" or "-".
func countdown(secs *int64) string {
	if secs == nil {
		return "-"
	}
	if *secs <= 0 {
		return "expired"
	}
	d := time.Duration(*secs) * time.Second
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd%02dh", int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour))
	case d >= time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d/time.Hour), int(d%time.Hour/time.Minute))
	}
	return fmt.Sprintf("%dm", int((d+time.Minute-1)/time.Minute))
}

// awsEnv is `fbx aws env`: the line that sets AWS_PROFILE, for
// eval "$(fbx aws env)".
func awsEnv(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws env", stderr)
	profile := fs.String("profile", "", "the profile (default: the one set with "+prog+" aws default)")
	csh := fs.Bool("c", false, "print csh commands")
	sh := fs.Bool("s", false, "print sh commands (the default)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws env [-profile name] [-s | -c]")
		fmt.Fprintln(stderr, `Prints the line that sets AWS_PROFILE, e.g. eval "$(`+prog+` aws env)".`)
		fs.PrintDefaults()
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 || *csh && *sh {
		fs.Usage()
		return exitUsage
	}
	p, err := aws.DefaultPaths()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws env: %v\n", err)
		return exitError
	}
	name := *profile
	if name == "" {
		set, err := p.LoadSettings()
		if err != nil {
			fmt.Fprintf(stderr, prog+" aws env: %v\n", err)
			return exitError
		}
		name = set.DefaultProfile
	}
	if name == "" {
		fmt.Fprintln(stderr, prog+" aws env: no default profile; pick one with: "+prog+" aws default <profile>")
		return exitError
	}
	if c, err := aws.Load(p); err == nil {
		if _, ok := c.Profile(name); !ok {
			fmt.Fprintf(stderr, prog+" aws env: warning: no AWS profile %s\n", name)
		}
	}
	line, err := aws.EnvLines(name, *csh)
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws env: %v\n", err)
		return exitError
	}
	fmt.Fprint(stdout, line)
	return exitOK
}

// awsDefault is `fbx aws default [profile | -clear]`: shows or sets the
// profile `fbx aws env` prints, and the alert's lead time.
func awsDefault(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws default", stderr)
	clearIt := fs.Bool("clear", false, "forget the default profile")
	warn := fs.Duration("warn", 0, "alert this long before a sign-in expires (e.g. 15m; -1m: no early alert)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws default [profile | -clear] [-warn 15m]")
		fmt.Fprintln(stderr, "Shows or sets the profile new shells use (eval \"$("+prog+" aws env)\"). It is kept in")
		fmt.Fprintln(stderr, "~/.aws/"+ns.Name()+"/settings.json; ~/.aws/config is not changed.")
		fs.PrintDefaults()
	}
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if len(pos) > 1 || len(pos) == 1 && *clearIt {
		fs.Usage()
		return exitUsage
	}
	c, err := loadAWS()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws default: %v\n", err)
		return exitError
	}
	set, err := c.Paths.LoadSettings()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws default: %v\n", err)
		return exitError
	}
	if len(pos) == 0 && !*clearIt && !given["warn"] {
		if set.DefaultProfile == "" {
			fmt.Fprintln(stdout, "No default profile.")
		} else {
			fmt.Fprintln(stdout, set.DefaultProfile)
		}
		if w := set.Warn(); w > 0 {
			fmt.Fprintf(stderr, "Sign-in alerts: %v before expiry, and at expiry.\n", w)
		} else {
			fmt.Fprintln(stderr, "Sign-in alerts: at expiry only.")
		}
		return exitOK
	}
	switch {
	case *clearIt:
		set.DefaultProfile = ""
	case len(pos) == 1:
		if _, ok := c.Profile(pos[0]); !ok {
			fmt.Fprintf(stderr, prog+" aws default: no AWS profile %s\n", pos[0])
			return exitError
		}
		set.DefaultProfile = pos[0]
	}
	if given["warn"] {
		switch {
		case *warn < 0:
			set.WarnMinutes = -1
		case *warn < time.Minute:
			fmt.Fprintln(stderr, prog+" aws default: -warn: at least 1m (or negative for none)")
			return exitUsage
		default:
			set.WarnMinutes = int(*warn / time.Minute)
		}
	}
	if err := c.Paths.SaveSettings(set); err != nil {
		fmt.Fprintf(stderr, prog+" aws default: %v\n", err)
		return exitError
	}
	if set.DefaultProfile != "" {
		fmt.Fprintf(stderr, "Default profile: %s. New shells use it with eval \"$(%s aws env)\".\n", set.DefaultProfile, prog)
	}
	return exitOK
}
