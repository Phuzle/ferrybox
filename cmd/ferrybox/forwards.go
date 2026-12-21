package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

var forwardsCommands = []command{
	{"ls", "list saved forwards and how each is doing", forwardsList},
	{"add", "save a forward: add <host> -L|-R|-D <spec>", forwardsAdd},
	{"rm", "stop and delete a forward", forwardsRemove},
	{"on", "switch a forward on", func(a []string, o, e io.Writer) int { return forwardsSwitch("on", a, o, e) }},
	{"off", "switch a forward off", func(a []string, o, e io.Writer) int { return forwardsSwitch("off", a, o, e) }},
	{"profile", "run an SSM forward as another AWS profile: profile <id> <aws-profile>", forwardsProfile},
	{"log", "show a forward's log: log <id> [-f]", forwardsLog},
}

// forwardsWorkspace is the -workspace flag of `ferrybox forwards`.
var forwardsWorkspace string

func runForwards(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("forwards", stderr)
	fs.StringVar(&forwardsWorkspace, "workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	help := func(w io.Writer) {
		fmt.Fprintln(w, "Usage: "+prog+" forwards [-workspace dir] <command> [flags]")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Saved port forwards run in the background while "+prog+" serve runs, and come back")
		fmt.Fprintln(w, "when the network does.")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Commands:")
		writeCommands(w, forwardsCommands)
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Examples:")
		fmt.Fprintln(w, "  "+prog+" forwards add db -L 5432:localhost:5432   this Mac's 5432 to the server's 5432")
		fmt.Fprintln(w, "  "+prog+" forwards add web -R 8080:localhost:3000  the server's 8080 to this Mac's 3000")
		fmt.Fprintln(w, "  "+prog+" forwards add jump -D 1080                a SOCKS proxy on this Mac's 1080")
	}
	fs.Usage = func() { help(stderr) }
	forwardsWorkspace = ""
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	args = fs.Args()
	if len(args) == 0 {
		help(stderr)
		return exitUsage
	}
	if args[0] == "help" {
		help(stdout)
		return exitOK
	}
	for _, c := range forwardsCommands {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, prog+" forwards: unknown command %q\n", args[0])
	return exitUsage
}

// forwardsClient talks to the running daemon; offline, when it is not
// running, opens the database instead (changes apply when it starts).
type forwardsClient struct {
	c       *api.Client
	ws      daemon.Workspace
	offline *sshm.ForwardStore
	closeDB func()
}

func openForwards(ctx context.Context) (*forwardsClient, error) {
	ws, err := daemon.ResolveWorkspace(forwardsWorkspace)
	if err != nil {
		return nil, err
	}
	fc := &forwardsClient{c: api.NewSocketClient(ws.SocketPath()), ws: ws, closeDB: func() {}}
	_, err = fc.c.Status(ctx)
	if err == nil {
		return fc, nil
	}
	if !errors.Is(err, api.ErrNotRunning) {
		return nil, err
	}
	d, err := db.Open(ctx, ws.Dir)
	if err != nil {
		return nil, err
	}
	fc.offline, fc.closeDB = sshm.NewForwardStore(d.DB), func() { d.Close() }
	return fc, nil
}

func (fc *forwardsClient) note(w io.Writer) {
	if fc.offline != nil {
		fmt.Fprintln(w, "ferrybox is not running: saved; enabled forwards start with "+prog+" serve.")
	}
}

// withForwards opens the client, runs f and reports its error.
func withForwards(stderr io.Writer, name string, f func(context.Context, *forwardsClient) error) int {
	ctx := context.Background()
	fc, err := openForwards(ctx)
	if err == nil {
		defer fc.closeDB()
		err = f(ctx, fc)
	}
	if err != nil {
		fmt.Fprintf(stderr, prog+" forwards %s: %v\n", name, err)
		return exitError
	}
	return exitOK
}

