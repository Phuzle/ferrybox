package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"text/tabwriter"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

// awsWorkspace is the daemon's workspace for the commands that ask it (a
// seam for tests; "" is the default one).
var awsWorkspace string

// awsDaemon is a client of the running daemon, or an error saying to start
// it: deleting an SSO session and reverting a change switch tunnels, which
// the daemon runs.
func awsDaemon(ctx context.Context) (*api.Client, error) {
	ws, err := daemon.ResolveWorkspace(awsWorkspace)
	if err != nil {
		return nil, err
	}
	c := api.NewSocketClient(ws.SocketPath())
	if _, err := c.Status(ctx); err != nil {
		if errors.Is(err, api.ErrNotRunning) {
			return nil, errors.New("ferrybox is not running; start it (" + prog + " serve, or " + prog + " setup) and try again")
		}
		return nil, err
	}
	return c, nil
}

func printNotices(w io.Writer, title string, ns []aws.Notice) {
	if len(ns) == 0 {
		return
	}
	fmt.Fprintln(w, title)
	for _, n := range ns {
		fmt.Fprintln(w, "  - "+n.Message)
		for _, it := range n.Items {
			fmt.Fprintln(w, "      "+it)
		}
	}
}

// awsSSODelete is `fbx aws sso delete <name> [-y]`.
func awsSSODelete(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws sso delete", stderr)
	yes := fs.Bool("y", false, "do not ask")
	fs.StringVar(&awsWorkspace, "workspace", "", "the daemon's workspace `dir`")
	defer func() { awsWorkspace = "" }()
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws sso delete [-y] <name>")
		return exitUsage
	}
	name := pos[0]
	ctx := context.Background()
	c, err := awsDaemon(ctx)
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws sso delete: %v\n", err)
		return exitError
	}
	path := "/v1/aws/sso/" + url.PathEscape(name)
	var p aws.DeletePreview
	if err := c.Get(ctx, path+"/delete", &p); err != nil {
		fmt.Fprintf(stderr, prog+" aws sso delete: %v\n", err)
		return exitError
	}
	fmt.Fprintf(stderr, "Delete SSO session %s (%s).\n", p.Session, p.Owner)
	if len(p.Blocked) > 0 {
		printNotices(stderr, "It cannot be deleted now:", p.Blocked)
		for _, b := range p.Blocked {
			if b.Code == aws.BlockSignInRunning {
				fmt.Fprintln(stderr, "Cancel the sign-in with: "+prog+" activity cancel sso-login:"+name)
			}
		}
		return exitError
	}
	printNotices(stderr, "This also:", p.Effects)
	if !*yes && !confirm(stderr, "Delete SSO session "+name+"?") {
		fmt.Fprintln(stderr, "Nothing deleted.")
		return exitOK
	}
	var res aws.DeleteResult
	if err := c.Do(ctx, http.MethodDelete, path, aws.DeleteRequest{Confirm: p.Confirm}, &res); err != nil {
		fmt.Fprintf(stderr, prog+" aws sso delete: %v\n", err)
		return exitError
	}
	fmt.Fprintf(stdout, "Deleted SSO session %s", name)
	if len(res.RemovedProfiles) > 0 {
		fmt.Fprintf(stdout, " and its profiles %s", strings.Join(res.RemovedProfiles, ", "))
	}
	fmt.Fprintln(stdout, ".")
	if len(res.StoppedForwards) > 0 {
		fmt.Fprintf(stdout, "Switched off %d tunnel(s); give them another profile with %s forwards profile.\n", len(res.StoppedForwards), prog)
	}
	if res.SignedOut {
		fmt.Fprintln(stdout, "Signed out on this machine.")
	}
	if res.Backup != "" {
		fmt.Fprintf(stdout, "The old config is in %s.\n", res.Backup)
	}
	if res.History != "" {
		fmt.Fprintf(stdout, "Undo it with: %s aws revert %s\n", prog, res.History)
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(stderr, "warning: "+w)
	}
	return exitOK
}

// awsHistory is `fbx aws history [-json]`: read from the files, no daemon
// needed.
func awsHistory(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws history", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" aws history: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	p, err := aws.DefaultPaths()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws history: %v\n", err)
		return exitError
	}
	list, err := p.History()
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws history: %v\n", err)
		return exitError
	}
	if *asJSON {
		return printJSON(stdout, stderr, aws.HistoryList{File: p.ConfigPath(), Entries: list})
	}
	if len(list) == 0 {
		fmt.Fprintf(stdout, "ferrybox has not changed %s or %s yet.\n", p.ConfigPath(), p.CredentialsPath())
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tTIME\tACTION\tSUMMARY")
	for _, e := range list {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", e.ID, e.Time.Local().Format("2006-01-02 15:04"), e.Action, e.Summary)
	}
	tw.Flush()
	fmt.Fprintf(stderr, "Undo one with %s aws revert <id>.\n", prog)
	return exitOK
}

