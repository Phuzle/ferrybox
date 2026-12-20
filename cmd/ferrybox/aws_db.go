package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// awsCopy puts text on the clipboard (pbcopy, wl-copy or xclip), passing it
// on stdin, never in arguments. A seam for tests.
var awsCopy = func(text string) error {
	var argv []string
	switch runtime.GOOS {
	case "darwin":
		argv = []string{"pbcopy"}
	case "linux":
		if p, err := exec.LookPath("wl-copy"); err == nil {
			argv = []string{p}
		} else if p, err := exec.LookPath("xclip"); err == nil {
			argv = []string{p, "-selection", "clipboard"}
		}
	}
	if argv == nil {
		return errors.New("no clipboard tool (pbcopy, wl-copy or xclip)")
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = strings.NewReader(text)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %v: %s", argv[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

func awsDB(args []string, stdout, stderr io.Writer) int {
	usage := func(w io.Writer) {
		fmt.Fprintln(w, "Usage: "+prog+" aws db ls [-json] [-region r] <profile>")
		fmt.Fprintln(w, "       "+prog+" aws db tunnels [-json] [-region r] <profile> <db>")
		fmt.Fprintln(w, "       "+prog+" aws db tunnel [-via i-…] [-port n] [-aws-profile p] [-off] [-region r] <profile> <db>")
		fmt.Fprintln(w, "       "+prog+" aws db token [-user u] [-copy] [-region r] <profile> <db>")
		fmt.Fprintln(w, "       "+prog+" aws db url [-docker] [-region r] <profile> <db>")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "RDS and Aurora databases: list them, tunnel to one through an instance Session Manager")
		fmt.Fprintln(w, "reaches (a forward, like "+prog+" forwards add -ssm), and make an IAM sign-in token, which")
		fmt.Fprintln(w, "ferrybox never keeps. A tunnel runs as <profile> unless -aws-profile names another (the")
		fmt.Fprintln(w, "listing profile may be read-only): its role needs ssm:StartSession on the instance and on the")
		fmt.Fprintln(w, "document AWS-StartPortForwardingSessionToRemoteHost. url prints the connection URL for the")
		fmt.Fprintln(w, "open tunnel (-docker: from a container, through "+aws.DockerHost+").")
	}
	if len(args) == 0 {
		usage(stderr)
		return exitUsage
	}
	switch args[0] {
	case "ls":
		return awsDBList(args[1:], stdout, stderr)
	case "tunnels":
		return awsDBTunnels(args[1:], stdout, stderr)
	case "tunnel":
		return awsDBTunnel(args[1:], stdout, stderr)
	case "token":
		return awsDBToken(args[1:], stdout, stderr)
	case "url":
		return awsDBURL(args[1:], stdout, stderr)
	case "help", "-h", "-help", "--help":
		usage(stdout)
		return exitOK
	}
	fmt.Fprintf(stderr, prog+" aws db: unknown command %q\n", args[0])
	return exitUsage
}

func awsDBList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws db ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	region := fs.String("region", "", "the region (default: the profile's)")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws db ls [-json] [-region r] <profile>")
		return exitUsage
	}
	a, err := awsCLI()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws db ls: %v\n", err)
		return exitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dbs, err := a.Databases(ctx, pos[0], *region)
	if err != nil {
		return dbFail(stderr, "ls", pos[0], err)
	}
	if *asJSON {
		if dbs == nil {
			dbs = []aws.Database{}
		}
		return printJSON(stdout, stderr, dbs)
	}
	if len(dbs) == 0 {
		fmt.Fprintln(stdout, "No RDS databases in this profile and region.")
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tKIND\tENGINE\tSTATUS\tENDPOINT\tIAM\tVPC")
	for _, d := range dbs {
		id := d.ID
		if d.Cluster != "" {
			id += " (" + d.Cluster + ")"
		}
		endpoint := "-"
		if d.Host != "" {
			endpoint = d.Host + ":" + strconv.Itoa(d.Port)
		}
		iam := "no"
		if d.IAMAuth {
			iam = "yes"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", id, d.Kind, strings.TrimSpace(d.Engine+" "+d.EngineVersion), d.Status, endpoint, iam, dash(d.VPC))
	}
	tw.Flush()
	return exitOK
}

// dbFail prints err, with a hint when the sign-in is gone.
func dbFail(stderr io.Writer, name, profile string, err error) int {
	fmt.Fprintf(stderr, prog+" aws db %s: %v\n", name, err)
	if errors.Is(err, aws.ErrSignedOut) {
		fmt.Fprintln(stderr, "Sign in again ("+prog+" aws status "+profile+" says how), then retry.")
	}
	return exitError
}

// findDB lists the profile's databases and picks id.
func findDB(ctx context.Context, a *aws.CLI, profile, region, id string) (aws.Database, error) {
	if err := aws.ValidDBID(id); err != nil {
		return aws.Database{}, err
	}
	dbs, err := a.Databases(ctx, profile, region)
	if err != nil {
		return aws.Database{}, err
	}
	d, ok := aws.FindDatabase(dbs, id)
	if !ok {
		return aws.Database{}, fmt.Errorf("no database %s in this profile and region (%s aws db ls %s)", id, prog, profile)
	}
	return d, nil
}

// dbTunnelsFor lists the instances to tunnel to db through.
func dbTunnelsFor(ctx context.Context, a *aws.CLI, profile, region, id string) (aws.Database, []aws.Instance, error) {
	d, err := findDB(ctx, a, profile, region, id)
	if err != nil {
		return d, nil, err
	}
	ins, err := a.SSMInstances(ctx, profile, region, d.VPC)
	return d, ins, err
}

func printInstances(w io.Writer, ins []aws.Instance) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "INSTANCE\tNAME\tVPC\tPRIVATE IP\tSAME VPC")
	for _, i := range ins {
		same := "no"
		if i.SameVPC {
			same = "yes"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", i.ID, dash(i.Name), dash(i.VPC), dash(i.PrivateIP), same)
	}
	tw.Flush()
}

