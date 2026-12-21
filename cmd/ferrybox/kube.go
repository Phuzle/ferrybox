package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/kube"
)

var kubeCommands = []command{
	{"contexts", "list the kubeconfig's contexts, with health and the AWS profile each needs", kubeContexts},
	{"use", "make a context the current one (kubectl config use-context)", kubeUse},
}

func runKube(args []string, stdout, stderr io.Writer) int {
	help := func(w io.Writer) {
		fmt.Fprintln(w, "Usage: "+prog+" kube <command> [flags]")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Commands:")
		writeCommands(w, kubeCommands)
		fmt.Fprintln(w)
		fmt.Fprintln(w, "ferrybox reads the kubeconfig with kubectl ($KUBECONFIG, else ~/.kube/config). Add an")
		fmt.Fprintln(w, "EKS cluster with "+prog+" aws eks add, and port-forward to a service with")
		fmt.Fprintln(w, prog+" forwards add -kube <context> svc/<name> LOCAL:REMOTE.")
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
	for _, c := range kubeCommands {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, prog+" kube: unknown command %q\n", args[0])
	return exitUsage
}

// kubeChecks bounds the /readyz checks the CLI runs at once.
const kubeChecks = 4

func kubeContexts(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("kube contexts", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	noHealth := fs.Bool("no-health", false, "do not ask each API server for /readyz")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" kube contexts: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	k := kubeTool()
	if k.Path == "" {
		fmt.Fprintf(stderr, prog+" kube contexts: %v\n", kube.ErrNoKubectl)
		return exitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	v, err := k.View(ctx)
	if err != nil {
		fmt.Fprintf(stderr, prog+" kube contexts: %v\n", err)
		return exitError
	}
	if !*noHealth {
		var wg sync.WaitGroup
		sem := make(chan struct{}, kubeChecks)
		for i := range v.Contexts {
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				h := k.Ready(ctx, v.Contexts[i].Name, kube.DefaultCheckTimeout)
				h.Checked = time.Now().UTC()
				v.Contexts[i].Health = h
			}()
		}
		wg.Wait()
	}
	if *asJSON {
		return printJSON(stdout, stderr, v)
	}
	if len(v.Contexts) == 0 {
		fmt.Fprintln(stdout, "No contexts in the kubeconfig. Add an EKS cluster with "+prog+" aws eks add <profile> <cluster>.")
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "CURRENT\tNAME\tCLUSTER\tNAMESPACE\tAWS PROFILE\tHEALTH")
	for _, c := range v.Contexts {
		cur := ""
		if c.Current {
			cur = "*"
		}
		health := c.Health.State
		if c.Health.Error != "" {
			health += ": " + c.Health.Error
		}
		if len(health) > 80 {
			health = health[:77] + "..."
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", cur, c.Name, dash(c.Cluster), dash(c.Namespace), dash(c.Profile), health)
	}
	tw.Flush()
	var out []string
	for _, c := range v.Contexts {
		if c.Health.State == kube.HealthSignedOut && c.Profile != "" {
			out = append(out, c.Profile)
		}
	}
	if len(out) > 0 {
		fmt.Fprintf(stdout, "\nSign in to %s to reach those clusters (%s aws status says how).\n", strings.Join(out, ", "), prog)
	}
	return exitOK
}

func kubeUse(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("kube use", stderr)
	fs.Usage = func() { fmt.Fprintln(stderr, "Usage: "+prog+" kube use <context>") }
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return exitUsage
	}
	name := fs.Arg(0)
	if err := kube.ValidContext(name); err != nil {
		fmt.Fprintf(stderr, prog+" kube use: %v\n", err)
		return exitUsage
	}
	k := kubeTool()
	if k.Path == "" {
		fmt.Fprintf(stderr, prog+" kube use: %v\n", kube.ErrNoKubectl)
		return exitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	v, err := k.View(ctx)
	if err == nil {
		if _, ok := v.Find(name); !ok {
			err = fmt.Errorf("no context %s in the kubeconfig (%s kube contexts lists them)", name, prog)
		}
	}
	if err == nil {
		err = k.UseContext(ctx, name)
	}
	if err != nil {
		fmt.Fprintf(stderr, prog+" kube use: %v\n", err)
		return exitError
	}
	fmt.Fprintf(stdout, "Switched to context %s.\n", name)
	return exitOK
}
