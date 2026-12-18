package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"text/tabwriter"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	syncstore "github.com/Phuzle/ferrybox/internal/sync/store"
)

var tenantsCommands = []struct {
	name    string
	summary string
	run     func(args []string, stdout, stderr io.Writer) int
}{
	{"add", "add a tenant (an app that pushes backups) and show its token once", tenantsAdd},
	{"ls", "list tenants and what they store", tenantsList},
	{"token", "make a new token for a tenant; the old one stops working", tenantsToken},
	{"disable", "refuse a tenant's pushes and reads (its data stays)", func(a []string, o, e io.Writer) int { return tenantsSwitch("disable", a, o, e) }},
	{"enable", "accept a disabled tenant again", func(a []string, o, e io.Writer) int { return tenantsSwitch("enable", a, o, e) }},
	{"keys", "list, rotate and delete the keys receipts are signed with", tenantsKeys},
}

// tenantsWorkspace is the -workspace flag of `ferrybox tenants`.
var tenantsWorkspace string

func runTenants(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("tenants", stderr)
	fs.StringVar(&tenantsWorkspace, "workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	help := func(w io.Writer) {
		fmt.Fprintln(w, "Usage: ferrybox tenants [-workspace dir] <command> [flags]")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Commands:")
		for _, c := range tenantsCommands {
			fmt.Fprintf(w, "  %-7s  %s\n", c.name, c.summary)
		}
		fmt.Fprintln(w)
		fmt.Fprintln(w, "  -workspace dir  the workspace (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	}
	fs.Usage = func() { help(stderr) }
	tenantsWorkspace = ""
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
	for _, c := range tenantsCommands {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, "ferrybox tenants: unknown command %q\n", args[0])
	return exitUsage
}

// withTenants opens the workspace's sync store (tenants only: no secret
// store) and runs f with it.
func withTenants(stderr io.Writer, name string, f func(context.Context, daemon.Workspace, *syncstore.Store) error) int {
	ctx := context.Background()
	ws, err := daemon.ResolveWorkspace(tenantsWorkspace)
	if err == nil {
		var d *db.DB
		if d, err = db.Open(ctx, ws.Dir); err == nil {
			defer d.Close()
			var st *syncstore.Store
			if st, err = syncstore.Open(syncstore.Options{Dir: filepath.Join(ws.Dir, "sync"), DB: d}); err == nil {
				err = f(ctx, ws, st)
			}
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "ferrybox tenants %s: %v\n", name, err)
		return exitError
	}
	return exitOK
}

// oneName parses a subcommand that takes exactly one tenant name.
func oneName(name string, args []string, stderr io.Writer) (string, int, bool) {
	fs := newFlagSet("tenants "+name, stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: ferrybox tenants %s <tenant>\n", name)
	}
	if code, ok := parse(fs, args); !ok {
		return "", code, false
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return "", exitUsage, false
	}
	return fs.Arg(0), exitOK, true
}

func tenantsAdd(args []string, stdout, stderr io.Writer) int {
	name, code, ok := oneName("add", args, stderr)
	if !ok {
		return code
	}
	return withTenants(stderr, "add", func(ctx context.Context, ws daemon.Workspace, st *syncstore.Store) error {
		token, err := st.AddTenant(ctx, name)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Added tenant %s.\n\n", name)
		printToken(ctx, stdout, ws, st, token)
		return nil
	})
}

func tenantsToken(args []string, stdout, stderr io.Writer) int {
	name, code, ok := oneName("token", args, stderr)
	if !ok {
		return code
	}
	return withTenants(stderr, "token", func(ctx context.Context, ws daemon.Workspace, st *syncstore.Store) error {
		token, err := st.ResetToken(ctx, name)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Made a new token for %s; the old one no longer works.\n\n", name)
		printToken(ctx, stdout, ws, st, token)
		return nil
	})
}

// printToken shows a token once, with what a client needs next to it.
func printToken(ctx context.Context, w io.Writer, ws daemon.Workspace, st *syncstore.Store, token string) {
	fmt.Fprintln(w, "Token (shown only now; ferrybox keeps a hash of it):")
	fmt.Fprintf(w, "  %s\n\n", token)
	fmt.Fprintln(w, "Put it in the client's configuration or a secret manager, not on a command line.")
	addr := daemon.DefaultPushAddr
	if cfg, err := daemon.LoadConfig(ws.ConfigPath()); err == nil {
		addr = cfg.PushAddr
	}
	fmt.Fprintf(w, "Push URL:      http://%s (from another machine, use HTTPS through a tunnel)\n", pushURLHost(addr))
	keys, err := st.ReceiptKeys(ctx)
	switch {
	case err != nil || len(keys) == 0:
		fmt.Fprintln(w, "Receipt keys:  none yet; ferrybox serve makes one when it starts.")
	default:
		for i, k := range keys {
			label := "Receipt keys:"
			if i > 0 {
				label = ""
			}
			fmt.Fprintf(w, "%-14s %s (%s)\n", label, k.Key, k.Status)
		}
	}
}

func tenantsList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("tenants ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "ferrybox tenants ls: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	return withTenants(stderr, "ls", func(ctx context.Context, _ daemon.Workspace, st *syncstore.Store) error {
		ts, err := st.Tenants(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			if ts == nil {
				ts = []syncstore.Tenant{}
			}
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(ts)
		}
		if len(ts) == 0 {
			fmt.Fprintln(stdout, `No tenants yet. Add one with "ferrybox tenants add <name>".`)
			return nil
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tJOBS\tSNAPSHOTS\tBLOBS\tSTORED\tTOKEN SINCE\tSTATUS")
		for _, t := range ts {
			status := "enabled"
			if t.Disabled {
				status = "disabled"
			}
			since := t.TokenCreated
			if since == "" {
				since = "-"
			}
			fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%s\t%s\t%s\n", t.Name, t.Jobs, t.Snapshots, t.Blobs,
				sizeText(t.StoredBytes), since, status)
		}
		return tw.Flush()
	})
}

// sizeText formats n bytes as 512 B, 1.5 KiB, 3.2 GiB.
func sizeText(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	f := float64(n)
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB"}
	i := -1
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}

// pushURLHost turns the address the push API listens on into one a client
// on this machine can use: a wildcard host becomes 127.0.0.1 (or [::1]).
func pushURLHost(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return net.JoinHostPort(host, port)
}

func tenantsSwitch(name string, args []string, stdout, stderr io.Writer) int {
	tenant, code, ok := oneName(name, args, stderr)
	if !ok {
		return code
	}
	return withTenants(stderr, name, func(ctx context.Context, _ daemon.Workspace, st *syncstore.Store) error {
		if err := st.SetTenantDisabled(ctx, tenant, name == "disable"); err != nil {
			return err
		}
		if name == "disable" {
			fmt.Fprintf(stdout, "Disabled %s: its pushes and reads are refused (403); its snapshots stay and retention still runs.\n", tenant)
		} else {
			fmt.Fprintf(stdout, "Enabled %s.\n", tenant)
		}
		return nil
	})
}

func tenantsKeys(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("tenants keys", stderr)
	asJSON := fs.Bool("json", false, "print JSON (ls)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: ferrybox tenants keys [ls] [-json] | rotate | rm <key>")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Receipts are signed with every key listed. rotate makes a new active key; the old")
		fmt.Fprintln(stderr, "one is retired but still signs, so clients keep verifying until they have the new")
		fmt.Fprintln(stderr, "key. rm deletes a retired key: its signature is gone from every receipt from then on.")
		fs.PrintDefaults()
	}
	pos, code, ok := parseMixed(fs, args)
	if !ok {
		return code
	}
	sub := "ls"
	if len(pos) > 0 {
		sub, pos = pos[0], pos[1:]
	}
	if (sub == "rm") != (len(pos) == 1) || len(pos) > 1 || (sub != "ls" && sub != "rotate" && sub != "rm") {
		fs.Usage()
		return exitUsage
	}
	return withSync(stderr, "tenants keys "+sub, tenantsWorkspace, sub != "ls", func(ctx context.Context, e *syncEnv) error {
		switch sub {
		case "rotate":
			k, err := e.st.RotateReceiptKey(ctx)
			if err != nil {
				return err
			}
			fmt.Fprintf(stdout, "New active receipt key: %s\n", k.Key)
			fmt.Fprintln(stdout, "Give it to push clients (receiptKeys); pull clients get it at their next run.")
			fmt.Fprintln(stdout, `Then delete the old key with "ferrybox tenants keys rm <key>".`)
			return nil
		case "rm":
			if err := e.st.DeleteReceiptKey(ctx, pos[0]); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "Deleted receipt key %s.\n", pos[0])
			return nil
		}
		keys, err := e.st.ReceiptKeys(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			if keys == nil {
				keys = []syncstore.ReceiptKey{}
			}
			return encodeJSON(stdout, keys)
		}
		if len(keys) == 0 {
			fmt.Fprintln(stdout, "No receipt keys yet; ferrybox serve makes one when it starts.")
			return nil
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "KEY\tSTATUS\tCREATED")
		for _, k := range keys {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", k.Key, k.Status, k.Created)
		}
		return tw.Flush()
	})
}
