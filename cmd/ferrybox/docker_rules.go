package main

import (
	"context"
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

var dockerRulesCommands = []command{
	{"ls", "list the rules and whether they are on", dockerRulesList},
	{"show", "show one rule and what it did", dockerRulesShow},
	{"on", "turn rules on", dockerRulesTurn(true)},
	{"off", "turn rules off, at once", dockerRulesTurn(false)},
	{"rm", "delete rules of your own, with their log", dockerRulesRemove},
	{"add", "add a rule, and turn it on: add idle -project docs -hours 4", dockerRulesAdd},
	{"preview", "say what a rule would have done in the last 7 days, and do nothing", dockerRulesPreview},
}

// dockerRules is `ls` when nothing else is said.
func dockerRules(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker rules", stderr)
	asJSON := fs.Bool("json", false, "print the list as JSON")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: %s docker rules [-json] | <command> ...\n", prog)
		fmt.Fprintln(stderr, "Rules stop, start or limit containers by themselves. None is on until you turn it on.")
		writeCommands(stderr, dockerRulesCommands)
		fs.PrintDefaults()
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() == 0 {
		if *asJSON {
			return dockerRulesList([]string{"-json"}, stdout, stderr)
		}
		return dockerRulesList(nil, stdout, stderr)
	}
	return runCommand(fs, "docker rules", dockerRulesCommands, stdout, stderr)
}

// dockerRuleDo asks the daemon. A dry run reads a week, so it gets a minute.
func dockerRuleDo(method, rest string, in, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return dockerDo(ctx, method, "/v1/docker/rules"+rest, in, out)
}

func dockerRulesList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker rules ls", stderr)
	asJSON := fs.Bool("json", false, "print the list as JSON")
	if _, code, ok := syncArgs(fs, args, "[-json]", 0, 0, stderr); !ok {
		return code
	}
	var list docker.RuleList
	if err := dockerRuleDo(http.MethodGet, "", nil, &list); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, list)
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATE\tRULE\tLAST")
	for _, r := range list.Rules {
		last := "never did anything"
		if r.Last != nil {
			last = r.Last.At.Local().Format("Jan 2 15:04") + ": " + r.Last.Text
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.ID, onOff(r.On), r.Text, last)
	}
	tw.Flush()
	if list.Health != docker.Healthy {
		fmt.Fprintln(stdout, "\nDocker does not answer, so rules about containers wait.")
	}
	return exitOK
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func writeDockerRule(w io.Writer, d docker.RuleDetail) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "ID\t%s\nRule\t%s\nState\t%s\n", d.ID, d.Text, onOff(d.On))
	if n := d.Settings.Cooldown; n > 0 {
		fmt.Fprintf(tw, "Pause\t%d min before it does something to the same container again\n", n)
	}
	if len(d.Stopped) > 0 {
		fmt.Fprintf(tw, "Will start again\t%s\n", strings.Join(d.Stopped, ", "))
	}
	tw.Flush()
}

func dockerRulesShow(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker rules show", stderr)
	asJSON := fs.Bool("json", false, "print the rule and its log as JSON")
	pos, code, ok := syncArgs(fs, args, "[-json] <id>", 1, 1, stderr)
	if !ok {
		return code
	}
	var d docker.RuleDetail
	if err := dockerRuleDo(http.MethodGet, "/"+url.PathEscape(pos[0]), nil, &d); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, d)
	}
	writeDockerRule(stdout, d)
	fmt.Fprintln(stdout)
	if len(d.Log) == 0 {
		fmt.Fprintln(stdout, "It has not done anything yet.")
	}
	for _, l := range d.Log {
		what := ""
		if l.Result != "did" {
			what = " (" + l.Result + ")"
		}
		fmt.Fprintf(stdout, "%s  %s%s\n", l.At.Local().Format("Jan 2 15:04"), l.Text, what)
	}
	return exitOK
}