func awsDBTunnels(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws db tunnels", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	region := fs.String("region", "", "the region (default: the profile's)")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 2 {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws db tunnels [-json] [-region r] <profile> <db>")
		return exitUsage
	}
	a, err := awsCLI()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws db tunnels: %v\n", err)
		return exitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	d, ins, err := dbTunnelsFor(ctx, a, pos[0], *region, pos[1])
	if err != nil {
		return dbFail(stderr, "tunnels", pos[0], err)
	}
	if *asJSON {
		if ins == nil {
			ins = []aws.Instance{}
		}
		return printJSON(stdout, stderr, aws.TunnelsResponse{Database: d, Instances: ins})
	}
	if len(ins) == 0 {
		fmt.Fprintln(stdout, "No running instance with an online SSM agent in this profile and region.")
		return exitOK
	}
	printInstances(stdout, ins)
	return exitOK
}

func awsDBTunnel(args []string, stdout, stderr io.Writer) int {
	use := "Usage: " + prog + " aws db tunnel [-via i-…] [-port n] [-aws-profile p] [-off] [-region r] <profile> <db>"
	fs := newFlagSet("aws db tunnel", stderr)
	via := fs.String("via", "", "the `instance` (i-…) to tunnel through (default: the only SSM-reachable one in the database's VPC)")
	port := fs.Int("port", 0, "the local `port` (default: the database's)")
	runAs := fs.String("aws-profile", "", "the AWS `profile` the tunnel runs as (default: <profile>); its role needs ssm:StartSession")
	off := fs.Bool("off", false, "save it switched off")
	region := fs.String("region", "", "the region (default: the profile's)")
	fs.StringVar(&forwardsWorkspace, "workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 2 || *port < 0 || *port > 65535 {
		fmt.Fprintln(stderr, use)
		return exitUsage
	}
	if *via != "" {
		if err := sshm.ValidInstanceID(*via); err != nil {
			fmt.Fprintf(stderr, prog+" aws db tunnel: %v\n", err)
			return exitUsage
		}
	}
	listing, tunnelAs := pos[0], pos[0]
	if *runAs != "" {
		if err := sshm.ValidAWSProfile(*runAs); err != nil {
			fmt.Fprintf(stderr, prog+" aws db tunnel: -aws-profile: %v\n", err)
			return exitUsage
		}
		tunnelAs = *runAs
	}
	cfg, cfgErr := loadAWS()
	if cfgErr == nil && tunnelAs != listing {
		if _, ok := cfg.Profile(tunnelAs); !ok {
			fmt.Fprintf(stderr, prog+" aws db tunnel: no AWS profile %q (%s aws profiles lists them)\n", tunnelAs, prog)
			return exitError
		}
	}
	a, err := awsCLI()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws db tunnel: %v\n", err)
		return exitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	d, ins, err := dbTunnelsFor(ctx, a, listing, *region, pos[1])
	if err != nil {
		return dbFail(stderr, "tunnel", listing, err)
	}
	inst, err := aws.PickTunnel(d, ins, *via)
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws db tunnel: %v\n", err)
		if len(ins) > 0 {
			printInstances(stderr, ins)
		}
		return exitError
	}
	spec, err := aws.TunnelSpec(d, *port)
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws db tunnel: %v\n", err)
		return exitError
	}
	// The daemon runs the forward with its own environment (launchd's has
	// no AWS_REGION), so the forward names the database's region; a
	// profile set to another region is said, not trusted.
	fwdRegion := d.Region()
	if fwdRegion == "" {
		fwdRegion = *region
	}
	if fwdRegion == "" {
		fwdRegion = os.Getenv("AWS_REGION")
	}
	if cfgErr == nil && fwdRegion != "" {
		if p, ok := cfg.Profile(tunnelAs); ok && p.Region != "" && p.Region != fwdRegion {
			fmt.Fprintf(stderr, "%s is in %s, not %s (the profile's region): the tunnel runs in %s.\n", d.ID, fwdRegion, p.Region, fwdRegion)
		}
	}
	req := sshm.AddForwardRequest{Host: tunnelAs, Kind: "L", Spec: spec, Off: *off, Via: sshm.ViaSSM, Instance: inst.ID, Region: fwdRegion}
	code = exitOK
	if c := withForwards(stderr, "add", func(ctx context.Context, fc *forwardsClient) error {
		var f sshm.Forward
		// With -aws-profile, a tunnel to this database (on this port) run as
		// another profile, e.g. one AWS refused, is run as this one instead.
		var existing *sshm.ForwardStatus
		if *runAs != "" {
			var err error
			if existing, err = findTunnel(ctx, fc, d, *port, tunnelAs); err != nil {
				return err
			}
		}
		var err error
		if existing != nil {
			if f, err = setForwardProfile(ctx, fc, existing.ID, tunnelAs, stdout); err != nil {
				return err
			}
		} else if f, err = saveForward(ctx, fc, req, stdout, stderr); err != nil {
			return err
		}
		local := strconv.Itoa(f.BindPort)
		name := inst.ID
		if inst.Name != "" {
			name += " (" + inst.Name + ")"
		}
		if existing != nil {
			name = f.Instance
		}
		fmt.Fprintf(stdout, "Connect to localhost:%s for %s, through %s, as AWS profile %s.\n", local, d.ID, name, tunnelAs)
		if d.IAMAuth {
			fmt.Fprintf(stdout, "Password: an IAM token from %s aws db token %s %s\n", prog, listing, d.ID)
		}
		if fc.offline == nil && f.Enabled {
			code = reportTunnel(waitForward(ctx, fc.statuses, f.ID, tunnelWait), stdout, stderr)
		}
		return nil
	}); c != exitOK {
		return c
	}
	return code
}

