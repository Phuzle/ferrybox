package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/kube"
)

var awsEKSCommands = []command{
	{"ls", "list a profile's EKS clusters and whether each is in the kubeconfig", awsEKSList},
	{"add", "add a cluster to the kubeconfig (aws eks update-kubeconfig, after a backup)", awsEKSAdd},
}

func awsEKS(args []string, stdout, stderr io.Writer) int {
	usage := func(w io.Writer) {
		fmt.Fprintln(w, "Usage: "+prog+" aws eks ls [-json] [-region r] <profile>")
		fmt.Fprintln(w, "       "+prog+" aws eks add [-alias a] [-region r] [-y] <profile> <cluster>")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Commands:")
		writeCommands(w, awsEKSCommands)
		fmt.Fprintln(w)
		fmt.Fprintln(w, "EKS clusters: list them, and add one to the kubeconfig. add backs the kubeconfig up")
		fmt.Fprintln(w, "first (into "+kube.BackupDir("~/.kube/config")+"), then runs aws eks update-kubeconfig.")
		fmt.Fprintln(w, "The kubeconfig is the first file $KUBECONFIG names, else ~/.kube/config. See also "+prog+" kube.")
	}
	if len(args) == 0 {
		usage(stderr)
		return exitUsage
	}
	switch args[0] {
	case "help", "-h", "-help", "--help":
		usage(stdout)
		return exitOK
	}
	for _, c := range awsEKSCommands {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, prog+" aws eks: unknown command %q\n", args[0])
	return exitUsage
}

// kubeTool is kubectl as the CLI runs it: Path "" when it is not
// installed.
func kubeTool() kube.Kubectl {
	k := kube.Kubectl{Env: aws.ToolEnv()}
	if p, err := awsLookPath("kubectl"); err == nil {
		k.Path = p
	}
	return k
}

// eksFail prints err, with a hint when the sign-in is gone.
func eksFail(stderr io.Writer, name, profile string, err error) int {
	fmt.Fprintf(stderr, prog+" aws eks %s: %v\n", name, err)
	if errors.Is(err, aws.ErrSignedOut) {
		fmt.Fprintln(stderr, "Sign in again ("+prog+" aws status "+profile+" says how), then retry.")
	}
	return exitError
}

// eksClusters lists the profile's clusters, each with its context when
// kubectl can read the kubeconfig.
func eksClusters(ctx context.Context, profile, region string) ([]aws.Cluster, error) {
	a, err := awsCLI()
	if err != nil {
		return nil, err
	}
	cs, err := a.Clusters(ctx, profile, region)
	if err != nil {
		return nil, err
	}
	if k := kubeTool(); k.Path != "" {
		if v, err := k.View(ctx); err == nil {
			aws.MatchContexts(cs, v)
		}
	}
	return cs, nil
}

func awsEKSList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws eks ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	region := fs.String("region", "", "the region (default: the profile's)")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws eks ls [-json] [-region r] <profile>")
		return exitUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cs, err := eksClusters(ctx, pos[0], *region)
	if err != nil {
		return eksFail(stderr, "ls", pos[0], err)
	}
	if *asJSON {
		if cs == nil {
			cs = []aws.Cluster{}
		}
		return printJSON(stdout, stderr, cs)
	}
	if len(cs) == 0 {
		fmt.Fprintln(stdout, "No EKS clusters in this profile and region.")
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tVERSION\tSTATUS\tREGION\tIN KUBECONFIG")
	for _, c := range cs {
		in := "no (" + prog + " aws eks add " + pos[0] + " " + c.Name + ")"
		if c.Context != "" {
			in = c.Context
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", c.Name, dash(c.Version), c.Status, dash(c.Region), in)
	}
	tw.Flush()
	return exitOK
}

func awsEKSAdd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws eks add", stderr)
	alias := fs.String("alias", "", "the context's `name` (default: the cluster's ARN)")
	region := fs.String("region", "", "the region to list clusters in (default: the profile's)")
	yes := fs.Bool("y", false, "do not ask")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 2 {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws eks add [-alias a] [-region r] [-y] <profile> <cluster>")
		return exitUsage
	}
	profile, name := pos[0], pos[1]
	err := aws.ValidClusterName(name)
	if err == nil && *alias != "" {
		err = kube.ValidContext(*alias)
	}
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws eks add: %v\n", err)
		return exitUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	a, err := awsCLI()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws eks add: %v\n", err)
		return exitError
	}
	cs, err := a.Clusters(ctx, profile, *region)
	if err != nil {
		return eksFail(stderr, "add", profile, err)
	}
	c, ok := aws.FindCluster(cs, name)
	if !ok {
		fmt.Fprintf(stderr, prog+" aws eks add: no EKS cluster %s in this profile and region (%s aws eks ls %s)\n", name, prog, profile)
		return exitError
	}
	kp, err := kube.DefaultPaths()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws eks add: %v\n", err)
		return exitError
	}
	file := kp.ConfigFile()
	argv := append([]string{"aws"}, aws.KubeconfigArgs(profile, c.Region, name, *alias, file)...)
	fmt.Fprintf(stderr, "This backs up %s into %s, then runs:\n  %s\n", file, kube.BackupDir(file), aws.CommandLine(argv))
	if !*yes && !confirm(stderr, "Go ahead?") {
		fmt.Fprintln(stderr, "Nothing changed.")
		return exitOK
	}
	res, err := aws.AddToKubeconfig(ctx, a, file, profile, c, *alias, awsNow())
	if err != nil {
		return eksFail(stderr, "add", profile, err)
	}
	if res.Output != "" {
		fmt.Fprintln(stdout, res.Output)
	}
	if res.Backup != "" {
		fmt.Fprintf(stdout, "The old kubeconfig is in %s.\n", res.Backup)
	}
	fmt.Fprintf(stdout, "Context %s is the current one now (%s kube contexts lists them).\n", res.Context, prog)
	return exitOK
}