func dockerRulesTurn(on bool) func([]string, io.Writer, io.Writer) int {
	return func(args []string, stdout, stderr io.Writer) int {
		fs := newFlagSet("docker rules "+onOff(on), stderr)
		asJSON := fs.Bool("json", false, "print the rules after it as JSON")
		ids, code, ok := syncArgs(fs, args, "[-json] <id>...", 1, 1000, stderr)
		if !ok {
			return code
		}
		list := []docker.RuleDetail{}
		code = dockerEach(fs, stderr, ids, func(id string) error {
			var d docker.RuleDetail
			if err := dockerRuleDo(http.MethodPatch, "/"+url.PathEscape(id), docker.RuleChange{On: &on}, &d); err != nil {
				return err
			}
			list = append(list, d)
			if !*asJSON {
				fmt.Fprintf(stdout, "%s is %s: %s\n", d.ID, onOff(d.On), d.Text)
			}
			return nil
		})
		if *asJSON {
			if c := printJSON(stdout, stderr, list); c != exitOK {
				return c
			}
		}
		return code
	}
}

func dockerRulesRemove(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker rules rm", stderr)
	ids, code, ok := syncArgs(fs, args, "<id>...\n\nWhat the rule stopped and did not start again yet stays off.\n", 1, 1000, stderr)
	if !ok {
		return code
	}
	return dockerEach(fs, stderr, ids, func(id string) error {
		if err := dockerRuleDo(http.MethodDelete, "/"+url.PathEscape(id), nil, nil); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Deleted %s\n", id)
		return nil
	})
}

const dockerRuleKinds = `
  schedule   stop at a time:       schedule -project shop -stop 22:00 -start 06:00 -days weekdays
  threshold  when it uses much:    threshold -container web -of memory -percent 80 -minutes 5 -do tell
  idle       when it does nothing: idle -project docs -hours 4

`

// dockerRuleFlags are the settings of a rule. The daemon says which of them a
// kind has.
func dockerRuleFlags(fs *flag.FlagSet) *docker.RuleSettings {
	s := &docker.RuleSettings{}
	fs.BoolVar(&s.All, "all", false, "about every container that is not protected")
	fs.StringVar(&s.Project, "project", "", "about the containers of this `project`")
	fs.StringVar(&s.Container, "container", "", "about this `container`")
	fs.StringVar(&s.StopAt, "stop", "", "schedule: the `time` to stop, as 22:00")
	fs.StringVar(&s.StartAt, "start", "", "schedule: the `time` to start again what it stopped")
	fs.StringVar(&s.Days, "days", "", "schedule: the `days` to stop on: daily (as without it), weekdays or weekends")
	fs.StringVar(&s.Of, "of", "", "threshold: `what` it uses: memory or cpu")
	fs.IntVar(&s.Percent, "percent", 0, "threshold: how much of its limit, or of the machine without one (10 to 100)")
	fs.IntVar(&s.Minutes, "minutes", 0, "threshold: for how many minutes (1 to 120)")
	fs.StringVar(&s.Do, "do", "", "threshold: `what` to do: tell, restart, stop or limit")
	fs.Float64Var(&s.Cores, "cores", 0, "threshold: with -do limit, the CPU `cores` it may use from then on")
	fs.IntVar(&s.Hours, "hours", 0, "idle: how many hours without activity (1 to 72)")
	fs.IntVar(&s.Cooldown, "cooldown", 0, "minutes before it does something to the same container again (30 without it)")
	return s
}

func dockerRulesAdd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker rules add", stderr)
	s := dockerRuleFlags(fs)
	off := fs.Bool("off", false, "add it without turning it on")
	asJSON := fs.Bool("json", false, "print the new rule as JSON")
	pos, code, ok := syncArgs(fs, args, "<kind> [flags]\n"+dockerRuleKinds+"See first what it would have done, with "+prog+" docker rules preview.\n", 1, 1, stderr)
	if !ok {
		return code
	}
	on := !*off
	var d docker.RuleDetail
	if err := dockerRuleDo(http.MethodPost, "", docker.NewRule{Kind: docker.RuleKind(pos[0]), Settings: *s, On: &on}, &d); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, d)
	}
	writeDockerRule(stdout, d)
	return exitOK
}