func forwardsList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("forwards ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" forwards ls: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	return withForwards(stderr, "ls", func(ctx context.Context, fc *forwardsClient) error {
		var list []sshm.ForwardStatus
		if fc.offline != nil {
			saved, err := fc.offline.List(ctx)
			if err != nil {
				return err
			}
			for _, f := range saved {
				st := sshm.ForwardStatus{Forward: f, State: sshm.StateOff}
				if f.Enabled {
					st.State = sshm.StateNotRunning
				}
				list = append(list, st)
			}
		} else {
			var resp sshm.ForwardsResponse
			if err := fc.c.Do(ctx, http.MethodGet, "/v1/forwards", nil, &resp); err != nil {
				return err
			}
			list = resp.Forwards
		}
		if *asJSON {
			if list == nil {
				list = []sshm.ForwardStatus{}
			}
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(list)
		}
		if len(list) == 0 {
			fmt.Fprintln(stdout, `No saved forwards. Add one with "`+prog+` forwards add <host> -L 8080:localhost:80".`)
			return nil
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tHOST\tFORWARD\tSTATE\tSINCE\tRETRIES\tLAST ERROR")
		for _, f := range list {
			since := "-"
			if f.Since != "" {
				since = ago(f.Since)
			}
			lastErr := f.LastError
			if len(lastErr) > 70 {
				lastErr = lastErr[:67] + "..."
			}
			spec := f.String()
			if f.Public {
				spec += " (public)"
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%d\t%s\n", f.ID, f.Host, spec, f.State, since, f.Retries, lastErr)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		for _, f := range list {
			if f.State == sshm.StateWaiting {
				fmt.Fprintf(stdout, "\nForward %d waits for you: ssh asked a question. Answer it with \""+prog+" prompts\".\n", f.ID)
			}
			if f.Warning != "" {
				fmt.Fprintf(stdout, "\nwarning: forward %d: %s\n", f.ID, f.Warning)
			}
			if f.State == sshm.StateNeedsAWSSignIn {
				profile := f.Host
				if f.Via == sshm.ViaKubectl {
					profile = f.AWSProfile
				}
				fmt.Fprintf(stdout, "\nForward %d needs an AWS sign-in for profile %s (aws sso login --profile %s).\n", f.ID, dash(profile), dash(profile))
			}
			if f.State == sshm.StateNotAllowed {
				fmt.Fprintf(stdout, "\nForward %d is not allowed by AWS. %s\n", f.ID, f.LastError)
				fmt.Fprint(stdout, notAllowedHint(f.ID))
			}
			if f.State == sshm.StateNeedsTool {
				fmt.Fprintf(stdout, "\nForward %d cannot start: %s\n", f.ID, needsToolHint(f))
			}
		}
		return nil
	})
}

// ago formats an RFC 3339 time as a short age: 5m, 3h, 2d.
func ago(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return ts
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func forwardsAdd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("forwards add", stderr)
	l := fs.String("L", "", "`[bind:]port:host:hostport`: a port here to an address seen from the server")
	r := fs.String("R", "", "`[bind:]port:host:hostport`: a port on the server to an address seen from here")
	d := fs.String("D", "", "`[bind:]port`: a SOCKS proxy here that connects from the server")
	off := fs.Bool("off", false, "save it switched off")
	public := fs.Bool("public", false, "allow a bind address other machines can reach (0.0.0.0, *, a LAN address)")
	ssm := fs.String("ssm", "", "run it through AWS Session Manager via this `instance` (i-…); <host> is then the AWS profile, -L only")
	kubeCtx := fs.String("kube", "", "run it as kubectl port-forward in this kubeconfig `context`: add -kube <context> [-n ns] svc/<name>|pod/<name> LOCAL:REMOTE")
	namespace := fs.String("n", "", "the `namespace` of a -kube forward (default: the context's)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" forwards add <host> -L|-R|-D <spec> [-off] [-public]")
		fmt.Fprintln(stderr, "       "+prog+" forwards add <aws-profile> -ssm i-… -L <spec> [-off]")
		fmt.Fprintln(stderr, "       "+prog+" forwards add -kube <context> [-n namespace] svc/<name>|pod/<name> LOCAL:REMOTE [-off]")
		fs.PrintDefaults()
	}
	if kubeArg(args) {
		pos, code, ok := parseAnyOrder(fs, args)
		if !ok {
			return code
		}
		if len(pos) != 2 || *kubeCtx == "" || *l != "" || *r != "" || *d != "" || *ssm != "" || *public {
			fs.Usage()
			return exitUsage
		}
		req := sshm.AddForwardRequest{Via: sshm.ViaKubectl, Host: *kubeCtx, Kind: "L", Namespace: *namespace, Resource: pos[0], Spec: pos[1], Off: *off}
		if _, err := req.Parse(); err != nil {
			fmt.Fprintf(stderr, prog+" forwards add: %v\n", err)
			return exitUsage
		}
		return withForwards(stderr, "add", func(ctx context.Context, fc *forwardsClient) error {
			_, err := saveForward(ctx, fc, req, stdout, stderr)
			return err
		})
	}
	// The host may come before or after the flags.
	var host string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		host, args = args[0], args[1:]
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if host == "" && fs.NArg() == 1 {
		host = fs.Arg(0)
	} else if fs.NArg() > 0 || *namespace != "" {
		fs.Usage()
		return exitUsage
	}
	var kind, spec string
	n := 0
	for k, v := range map[string]string{"L": *l, "R": *r, "D": *d} {
		if v != "" {
			kind, spec = k, v
			n++
		}
	}
	if host == "" || n != 1 {
		fs.Usage()
		return exitUsage
	}
	req := sshm.AddForwardRequest{Host: host, Kind: kind, Spec: spec, Off: *off, Public: *public}
	if *ssm != "" {
		req.Via, req.Instance = sshm.ViaSSM, *ssm
	}
	return withForwards(stderr, "add", func(ctx context.Context, fc *forwardsClient) error {
		_, err := saveForward(ctx, fc, req, stdout, stderr)
		return err
	})
}

// kubeArg reports whether args ask for a kubectl forward (-kube).
func kubeArg(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		a = strings.TrimPrefix(a, "-")
		if a == "-kube" || a == "kube" || strings.HasPrefix(a, "kube=") || strings.HasPrefix(a, "-kube=") {
			return true
		}
	}
	return false
}

// saveForward saves req through the daemon (or, when it is not running,
// straight into the store) and says so.
func saveForward(ctx context.Context, fc *forwardsClient, req sshm.AddForwardRequest, stdout, stderr io.Writer) (sshm.Forward, error) {
	if fc.offline != nil {
		f, err := req.Parse()
		if err != nil {
			return f, err
		}
		if f, err = fc.offline.Add(ctx, f); err != nil {
			return f, err
		}
		fmt.Fprintf(stdout, "Saved forward %d: %s %s\n", f.ID, f.Host, f)
		fc.note(stdout)
		return f, nil
	}
	var resp sshm.AddForwardResponse
	if err := fc.c.Do(ctx, http.MethodPost, "/v1/forwards", req, &resp); err != nil {
		return sshm.Forward{}, err
	}
	fmt.Fprintf(stdout, "Saved forward %d: %s %s (%s)\n", resp.Forward.ID, resp.Forward.Host, resp.Forward.String(), resp.Forward.State)
	if resp.Warning != "" {
		fmt.Fprintf(stderr, "warning: %s; the forward starts once it is free\n", resp.Warning)
	}
	return resp.Forward.Forward, nil
}

// oneID parses a subcommand that takes exactly one forward id.
func oneID(name string, args []string, stderr io.Writer) (int64, int, bool) {
	fs := newFlagSet("forwards "+name, stderr)
	fs.Usage = func() { fmt.Fprintf(stderr, "Usage: "+prog+" forwards %s <id>\n", name) }
	if code, ok := parse(fs, args); !ok {
		return 0, code, false
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 0, exitUsage, false
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id < 1 {
		fmt.Fprintf(stderr, prog+" forwards %s: %q is not a forward id (see "+prog+" forwards ls)\n", name, fs.Arg(0))
		return 0, exitUsage, false
	}
	return id, exitOK, true
}

func forwardsRemove(args []string, stdout, stderr io.Writer) int {
	id, code, ok := oneID("rm", args, stderr)
	if !ok {
		return code
	}
	return withForwards(stderr, "rm", func(ctx context.Context, fc *forwardsClient) error {
		var err error
		if fc.offline != nil {
			err = fc.offline.Remove(ctx, id)
		} else {
			err = fc.c.Do(ctx, http.MethodDelete, "/v1/forwards/"+strconv.FormatInt(id, 10), nil, nil)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Deleted forward %d.\n", id)
		return nil
	})
}

func forwardsSwitch(name string, args []string, stdout, stderr io.Writer) int {
	id, code, ok := oneID(name, args, stderr)
	if !ok {
		return code
	}
	return withForwards(stderr, name, func(ctx context.Context, fc *forwardsClient) error {
		if fc.offline != nil {
			f, err := fc.offline.SetEnabled(ctx, id, name == "on")
			if err != nil {
				return err
			}
			fmt.Fprintf(stdout, "Forward %d (%s %s) is %s.\n", f.ID, f.Host, f, name)
			fc.note(stdout)
			return nil
		}
		var f sshm.ForwardStatus
		if err := fc.c.Do(ctx, http.MethodPost, "/v1/forwards/"+strconv.FormatInt(id, 10)+"/"+name, nil, &f); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Forward %d (%s %s) is %s: %s.\n", f.ID, f.Host, f.String(), name, f.State)
		return nil
	})
}

// needsToolHint says which program a forward needs and how to go on.
func needsToolHint(f sshm.ForwardStatus) string {
	tool, install := f.NeedsTool, f.Install
	if tool == "" {
		tool, install = sshm.SSMPlugin, sshm.SSMPluginInstall
	}
	return fmt.Sprintf("%s is not installed. Install it with: %s\nthen try again (%s forwards on %d); ferrybox does not retry it until then.\n", tool, install, prog, f.ID)
}

// notAllowedHint says how to go on with a forward AWS refused.
func notAllowedHint(id int64) string {
	return fmt.Sprintf("ferrybox does not retry it. Run it as another profile (%s forwards profile %d <aws-profile>),\n"+
		"or switch it on again once its role allows it (%s forwards on %d).\n", prog, id, prog, id)
}

func forwardsProfile(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("forwards profile", stderr)
	fs.Usage = func() { fmt.Fprintln(stderr, "Usage: "+prog+" forwards profile <id> <aws-profile>") }
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() != 2 {
		fs.Usage()
		return exitUsage
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id < 1 {
		fmt.Fprintf(stderr, prog+" forwards profile: %q is not a forward id (see "+prog+" forwards ls)\n", fs.Arg(0))
		return exitUsage
	}
	if err := sshm.ValidAWSProfile(fs.Arg(1)); err != nil {
		fmt.Fprintf(stderr, prog+" forwards profile: %v\n", err)
		return exitUsage
	}
	code := exitOK
	if c := withForwards(stderr, "profile", func(ctx context.Context, fc *forwardsClient) error {
		f, err := setForwardProfile(ctx, fc, id, fs.Arg(1), stdout)
		if err != nil || fc.offline != nil || !f.Enabled {
			return err
		}
		code = reportTunnel(waitForward(ctx, fc.statuses, id, tunnelWait), stdout, stderr)
		return nil
	}); c != exitOK {
		return c
	}
	return code
}

// setForwardProfile runs SSM forward id as profile.
func setForwardProfile(ctx context.Context, fc *forwardsClient, id int64, profile string, stdout io.Writer) (sshm.Forward, error) {
	if fc.offline != nil {
		f, err := fc.offline.SetProfile(ctx, id, profile)
		if err != nil {
			return f, err
		}
		fmt.Fprintf(stdout, "Forward %d now runs as AWS profile %s.\n", id, profile)
		fc.note(stdout)
		return f, nil
	}
	var st sshm.ForwardStatus
	if err := fc.c.Do(ctx, http.MethodPost, "/v1/forwards/"+strconv.FormatInt(id, 10)+"/profile", sshm.SetProfileRequest{Profile: profile}, &st); err != nil {
		return sshm.Forward{}, err
	}
	fmt.Fprintf(stdout, "Forward %d now runs as AWS profile %s.\n", id, profile)
	return st.Forward, nil
}

// statuses lists the forwards with their states from the daemon, or (not
// running) as saved.
func (fc *forwardsClient) statuses(ctx context.Context) ([]sshm.ForwardStatus, error) {
	if fc.offline != nil {
		saved, err := fc.offline.List(ctx)
		var out []sshm.ForwardStatus
		for _, f := range saved {
			out = append(out, sshm.ForwardStatus{Forward: f, State: sshm.StateNotRunning})
		}
		return out, err
	}
	var resp sshm.ForwardsResponse
	err := fc.c.Do(ctx, http.MethodGet, "/v1/forwards", nil, &resp)
	return resp.Forwards, err
}

// tunnelWait is how long the CLI waits for a new SSM forward to connect or
// fail (a seam for tests).
var tunnelWait = 20 * time.Second

// waitForward polls forward id until it is no longer starting, or for at
// most wait; it returns the last status seen (State "" if none).
func waitForward(ctx context.Context, list func(context.Context) ([]sshm.ForwardStatus, error), id int64, wait time.Duration) sshm.ForwardStatus {
	deadline := time.Now().Add(wait)
	var last sshm.ForwardStatus
	for {
		if all, err := list(ctx); err == nil {
			for _, f := range all {
				if f.ID == id {
					last = f
				}
			}
		}
		if last.State != "" && last.State != sshm.StateStarting {
			return last
		}
		if !time.Now().Before(deadline) {
			return last
		}
		select {
		case <-ctx.Done():
			return last
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// reportTunnel says how a new SSM forward is doing: an exit code of 1 when
// AWS refused it.
func reportTunnel(f sshm.ForwardStatus, stdout, stderr io.Writer) int {
	switch f.State {
	case sshm.StateConnected:
		fmt.Fprintln(stdout, "Connected.")
	case sshm.StateNotAllowed:
		fmt.Fprintln(stderr, f.LastError)
		fmt.Fprint(stderr, notAllowedHint(f.ID))
		return exitError
	case sshm.StateNeedsTool:
		fmt.Fprint(stderr, "It cannot start: "+needsToolHint(f))
		return exitError
	case sshm.StateNeedsAWSSignIn:
		fmt.Fprintf(stderr, "It needs an AWS sign-in for profile %s (aws sso login --profile %s); it starts once you sign in.\n", f.Host, f.Host)
	case sshm.StateStarting:
		fmt.Fprintln(stdout, "Still starting; "+prog+" forwards ls shows how it is doing.")
	case "":
	default:
		msg := "Not connected yet (" + f.State + ")"
		if f.LastError != "" {
			msg += ": " + f.LastError
		}
		fmt.Fprintln(stderr, msg+". ferrybox keeps trying; "+prog+" forwards ls shows how it is doing.")
	}
	return exitOK
}
