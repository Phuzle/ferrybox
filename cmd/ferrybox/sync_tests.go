package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/setup"
	"github.com/Phuzle/ferrybox/internal/sync/drill"
	"github.com/Phuzle/ferrybox/internal/sync/drill/sqlitecheck"
)

var syncTestsCommands = []command{
	{"ls", "list test restores, newest first: ls [app[/job]]", syncTestsList},
	{"show", "show one, with its databases and tables: show <id>", syncTestsShow},
	{"cancel", "cancel the one that runs: cancel <id>", syncTestsCancel},
	{"schedule", "show or set how often apps are tested: schedule [app off|each|week|month]", syncTestsSchedule},
}

// databaseChecker starts this same program to open a backup's databases.
func databaseChecker() *sqlitecheck.Checker {
	exe, err := setup.Self()
	if err != nil {
		exe = "" // each test says that it cannot start
	}
	return &sqlitecheck.Checker{Program: exe, Args: []string{sqlitecheck.Command}}
}

// testRef reads <app>[/<job>][@<tag>].
func testRef(s string) (app, job, tag string, err error) {
	ref, tag, hasTag := strings.Cut(s, "@")
	app, job, hasJob := strings.Cut(ref, "/")
	if app == "" || hasJob && job == "" || hasTag && (tag == "" || !hasJob) {
		return "", "", "", fmt.Errorf("%q is not <app>, <app>/<job> or <app>/<job>@<tag>", s)
	}
	if tag == "latest" {
		tag = ""
	}
	return app, job, tag, nil
}

type testAnswer struct {
	Test drill.Test `json:"test"`
}

func syncTest(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync test", stderr)
	detach := fs.Bool("d", false, "do not follow it")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	pos, code, ok := syncArgs(fs, args, "<app>[/<job>[@<tag>]] [-d] [-json]", 1, 1, stderr)
	if !ok {
		return code
	}
	app, job, tag, err := testRef(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	}
	var a testAnswer
	if err := syncCall(http.MethodPost, "/v1/sync/tests", map[string]string{"tenant": app, "job": job, "tag": tag}, &a); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *detach {
		if *asJSON {
			return printJSON(stdout, stderr, a.Test)
		}
		fmt.Fprintf(stdout, "Started test %d. How it goes: %s sync tests show %d\n", a.Test.ID, prog, a.Test.ID)
		return exitOK
	}
	ctx, stop := logFollowContext()
	defer stop()
	path := "/v1/sync/tests/" + strconv.FormatInt(a.Test.ID, 10)
	step, waiting, cancelled := 0, false, false
	if !*asJSON {
		fmt.Fprintf(stdout, "Testing %s/%s@%s\n", a.Test.Tenant, a.Test.Job, a.Test.Tag)
	}
	for {
		if err := syncCall(http.MethodGet, path, nil, &a); err != nil {
			return syncFail(fs, stderr, err)
		}
		t := a.Test
		if !*asJSON {
			for ; step < t.Step && step < len(t.Steps); step++ {
				fmt.Fprintln(stdout, t.Steps[step].Title)
			}
			if now := t.Progress != nil && t.Progress.Waiting; now != waiting {
				if waiting = now; now {
					fmt.Fprintln(stdout, "Waiting for a backup to finish")
				}
			}
		}
		if t.State != drill.StateRunning {
			if *asJSON {
				if code := printJSON(stdout, stderr, t); code != exitOK {
					return code
				}
			} else {
				fmt.Fprintln(stdout)
				printTest(stdout, t)
			}
			if t.State != drill.StateDone || t.Result == drill.Failed {
				return exitError
			}
			return exitOK
		}
		a = testAnswer{}
		select {
		case <-ctx.Done():
			if !cancelled {
				cancelled = true
				stop() // a second Ctrl-C ends this command at once
				fmt.Fprintln(stderr, "Cancelling...")
				if err := syncCall(http.MethodPost, path+"/cancel", nil, nil); err != nil {
					// It may have ended just now.
					fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
				}
			}
			time.Sleep(syncPoll)
		case <-time.After(syncPoll):
		}
	}
}

// testResult is a test's result in words; a dump is never called passed.
func testResult(t drill.Test) string {
	switch t.State {
	case drill.StateDone:
		return resultText(t.Result)
	case drill.StateError:
		return "could not run"
	}
	return t.State
}

func resultText(result string) string {
	switch result {
	case drill.Partial:
		return "passed in part"
	case drill.OddResult:
		return "LOOKS ODD"
	case drill.Failed:
		return "FAILED"
	case drill.NotTested:
		return "not tested"
	}
	return result
}

func printTest(w io.Writer, t drill.Test) {
	fmt.Fprintf(w, "%s/%s@%s: %s\n", t.Tenant, t.Job, t.Tag, testResult(t))
	if t.Summary != "" {
		fmt.Fprintln(w, "  "+t.Summary)
	}
	for _, p := range t.Problems {
		if p.Path != "" {
			fmt.Fprintf(w, "  Problem: %s: %s\n", p.Path, p.Text)
		}
	}
	for _, o := range t.Odd {
		where := ""
		if o.Table != "" {
			where = o.Database + ": "
		}
		fmt.Fprintf(w, "  Look at: %s%s\n", where, o.Text)
	}
	if len(t.Parts) == 0 {
		return
	}
	fmt.Fprintln(w)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, p := range t.Parts {
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", p.Source, p.Kind, resultText(p.Result), p.Detail)
	}
	tw.Flush()
}