func dockerRulesPreview(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker rules preview", stderr)
	s := dockerRuleFlags(fs)
	asJSON := fs.Bool("json", false, "print it as JSON")
	pos, code, ok := syncArgs(fs, args, "<id> | <kind> [flags]\n"+dockerRuleKinds+"Nothing is done to any container.\n", 1, 1, stderr)
	if !ok {
		return code
	}
	q := docker.NewRule{Kind: docker.RuleKind(pos[0]), Settings: *s}
	if !slices.Contains([]docker.RuleKind{docker.RuleSchedule, docker.RuleThreshold, docker.RuleIdle}, q.Kind) {
		if *s != (docker.RuleSettings{}) {
			fmt.Fprintf(stderr, "%s: a rule you have is tried as it is, without other flags\n", fs.Name())
			return exitUsage
		}
		var d docker.RuleDetail
		if err := dockerRuleDo(http.MethodGet, "/"+url.PathEscape(pos[0]), nil, &d); err != nil {
			return syncFail(fs, stderr, err)
		}
		q = docker.NewRule{Kind: d.Kind, Settings: d.Settings}
	}
	var p docker.Preview
	if err := dockerRuleDo(http.MethodPost, "/preview", q, &p); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, p)
	}
	fmt.Fprintln(stdout, p.Text)
	since := "since " + p.From.Local().Format("Jan 2 15:04")
	switch {
	case !p.Measured:
		fmt.Fprintln(stdout, "ferrybox has not measured anything yet, so it cannot say what this would have done.")
	case p.Total == 0:
		fmt.Fprintf(stdout, "It would have done nothing %s.\n", since)
	case p.Total == 1:
		fmt.Fprintf(stdout, "It would have done this once %s:\n", since)
	default:
		fmt.Fprintf(stdout, "It would have done something %d times %s:\n", p.Total, since)
	}
	for _, r := range p.Runs {
		fmt.Fprintf(stdout, "  %s  %s\n", r.At.Local().Format("Jan 2 15:04"), r.Text)
	}
	if n := p.Total - len(p.Runs); n > 0 {
		fmt.Fprintf(stdout, "  and %d more before that\n", n)
	}
	if len(p.Spared) > 0 {
		fmt.Fprintln(stdout, "Leaves alone, as they are protected: "+strings.Join(p.Spared, ", "))
	}
	fmt.Fprintln(stdout, p.Note)
	return exitOK
}

// dockerProtect is protect and unprotect.
func dockerProtect(verb string, on bool) func([]string, io.Writer, io.Writer) int {
	return func(args []string, stdout, stderr io.Writer) int {
		fs := newFlagSet("docker "+verb, stderr)
		asJSON := fs.Bool("json", false, "print the containers as JSON")
		names, code, ok := syncArgs(fs, args, "[-json] <container>...\n\nNo rule stops, restarts or limits a protected container. Known databases and\nstores are protected from the start. You can still stop them yourself.\n", 1, 1000, stderr)
		if !ok {
			return code
		}
		list := []docker.Protection{}
		code = dockerEach(fs, stderr, names, func(name string) error {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			var p docker.Protection
			if err := dockerDo(ctx, http.MethodPut, dockerPath(name, "/protected"), docker.Protection{Protected: &on}, &p); err != nil {
				return err
			}
			list = append(list, p)
			switch {
			case *asJSON:
			case on:
				fmt.Fprintf(stdout, "%s is protected: no rule touches it.\n", p.Name)
			default:
				fmt.Fprintf(stdout, "%s is not protected: rules may stop, restart or limit it.\n", p.Name)
			}
			return nil
		})
		if *asJSON {
			if c := printJSON(stdout, stderr, list); c != exitOK {
				return c
			}
		}
		return code
	}
}
