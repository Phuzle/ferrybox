package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/docker"
)

var dockerAlertCommands = []command{
	{"show", "say what happened, and what to do: show <id>", dockerAlertShow},
	{"snooze", "do not tell of an alert for a time: snooze <id> 1h|tomorrow|always", dockerAlertSnooze},
	{"wake", "tell of a snoozed alert again: wake <id>", dockerAlertWake},
	{"settings", "show or change what is told, and the quiet hours", dockerAlertSettings},
}

// dockerAlerts lists them, or does one of dockerAlertCommands.
func dockerAlerts(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		for _, c := range dockerAlertCommands {
			if c.name == args[0] {
				return c.run(args[1:], stdout, stderr)
			}
		}
		if !strings.HasPrefix(args[0], "-") {
			fmt.Fprintf(stderr, prog+" docker alerts: unknown command %q\n", args[0])
			return exitUsage
		}
	}
	fs := newFlagSet("docker alerts", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	n := fs.Int("n", 10, "how `many` that are over (0 to 1000)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+fs.Name()+" [-n many] [-json]\n       "+fs.Name()+" <command>")
		fmt.Fprintln(stderr, "What is wrong with Docker and its containers, and what was.")
		fmt.Fprintln(stderr)
		writeCommands(stderr, dockerAlertCommands)
		fmt.Fprintln(stderr)
		fs.PrintDefaults()
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "%s: unexpected argument %q\n", fs.Name(), fs.Arg(0))
		return exitUsage
	}
	var l docker.AlertList
	if err := dockerAlertDo(http.MethodGet, fmt.Sprintf("?ended=%d", *n), nil, &l); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, l)
	}
	writeAlerts(stdout, l, time.Now())
	return exitOK
}

func dockerAlertDo(method, rest string, in, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return dockerDo(ctx, method, "/v1/docker/alerts"+rest, in, out)
}

func writeAlerts(w io.Writer, l docker.AlertList, now time.Time) {
	switch {
	case len(l.Open) == 0 && l.Waiting == 0 && (l.Health == docker.Healthy || l.Health == docker.Stopped):
		fmt.Fprintln(w, "Nothing is wrong.")
	case len(l.Open) == 0 && l.Waiting == 0:
		fmt.Fprintln(w, "Nothing is known to be wrong. How Docker is: "+prog+" docker status")
	}
	if len(l.Open) > 0 {
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tSINCE\tWHAT\t")
		for _, a := range l.Open {
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\n", a.ID, shortDuration(now.Sub(a.At)), a.Title, alertSnoozed(a, now))
		}
		tw.Flush()
	}
	if l.Waiting > 0 {
		fmt.Fprintf(w, "%d more about containers, from before Docker stopped answering.\n", l.Waiting)
	}
	if len(l.Ended) > 0 {
		fmt.Fprintln(w, "\nOver:")
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tENDED\tLASTED\tWHAT")
		for _, a := range l.Ended {
			fmt.Fprintf(tw, "%d\t%s ago\t%s\t%s\n", a.ID, shortDuration(now.Sub(*a.Ended)), shortDuration(a.Ended.Sub(a.At)), a.Title)
		}
		tw.Flush()
		if more := l.EndedTotal - len(l.Ended); more > 0 {
			fmt.Fprintf(w, "%d older ones: -n %d\n", more, min(l.EndedTotal, 1000))
		}
	}
	if len(l.Open) > 0 {
		fmt.Fprintf(w, "\nWhat to do: %s docker alerts show %d\n", prog, l.Open[0].ID)
	}
}

func alertSnoozed(a docker.Alert, now time.Time) string {
	switch s := a.Snoozed; {
	case s == nil:
		return ""
	case s.Always:
		return "never told"
	case s.Until != nil:
		return "snoozed until " + alertTime(*s.Until, now)
	}
	return ""
}

func alertTime(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if t.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return t.Format("15:04")
	}
	return t.Format("2006-01-02 15:04")
}

func dockerAlertShow(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker alerts show", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	pos, code, ok := syncArgs(fs, args, "[-json] <id>", 1, 1, stderr)
	if !ok {
		return code
	}
	var d docker.AlertDetail
	if err := dockerAlertDo(http.MethodGet, "/"+url.PathEscape(pos[0]), nil, &d); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, d)
	}
	writeAlert(stdout, d, time.Now())
	return exitOK
}

