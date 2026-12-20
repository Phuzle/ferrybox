package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

var activityCommands = []command{
	{"ls", "list what runs in the background, and what ended in the last minutes", activityList},
	{"cancel", "cancel a sign-in or a login check: cancel <id>", activityAction(activity.Cancel)},
	{"stop", "switch a tunnel or forward off: stop <id>", activityAction(activity.Stop)},
	{"retry", "try again now: retry <id>", activityAction(activity.Retry)},
	{"dismiss", "hide something that ended: dismiss <id>", activityAction(activity.Dismiss)},
}

var activityWorkspace string

func runActivity(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("activity", stderr)
	fs.StringVar(&activityWorkspace, "workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" activity [-workspace dir] [ls | cancel | stop | retry | dismiss] ...")
		fmt.Fprintln(stderr, "What "+prog+" serve is doing in the background: AWS sign-ins, tunnels and forwards,")
		fmt.Fprintln(stderr, "login checks and AWS profile checks. What ended stays listed for 10 minutes.")
		writeCommands(stderr, activityCommands)
	}
	activityWorkspace = ""
	if code, ok := parse(fs, args); !ok {
		return code
	}
	args = fs.Args()
	if len(args) == 0 {
		return activityList(nil, stdout, stderr)
	}
	for _, c := range activityCommands {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, prog+" activity: unknown command %q\n", args[0])
	return exitUsage
}

func activityClient() (*api.Client, error) {
	ws, err := daemon.ResolveWorkspace(activityWorkspace)
	if err != nil {
		return nil, err
	}
	return api.NewSocketClient(ws.SocketPath()), nil
}

func activityFail(stderr io.Writer, name string, err error) int {
	fmt.Fprintf(stderr, prog+" activity %s: %v\n", name, err)
	return exitError
}

func activityList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("activity ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" activity ls: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	c, err := activityClient()
	if err != nil {
		return activityFail(stderr, "ls", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp activity.Response
	if err := c.Get(ctx, "/v1/activity", &resp); err != nil {
		return activityFail(stderr, "ls", err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, resp)
	}
	writeActivity(stdout, resp, time.Now())
	return exitOK
}

// writeActivity prints the list as a table.
func writeActivity(w io.Writer, resp activity.Response, now time.Time) {
	if len(resp.Items) == 0 {
		fmt.Fprintln(w, "Nothing is running in the background.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATE\tFOR\tWHAT\tDETAIL\tACTIONS")
	for _, it := range resp.Items {
		since := it.Started
		if it.State.Finished() {
			since = it.Updated
		}
		age := "-"
		if !since.IsZero() {
			age = shortDuration(now.Sub(since))
			if it.State.Finished() {
				age += " ago"
			}
		}
		detail := strings.Join(strings.Fields(it.Detail), " ")
		if len(detail) > 70 {
			detail = detail[:67] + "..."
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", it.ID, it.State, age, it.Title, dash(detail), dash(strings.Join(it.Actions, ",")))
	}
	tw.Flush()
}

// shortDuration is d as "40s", "12m", "3h" or "2d".
func shortDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", max(0, int(d.Seconds())))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// activityAction is a subcommand that runs action on one item.
func activityAction(action string) func([]string, io.Writer, io.Writer) int {
	return func(args []string, stdout, stderr io.Writer) int {
		fs := newFlagSet("activity "+action, stderr)
		if code, ok := parse(fs, args); !ok {
			return code
		}
		if fs.NArg() != 1 {
			fmt.Fprintf(stderr, "Usage: %s activity %s <id>   (ids are in %s activity ls)\n", prog, action, prog)
			return exitUsage
		}
		id := fs.Arg(0)
		c, err := activityClient()
		if err != nil {
			return activityFail(stderr, action, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var resp activity.Response
		if err := c.Do(ctx, http.MethodPost, "/v1/activity/"+url.PathEscape(id)+"/"+action, nil, &resp); err != nil {
			return activityFail(stderr, action, err)
		}
		fmt.Fprintf(stdout, "%s: %s.\n", id, map[string]string{
			activity.Cancel: "cancelled", activity.Stop: "stopped", activity.Retry: "trying again", activity.Dismiss: "dismissed",
		}[action])
		return exitOK
	}
}