func printSectionChanges(w io.Writer, changes []aws.SectionChange) {
	verbs := map[string]string{aws.Added: "Restored", aws.Removed: "Removed", aws.Changed: "Changed"}
	for _, c := range changes {
		fmt.Fprintf(w, "  - %s %s\n", verbs[c.Change], c.Label())
		if c.Change != aws.Changed {
			continue
		}
		for _, f := range c.Fields {
			switch {
			case f.From == "":
				fmt.Fprintf(w, "      %s: set to %s\n", f.Key, f.To)
			case f.To == "":
				fmt.Fprintf(w, "      %s: removed (was %s)\n", f.Key, f.From)
			default:
				fmt.Fprintf(w, "      %s: %s -> %s\n", f.Key, f.From, f.To)
			}
		}
	}
}

// awsRevert is `fbx aws revert <id> [-y] [-no-tunnels]`.
func awsRevert(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws revert", stderr)
	yes := fs.Bool("y", false, "do not ask (later changes it undoes too are accepted)")
	noTunnels := fs.Bool("no-tunnels", false, "leave the tunnels the change switched off as they are")
	fs.StringVar(&awsWorkspace, "workspace", "", "the daemon's workspace `dir`")
	defer func() { awsWorkspace = "" }()
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws revert [-y] [-no-tunnels] <id>   (ids: "+prog+" aws history)")
		return exitUsage
	}
	id := pos[0]
	if err := aws.ValidHistoryID(id); err != nil {
		fmt.Fprintf(stderr, prog+" aws revert: %v\n", err)
		return exitUsage
	}
	ctx := context.Background()
	c, err := awsDaemon(ctx)
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws revert: %v\n", err)
		return exitError
	}
	path := "/v1/aws/config/history/" + id + "/revert"
	var p aws.RevertPreview
	if err := c.Get(ctx, path, &p); err != nil {
		fmt.Fprintf(stderr, prog+" aws revert: %v\n", err)
		return exitError
	}
	fmt.Fprintf(stderr, "Revert “%s” (%s).\n", p.Entry.Summary, p.Entry.Time.Local().Format("2006-01-02 15:04"))
	if p.Unavailable != "" {
		fmt.Fprintf(stderr, prog+" aws revert: %s\n", p.Unavailable)
		return exitError
	}
	if len(p.Changes) == 0 {
		fmt.Fprintln(stderr, "The file is already as it was before this change.")
	} else {
		fmt.Fprintln(stderr, "In "+p.Entry.File+":")
		printSectionChanges(stderr, p.Changes)
	}
	for _, t := range p.Tunnels {
		switch {
		case t.Restore && !*noTunnels:
			fmt.Fprintf(stderr, "  - Switch tunnel %s back on (profile %s)\n", t.Title, t.Profile)
		case !t.Restore:
			fmt.Fprintf(stderr, "  - Tunnel %s stays off: %s\n", t.Title, t.Reason)
		}
	}
	for _, s := range p.CannotUndo {
		fmt.Fprintln(stderr, "Cannot be undone: "+s)
	}
	for _, s := range p.Notes {
		fmt.Fprintln(stderr, "Note: "+s)
	}
	for _, cf := range p.Conflicts {
		fmt.Fprintln(stderr, "Warning: "+cf.Message)
	}
	if !*yes {
		q := "Revert this change?"
		if len(p.Conflicts) > 0 {
			q = "Revert this change, losing the later changes above?"
		}
		if !confirm(stderr, q) {
			fmt.Fprintln(stderr, "Nothing changed.")
			return exitOK
		}
	}
	var res aws.RevertResult
	req := aws.RevertRequest{Confirm: p.Confirm, RestoreForwards: !*noTunnels, Acknowledge: len(p.Conflicts) > 0}
	if err := c.Do(ctx, http.MethodPost, path, req, &res); err != nil {
		fmt.Fprintf(stderr, prog+" aws revert: %v\n", err)
		return exitError
	}
	fmt.Fprintln(stdout, res.Summary)
	if n := len(res.RestoredForwards); n > 0 {
		fmt.Fprintf(stdout, "Switched %d tunnel(s) back on.\n", n)
	}
	if res.Backup != "" {
		fmt.Fprintf(stdout, "The file from before the revert is in %s.\n", res.Backup)
	}
	if res.History != "" {
		fmt.Fprintf(stdout, "Undo the revert with: %s aws revert %s\n", prog, res.History)
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(stderr, "warning: "+w)
	}
	return exitOK
}