func writeAlert(w io.Writer, d docker.AlertDetail, now time.Time) {
	fmt.Fprintf(w, "%s\n%s\n", d.Title, d.Body)
	if d.Ended != nil {
		fmt.Fprintf(w, "Over since %s, after %s.\n", alertTime(*d.Ended, now), shortDuration(d.Ended.Sub(d.At)))
	} else {
		fmt.Fprintf(w, "Since %s, %s ago.\n", alertTime(d.At, now), shortDuration(now.Sub(d.At)))
	}
	if d.Waiting {
		fmt.Fprintln(w, "Docker does not answer, so nobody knows whether it goes on.")
	}
	if s := alertSnoozed(d.Alert, now); s != "" {
		fmt.Fprintln(w, strings.ToUpper(s[:1])+s[1:]+".")
	}
	head := func(s string) { fmt.Fprintln(w, "\n"+s) }
	if len(d.Steps) > 0 {
		head("What happened")
		for _, s := range d.Steps {
			fmt.Fprintf(w, "  %s  %s\n", alertTime(s.At, now), s.Text)
		}
	}
	if len(d.Killed) > 0 {
		head("What the kernel ended (from its own log)")
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		for _, k := range d.Killed {
			in := k.Container
			if in == "" {
				in = "no container"
			}
			if k.Gone {
				in += " (removed since)"
			}
			fmt.Fprintf(tw, "  %s\t%s, process %d\t%s\n", in, k.Process, k.PID, dockerBytes(k.Memory))
		}
		tw.Flush()
	}
	if d.Kernel == "unread" {
		head("The kernel's own log could not be read, so what it ended is not known.")
	}
	if len(d.Growing) > 0 {
		head("What was growing (measured, not proof)")
		for _, g := range d.Growing {
			limit := "no limit"
			if g.Limit > 0 {
				limit = "a limit of " + dockerBytes(g.Limit)
			}
			fmt.Fprintf(w, "  %s, from %s to %s in %s, with %s\n", g.Container, dockerBytes(g.From), dockerBytes(g.To), shortDuration(g.Until.Sub(g.Since)), limit)
		}
	}
	if len(d.Possibly) > 0 {
		head("Possibly because of this")
		for _, p := range d.Possibly {
			fmt.Fprintf(w, "  %s ended %d s later with exit code %d\n", p.Container, p.Seconds, p.Exit)
		}
	}
	if len(d.Facts) > 0 {
		fmt.Fprintln(w)
		for _, f := range d.Facts {
			fmt.Fprintf(w, "%s: %s\n", f.Label, f.Text)
		}
	}
	if d.Output != nil {
		head(d.Output.Title)
		for line := range strings.Lines(d.Output.Text) {
			fmt.Fprintln(w, "  "+strings.TrimSuffix(line, "\n"))
		}
	}
	if len(d.Todo) > 0 {
		head("What to do")
		for _, t := range d.Todo {
			fmt.Fprintln(w, "  "+t.Text)
			if t.Why != "" {
				fmt.Fprintln(w, "    "+t.Why)
			}
			if c := alertCommand(t); c != "" {
				fmt.Fprintln(w, "    $ "+c)
			}
		}
	}
}

// alertCommand is an advice as a command.
func alertCommand(t docker.AlertTodo) string {
	if t.Fix == nil {
		return t.Command
	}
	name := t.Fix.Container
	switch t.Fix.Do {
	case docker.FixLimits:
		return prog + " docker limits -m <memory> " + name
	case docker.FixRestart:
		return prog + " docker restart " + name
	case docker.FixLogs:
		return prog + " docker logs " + name
	case docker.FixCleanup, docker.FixRules, docker.FixRepair:
		return prog + " docker " + t.Fix.Do
	}
	return ""
}

func dockerAlertSnooze(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker alerts snooze", stderr)
	return dockerAlertChange(fs, args, "[-json] <id> <time>\n\nThe time is like 1h or 2d, \"tomorrow\", or \"always\" for this kind of alert and\nthis container. The alert stays in the list.\n", 2, stdout, stderr)
}

