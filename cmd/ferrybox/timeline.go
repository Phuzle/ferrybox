package main

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
)

func timelineKinds() string {
	names := make([]string, len(history.Kinds))
	for i, k := range history.Kinds {
		names[i] = string(k)
	}
	return strings.Join(names, ",")
}

func runTimeline(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("timeline", stderr)
	workspace := fs.String("workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	kind := fs.String("kind", "", "only these `kinds`, with commas between: "+timelineKinds())
	object := fs.String("object", "", "only what happened to this `name`: a host, app/job, key or sign-in")
	problems := fs.Bool("problems", false, "only what went wrong")
	n := fs.Int("n", 30, "how many `lines` (1 to 200)")
	asJSON := fs.Bool("json", false, "print JSON")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" timeline [-kind backup,host] [-object name] [-problems] [-n lines] [-json]")
		fmt.Fprintln(stderr, "What happened, newest first: backups, restores, tunnels, hosts, sign-ins, keys and")
		fmt.Fprintln(stderr, "changes, for up to 90 days. What runs now is in "+prog+" activity.")
		fmt.Fprintln(stderr, "\nFlags:")
		fs.PrintDefaults()
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" timeline: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, prog+" timeline: %v\n", err)
		return exitError
	}
	ws, err := daemon.ResolveWorkspace(*workspace)
	if err != nil {
		return fail(err)
	}
	q := url.Values{"limit": {strconv.Itoa(*n)}}
	if *kind != "" {
		q.Set("kind", *kind)
	}
	if *object != "" {
		q.Set("object", *object)
	}
	if *problems {
		q.Set("problems", "1")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var tl history.Timeline
	if err := api.NewSocketClient(ws.SocketPath()).Get(ctx, "/v1/timeline?"+q.Encode(), &tl); err != nil {
		return fail(err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, tl)
	}
	writeTimeline(stdout, tl)
	return exitOK
}

// writeTimeline prints the lines as a table, in this machine's time zone.
func writeTimeline(w io.Writer, tl history.Timeline) {
	if len(tl.Events) == 0 {
		fmt.Fprintln(w, "Nothing yet.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "WHEN\tRESULT\tKIND\tWHAT\t")
	for _, e := range tl.Events {
		what := e.Object + ": " + e.Text
		if e.Detail != "" {
			what += " (" + e.Detail + ")"
		}
		if e.Count > 1 {
			what += fmt.Sprintf(", %d times since %s", e.Count, e.First.Local().Format("2 Jan 15:04"))
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t\n", e.At.Local().Format("2 Jan 15:04"), e.Result, e.Kind, what)
	}
	tw.Flush()
}