// findTunnel returns the saved SSM forward to d (on local port, if not 0)
// that runs as a profile other than profile, if any.
func findTunnel(ctx context.Context, fc *forwardsClient, d aws.Database, port int, profile string) (*sshm.ForwardStatus, error) {
	all, err := fc.statuses(ctx)
	if err != nil {
		return nil, err
	}
	for _, f := range all {
		if f.Via == sshm.ViaSSM && f.TargetHost == d.Host && f.TargetPort == d.Port && (port == 0 || f.BindPort == port) && f.Host != profile {
			return &f, nil
		}
	}
	return nil, nil
}

func awsDBToken(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws db token", stderr)
	user := fs.String("user", "", "the database `user` (default: the master user)")
	copyIt := fs.Bool("copy", false, "copy the token to the clipboard instead of printing it")
	region := fs.String("region", "", "the region to look the database up in (default: the profile's)")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 2 {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws db token [-user u] [-copy] [-region r] <profile> <db>")
		return exitUsage
	}
	if *user != "" {
		if err := aws.ValidDBUser(*user); err != nil {
			fmt.Fprintf(stderr, prog+" aws db token: %v\n", err)
			return exitUsage
		}
	}
	a, err := awsCLI()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws db token: %v\n", err)
		return exitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	d, err := findDB(ctx, a, pos[0], *region, pos[1])
	if err != nil {
		return dbFail(stderr, "token", pos[0], err)
	}
	resp, err := aws.MakeToken(ctx, a, pos[0], d, *user)
	if err != nil {
		return dbFail(stderr, "token", pos[0], err)
	}
	if resp.Warning != "" {
		fmt.Fprintln(stderr, "warning: "+resp.Warning)
	}
	if *copyIt {
		if err := awsCopy(resp.Token); err != nil {
			fmt.Fprintf(stderr, prog+" aws db token: %v\n", err)
			return exitError
		}
		fmt.Fprintf(stderr, "Copied the token for %s on %s:%d (valid 15 minutes).\n", resp.User, resp.Host, resp.Port)
		return exitOK
	}
	fmt.Fprintln(stdout, resp.Token)
	fmt.Fprintf(stderr, "Token for %s on %s:%d, valid 15 minutes. ferrybox did not keep it.\n", resp.User, resp.Host, resp.Port)
	return exitOK
}