func syncTestsList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync tests ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	n := fs.Int("n", 20, "how `many`")
	pos, code, ok := syncArgs(fs, args, "[<app>[/<job>]] [-n many] [-json]", 0, 1, stderr)
	if !ok {
		return code
	}
	q := url.Values{"limit": {strconv.Itoa(*n)}}
	if len(pos) == 1 {
		app, job, _ := strings.Cut(pos[0], "/")
		q.Set("tenant", app)
		q.Set("job", job)
	}
	var resp struct {
		Tests []drill.Test `json:"tests"`
	}
	if err := syncCall(http.MethodGet, "/v1/sync/tests?"+q.Encode(), nil, &resp); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, resp.Tests)
	}
	if len(resp.Tests) == 0 {
		fmt.Fprintln(stdout, "No test restores yet. Test a backup: "+prog+" sync test <app>[/<job>]")
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tBACKUP\tSTARTED\tRESULT\tWHAT")
	for _, t := range resp.Tests {
		what := []rune(t.Summary)
		if len(what) > 80 {
			what = append(what[:77], []rune("...")...)
		}
		fmt.Fprintf(tw, "%d\t%s/%s@%s\t%s\t%s\t%s\n", t.ID, t.Tenant, t.Job, t.Tag, localTime(t.Started), testResult(t), dash(string(what)))
	}
	tw.Flush()
	return exitOK
}

func testPath(s string) (string, error) {
	if n, err := strconv.ParseInt(s, 10, 64); err != nil || n < 1 {
		return "", fmt.Errorf("%q is not a test's id (see %s sync tests ls)", s, prog)
	}
	return "/v1/sync/tests/" + s, nil
}

func syncTestsShow(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync tests show", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	pos, code, ok := syncArgs(fs, args, "<id> [-json]", 1, 1, stderr)
	if !ok {
		return code
	}
	path, err := testPath(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	}
	var a testAnswer
	if err := syncCall(http.MethodGet, path, nil, &a); err != nil {
		return syncFail(fs, stderr, err)
	}
	t := a.Test
	if *asJSON {
		return printJSON(stdout, stderr, t)
	}
	printTest(stdout, t)
	for _, d := range t.Databases {
		fmt.Fprintf(stdout, "\n%s: %s, %d tables, %d rows\n", d.Path, resultText(d.Result), d.TableCount, d.Rows)
		if d.Detail != "" {
			fmt.Fprintln(stdout, "  "+d.Detail)
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		if len(d.Tables) > 0 {
			fmt.Fprintln(tw, "  TABLE\tROWS\tBEFORE")
		}
		count := func(n *int64) string {
			if n == nil {
				return "-"
			}
			return strconv.FormatInt(*n, 10)
		}
		for _, tb := range d.Tables {
			rows := count(tb.Rows)
			if tb.Note != "" {
				rows = tb.Note
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\n", tb.Name, rows, count(tb.Before))
		}
		tw.Flush()
	}
	return exitOK
}

func syncTestsCancel(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync tests cancel", stderr)
	pos, code, ok := syncArgs(fs, args, "<id>", 1, 1, stderr)
	if !ok {
		return code
	}
	path, err := testPath(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	}
	var a testAnswer
	if err := syncCall(http.MethodPost, path+"/cancel", nil, &a); err != nil {
		return syncFail(fs, stderr, err)
	}
	fmt.Fprintf(stdout, "Test %s: %s.\n", pos[0], testResult(a.Test))
	return exitOK
}

var oftenText = map[string]string{drill.Off: "off", drill.Each: "after each backup", drill.Week: "every week", drill.Month: "every month"}

func syncTestsSchedule(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync tests schedule", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	pos, code, ok := syncArgs(fs, args, "[<app> off|each|week|month] [-json]", 0, 2, stderr)
	if !ok {
		return code
	}
	if len(pos) == 1 || len(pos) == 2 && oftenText[pos[1]] == "" {
		fs.Usage()
		return exitUsage
	}
	if len(pos) == 2 {
		var a drill.App
		if err := syncCall(http.MethodPut, "/v1/sync/test-schedules/"+url.PathEscape(pos[0]), map[string]string{"often": pos[1]}, &a); err != nil {
			return syncFail(fs, stderr, err)
		}
		if *asJSON {
			return printJSON(stdout, stderr, a)
		}
		fmt.Fprintf(stdout, "Test restores of %s: %s.\n", a.Tenant, oftenText[a.Often])
		return exitOK
	}
	var resp struct {
		Apps []drill.App `json:"apps"`
	}
	if err := syncCall(http.MethodGet, "/v1/sync/test-schedules", nil, &resp); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, resp.Apps)
	}
	if len(resp.Apps) == 0 {
		fmt.Fprintln(stdout, "No apps yet.")
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "APP\tTESTED\tNEXT\tLAST TEST\tRESULT")
	for _, a := range resp.Apps {
		next, last, result := "-", "never", "-"
		if a.Next != "" {
			next = localTime(a.Next)
		}
		if a.Due {
			next = "as soon as possible"
		}
		if a.Last != nil {
			last, result = localTime(a.Last.Started), testResult(*a.Last)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", a.Tenant, oftenText[a.Often], next, last, result)
	}
	tw.Flush()
	return exitOK
}