func dockerAlertWake(args []string, stdout, stderr io.Writer) int {
	return dockerAlertChange(newFlagSet("docker alerts wake", stderr), args, "[-json] <id>", 1, stdout, stderr)
}

func dockerAlertChange(fs *flag.FlagSet, args []string, usage string, n int, stdout, stderr io.Writer) int {
	asJSON := fs.Bool("json", false, "print the alert after it as JSON")
	pos, code, ok := syncArgs(fs, args, usage, n, n, stderr)
	if !ok {
		return code
	}
	rest, in := "/wake", any(nil)
	if n == 2 {
		rest, in = "/snooze", docker.SnoozeRequest{For: pos[1]}
	}
	var a docker.Alert
	if err := dockerAlertDo(http.MethodPost, "/"+url.PathEscape(pos[0])+rest, in, &a); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, a)
	}
	s := alertSnoozed(a, time.Now())
	switch {
	case s == "":
		s = "no longer snoozed"
	case a.Snoozed.Always:
		s = "never told again for " + a.Container
	}
	fmt.Fprintf(stdout, "%s: %s.\n", a.Title, s)
	return exitOK
}

func dockerAlertSettings(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker alerts settings", stderr)
	on := fs.String("on", "", "tell of these `kinds`, with commas between")
	off := fs.String("off", "", "do not tell of these `kinds`; they stay in the list")
	quiet := fs.String("quiet", "", "quiet `hours` like 22:00-08:00, or off")
	urgent := fs.String("urgent", "", "`yes` or no: tell of urgent ones in quiet hours too")
	asJSON := fs.Bool("json", false, "print JSON")
	if _, code, ok := syncArgs(fs, args, "[-on kinds] [-off kinds] [-quiet hours] [-urgent yes|no] [-json]\n\nWithout a flag it shows them.\n", 0, 0, stderr); !ok {
		return code
	}
	bad := func(err error) int {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	}
	kinds, hours := map[string]bool{}, map[string]any{}
	for list, v := range map[*string]bool{on: true, off: false} {
		for k := range strings.SplitSeq(*list, ",") {
			if k = strings.TrimSpace(k); k == "" {
				continue
			}
			if _, twice := kinds[k]; twice {
				return bad(fmt.Errorf("%s cannot be on and off", k))
			}
			kinds[k] = v
		}
	}
	switch from, to, ok := strings.Cut(*quiet, "-"); {
	case *quiet == "":
	case *quiet == "off":
		hours["on"] = false
	case !ok:
		return bad(errors.New("-quiet takes hours like 22:00-08:00, or off"))
	default:
		hours["on"], hours["from"], hours["to"] = true, from, to
	}
	switch *urgent {
	case "":
	case "yes", "no":
		hours["urgent"] = *urgent == "yes"
	default:
		return bad(errors.New("-urgent takes yes or no"))
	}
	method, in := http.MethodGet, map[string]any{}
	if len(kinds) > 0 {
		in["kinds"] = kinds
	}
	if len(hours) > 0 {
		in["quiet"] = hours
	}
	var body any
	if len(in) > 0 {
		method, body = http.MethodPut, in
	}
	var s docker.AlertSettings
	if err := dockerAlertDo(method, "/settings", body, &s); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, s)
	}
	writeAlertSettings(stdout, s)
	return exitOK
}

func writeAlertSettings(w io.Writer, s docker.AlertSettings) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KIND\tTOLD\tWHAT")
	for _, k := range docker.AlertKinds {
		told := "no"
		if s.Kinds[k.ID] {
			told = "yes"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", k.ID, told, k.Title)
	}
	tw.Flush()
	quiet := "Quiet hours: off"
	if q := s.Quiet; q != nil && q.On {
		quiet = "Quiet hours: " + q.From + " to " + q.To + ", urgent ones are told anyway"
		if !q.Urgent {
			quiet = "Quiet hours: " + q.From + " to " + q.To + ", urgent ones wait too"
		}
	}
	fmt.Fprintln(w, "\n"+quiet)
	for _, m := range s.Muted {
		title := m.Kind
		if i := slices.IndexFunc(docker.AlertKinds, func(k docker.AlertKind) bool { return k.ID == m.Kind }); i >= 0 {
			title = docker.AlertKinds[i].Title
		}
		fmt.Fprintf(w, "Never told: %s, for %s\n", title, m.Container)
	}
}