// awsDBURL prints the connection URL of a database through its open
// tunnel (T-79): the local port, the master user and database name, TLS
// without the name check (the certificate names the endpoint, not
// localhost) and a password placeholder; -docker for a client in a
// container. stderr says how the database signs in.
func awsDBURL(args []string, stdout, stderr io.Writer) int {
	use := "Usage: " + prog + " aws db url [-docker] [-region r] <profile> <db>"
	fs := newFlagSet("aws db url", stderr)
	docker := fs.Bool("docker", false, "the URL for a client in a Docker container on this machine (host "+aws.DockerHost+")")
	region := fs.String("region", "", "the region to look the database up in (default: the profile's)")
	fs.StringVar(&forwardsWorkspace, "workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 2 {
		fmt.Fprintln(stderr, use)
		return exitUsage
	}
	profile := pos[0]
	a, err := awsCLI()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws db url: %v\n", err)
		return exitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	d, err := findDB(ctx, a, profile, *region, pos[1])
	if err != nil {
		return dbFail(stderr, "url", profile, err)
	}
	fc, err := openForwards(ctx)
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws db url: %v\n", err)
		return exitError
	}
	defer fc.closeDB()
	all, err := fc.statuses(ctx)
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws db url: %v\n", err)
		return exitError
	}
	t, off := openTunnel(all, d, profile)
	if t == nil {
		if off != nil {
			fmt.Fprintf(stderr, prog+" aws db url: the tunnel to %s on localhost:%d is off: switch it on with %s forwards on %d\n", d.ID, off.BindPort, prog, off.ID)
		} else {
			fmt.Fprintf(stderr, prog+" aws db url: no tunnel to %s: open one with %s aws db tunnel %s %s\n", d.ID, prog, profile, d.ID)
		}
		return exitError
	}
	c, err := aws.Connect(d, t.BindPort, *docker)
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws db url: %v\n", err)
		return exitError
	}
	fmt.Fprintln(stdout, c.URL)
	switch {
	case d.IAMAuth && d.IAMToken:
		fmt.Fprintf(stderr, "Password: the database's, or an IAM token from %s aws db token -copy %s %s (valid 15 minutes; give it as the password, not in the URL).\n", prog, profile, d.ID)
	case d.IAMToken:
		fmt.Fprintln(stderr, "Password: the database's own (IAM database authentication is off).")
	default:
		fmt.Fprintf(stderr, "Password: the database's own (%s has no IAM tokens).\n", d.Engine)
	}
	host := "localhost"
	if *docker {
		host = aws.DockerHost
	}
	fmt.Fprintf(stderr, "TLS is on without checking the certificate's name: it names the AWS endpoint, not %s.\n", host)
	switch {
	case fc.offline != nil:
		fmt.Fprintln(stderr, "ferrybox is not running: the tunnel opens when it starts ("+prog+" serve).")
	case t.State != sshm.StateConnected:
		fmt.Fprintf(stderr, "The tunnel is %s right now (%s forwards ls).\n", t.State, prog)
	}
	return exitOK
}

// openTunnel picks the switched-on SSM forward to d: a connected one
// first, then one run as profile. off is a switched-off one, if that is
// all there is.
func openTunnel(all []sshm.ForwardStatus, d aws.Database, profile string) (t, off *sshm.ForwardStatus) {
	rank := func(f sshm.ForwardStatus) int {
		r := 0
		if f.State == sshm.StateConnected {
			r += 2
		}
		if f.Host == profile {
			r++
		}
		return r
	}
	for i := range all {
		f := &all[i]
		if f.Via != sshm.ViaSSM || f.TargetHost != d.Host || f.TargetPort != d.Port || d.Host == "" {
			continue
		}
		if !f.Enabled {
			if off == nil {
				off = f
			}
			continue
		}
		if t == nil || rank(*f) > rank(*t) {
			t = f
		}
	}
	return t, off
}
