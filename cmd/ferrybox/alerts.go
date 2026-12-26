package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/alerts"
	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/send"
)

var alertsCommands = []command{
	{"list", "what is wrong, and what was", alertsList},
	{"show", "say what happened, and what to do: show <id>", alertsShow},
	{"snooze", "do not tell of an alert for a time: snooze <id> 1h|2d|always", alertsSnooze},
	{"wake", "tell of a snoozed alert again: wake <id>", alertsWake},
	{"rules", "show or change when you are told, and where", alertsRules},
	{"channels", "show, add or remove where alerts go: Relay, Slack, Discord, ntfy, email, a webhook", alertsChannels},
	{"test", "send a test to a channel: test <channel>", alertsTest},
	{"settings", "show or change quiet hours, and how silent servers are noticed", alertsSettings},
}

var alertsRulesCommands = []command{
	{"ls", "list the rules", alertsRulesList},
	{"add", "add a rule: add <kind> [flags]", alertsRulesAdd},
	{"set", "change a rule: set <id> [flags]", alertsRulesSet},
	{"on", "switch a rule on: on <id>", func(a []string, o, e io.Writer) int { return alertsRulesSwitch(a, true, o, e) }},
	{"off", "switch a rule off: off <id>", func(a []string, o, e io.Writer) int { return alertsRulesSwitch(a, false, o, e) }},
	{"rm", "remove a rule: rm <id>", alertsRulesRemove},
}

var alertsChannelsCommands = []command{
	{"ls", "list the channels, and whether they work", alertsChannelsList},
	{"add", "add a channel: add relay|slack|discord|ntfy|email|webhook", alertsChannelsAdd},
	{"rm", "remove a channel and its secret: rm <channel>", alertsChannelsRemove},
}

// alertsWS is `alerts -workspace`.
var alertsWS string

func runAlerts(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("alerts", stderr)
	fs.StringVar(&alertsWS, "workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" alerts [-workspace dir] [command] ...")
		fmt.Fprintln(stderr, "What is wrong with your servers, hosts, Docker and backups, and who is told. Alone it is `list`.")
		fmt.Fprintln(stderr)
		writeCommands(stderr, alertsCommands)
	}
	alertsWS = ""
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() == 0 {
		return alertsList(nil, stdout, stderr)
	}
	return runCommand(fs, "alerts", alertsCommands, stdout, stderr)
}

func alertsGroup(name string, cmds *[]command) func([]string, io.Writer, io.Writer) int {
	return func(args []string, stdout, stderr io.Writer) int {
		fs := newFlagSet("alerts "+name, stderr)
		fs.Usage = func() {
			fmt.Fprintf(stderr, "Usage: %s alerts %s [command] ...\n", prog, name)
			writeCommands(stderr, *cmds)
		}
		if code, ok := parse(fs, args); !ok {
			return code
		}
		return runCommand(fs, "alerts "+name, *cmds, stdout, stderr)
	}
}

func alertsRules(args []string, stdout, stderr io.Writer) int {
	return alertsGroup("rules", &alertsRulesCommands)(args, stdout, stderr)
}

func alertsChannels(args []string, stdout, stderr io.Writer) int {
	return alertsGroup("channels", &alertsChannelsCommands)(args, stdout, stderr)
}

func alertsDo(method, rest string, in, out any) error {
	ws, err := daemon.ResolveWorkspace(alertsWS)
	if err != nil {
		return err
	}
	// A test waits for the servers.
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	return dockerPlain(api.NewSocketClient(ws.SocketPath()).Do(ctx, method, "/v1/alerts"+rest, in, out))
}

// ---- the list

func alertsList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("alerts list", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	n := fs.Int("n", 10, "how `many` that are over (0 to 50)")
	if _, code, ok := syncArgs(fs, args, "[-n many] [-json]", 0, 0, stderr); !ok {
		return code
	}
	if *n < 0 || *n > 50 {
		fmt.Fprintln(stderr, fs.Name()+": -n is from 0 to 50")
		return exitUsage
	}
	var l alerts.List
	if err := alertsDo(http.MethodGet, "", nil, &l); err != nil {
		return syncFail(fs, stderr, err)
	}
	l.Ended = l.Ended[:min(*n, len(l.Ended))]
	if *asJSON {
		return printJSON(stdout, stderr, l)
	}
	now := time.Now()
	if len(l.Open) == 0 {
		fmt.Fprintln(stdout, "Nothing is wrong, as far as ferrybox knows.")
	} else {
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tSINCE\tWHERE\tWHAT\t")
		for _, a := range l.Open {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", a.ID, shortDuration(now.Sub(a.At)), alertWhere(a), a.Title, alertNote(a, now))
		}
		tw.Flush()
	}
	if len(l.Ended) > 0 {
		fmt.Fprintln(stdout, "\nOver:")
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tENDED\tLASTED\tWHERE\tWHAT")
		for _, a := range l.Ended {
			fmt.Fprintf(tw, "%s\t%s ago\t%s\t%s\t%s\n", a.ID, shortDuration(now.Sub(*a.Ended)), shortDuration(a.Ended.Sub(a.At)), alertWhere(a), a.Title)
		}
		tw.Flush()
		if more := l.EndedTotal - len(l.Ended); more > 0 {
			fmt.Fprintf(stdout, "%d older ones are in the dashboard, under Alerts.\n", more)
		}
	}
	if len(l.Open) > 0 {
		fmt.Fprintf(stdout, "\nWhat to do: %s alerts show %s\n", prog, l.Open[0].ID)
	}
	return exitOK
}

func alertWhere(a alerts.Alert) string {
	if a.Where == "" {
		return "here"
	}
	return a.Where
}

func alertNote(a alerts.Alert, now time.Time) string {
	switch s := a.Snoozed; {
	case s != nil && s.Always:
		return "never told"
	case s != nil && s.Until != nil:
		return "snoozed until " + alertTime(*s.Until, now)
	case a.Waiting:
		return "not known now"
	}
	return ""
}

func alertsShow(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("alerts show", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	pos, code, ok := syncArgs(fs, args, "[-json] <id>", 1, 1, stderr)
	if !ok {
		return code
	}
	var d alerts.Detail
	if err := alertsDo(http.MethodGet, "/"+url.PathEscape(pos[0]), nil, &d); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, d)
	}
	now := time.Now()
	where := ""
	if d.Where != "" {
		where = d.Where + ": "
	}
	fmt.Fprintf(stdout, "%s%s\n", where, d.Title)
	if d.Body != "" {
		fmt.Fprintln(stdout, d.Body)
	}
	if d.Ended != nil {
		fmt.Fprintf(stdout, "Over since %s, after %s.\n", alertTime(*d.Ended, now), shortDuration(d.Ended.Sub(d.At)))
	} else {
		fmt.Fprintf(stdout, "Since %s, %s ago.\n", alertTime(d.At, now), shortDuration(now.Sub(d.At)))
	}
	if d.Waiting {
		fmt.Fprintln(stdout, "Nobody can say now whether it goes on.")
	}
	if n := alertNote(d.Alert, now); n != "" && d.Snoozed != nil {
		fmt.Fprintln(stdout, strings.ToUpper(n[:1])+n[1:]+".")
	}
	if len(d.Told) > 0 {
		names := channelNames()
		fmt.Fprintln(stdout, "\nTold")
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		for _, t := range d.Told {
			what := "waiting"
			switch {
			case t.Error != "":
				what = "not told: " + t.Error
			case t.At != nil:
				what = alertTime(*t.At, now)
			}
			fmt.Fprintf(tw, "  %s\t%s\n", names(t.Channel), what)
		}
		tw.Flush()
	}
	if len(d.Todo) > 0 {
		fmt.Fprintln(stdout, "\nWhat to do")
		for _, t := range d.Todo {
			fmt.Fprintln(stdout, "  "+t)
		}
	}
	return exitOK
}

// channelNames are the channels' names by their ids, for people.
func channelNames() func(id string) string {
	var l struct{ Channels []alerts.Channel }
	_ = alertsDo(http.MethodGet, "/channels", nil, &l) // the ids will do
	return func(id string) string {
		if i := slices.IndexFunc(l.Channels, func(c alerts.Channel) bool { return c.ID == id }); i >= 0 && l.Channels[i].Name != "" {
			return l.Channels[i].Name
		}
		return id
	}
}

func alertsSnooze(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("alerts snooze", stderr)
	pos, code, ok := syncArgs(fs, args, "<id> <time>\n\nThe time is like 1h or 2d, or \"always\". The alert stays in the list.\n", 2, 2, stderr)
	if !ok {
		return code
	}
	var q alerts.SnoozeRequest
	if pos[1] == "always" {
		q.Always = true
	} else if h, err := snoozeHours(pos[1]); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	} else {
		q.Hours = h
	}
	return alertsChanged(fs, http.MethodPost, pos[0], q, stdout, stderr)
}

func snoozeHours(s string) (float64, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n > 0 {
			return float64(n) * 24, nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%q is not a time like 1h, 30m or 2d", s)
	}
	return d.Hours(), nil
}

func alertsWake(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("alerts wake", stderr)
	pos, code, ok := syncArgs(fs, args, "<id>", 1, 1, stderr)
	if !ok {
		return code
	}
	return alertsChanged(fs, http.MethodDelete, pos[0], nil, stdout, stderr)
}

func alertsChanged(fs *flag.FlagSet, method, id string, in any, stdout, stderr io.Writer) int {
	var a alerts.Alert
	if err := alertsDo(method, "/"+url.PathEscape(id)+"/snooze", in, &a); err != nil {
		return syncFail(fs, stderr, err)
	}
	what := "no longer snoozed"
	if a.Snoozed != nil {
		what = alertNote(a, time.Now())
	}
	fmt.Fprintf(stdout, "%s: %s.\n", a.Title, what)
	return exitOK
}

// ---- rules

func alertsRuleList() ([]alerts.Rule, error) {
	var l struct{ Rules []alerts.Rule }
	err := alertsDo(http.MethodGet, "/rules", nil, &l)
	return l.Rules, err
}

func alertsRulesList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("alerts rules ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if _, code, ok := syncArgs(fs, args, "[-json]", 0, 0, stderr); !ok {
		return code
	}
	rules, err := alertsRuleList()
	if err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, map[string]any{"rules": rules})
	}
	names := channelNames()
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tON\tWHEN\tHOSTS\tTELLS")
	for _, r := range rules {
		on := "no"
		if r.On {
			on = "yes"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.ID, on, ruleWhen(r), ruleHosts(r), ruleTells(r, names))
	}
	tw.Flush()
	return exitOK
}

func ruleWhen(r alerts.Rule) string {
	value := strconv.FormatFloat(r.Value, 'f', -1, 64)
	during := ""
	if r.Minutes > 0 {
		during = " for " + shortDuration(time.Duration(r.Minutes)*time.Minute)
	}
	switch r.Kind {
	case "disk":
		return "a disk is " + value + "% full" + during
	case "disk_soon":
		return fmt.Sprintf("a disk will be full within %d days", r.Days)
	case "memory":
		return "memory is " + value + "% used" + during
	case "cpu":
		return "the CPU is " + value + "% busy" + during
	case "oom":
		return "something was ended for lack of memory"
	case "restart":
		return "the server restarted"
	case "container":
		return "a container ended " + value + " times in " + shortDuration(time.Duration(r.Minutes)*time.Minute)
	case "health":
		return "a container fails its health check"
	case "down":
		return "a host does not answer" + during
	case "backup":
		return "a backup fails or is late"
	case "docker":
		return "Docker has an alert"
	}
	return r.Kind
}

func ruleHosts(r alerts.Rule) string {
	switch {
	case r.Hosts.All:
		return "all"
	case len(r.Hosts.Names) == 0:
		return "none"
	}
	return strings.Join(r.Hosts.Names, ",")
}

func ruleTells(r alerts.Rule, names func(string) string) string {
	var out []string
	if r.By == "server" {
		out = append(out, names(alerts.Desktop)) // through the notifications
	}
	for _, c := range r.Channels {
		out = append(out, names(c))
	}
	s := strings.Join(out, ", ")
	if s == "" {
		s = "nobody"
	}
	if r.Urgent {
		s += " (also in quiet hours)"
	}
	return s
}

// ruleFlags are what `add` and `set` take. With take they are put into r.
func ruleFlags(fs *flag.FlagSet) (take func(r *alerts.Rule) error) {
	value := fs.Float64("value", 0, "from what `figure` on: percent, or how often a container ended")
	minutes := fs.Int("minutes", 0, "for how many `minutes`")
	days := fs.Int("days", 0, "within how many `days` a disk will be full")
	hosts := fs.String("hosts", "", "for which `hosts`, with commas between, or all")
	channels := fs.String("channels", "", "tell in these `channels`, with commas between, or none")
	urgent := fs.String("urgent", "", "`yes` or no: tell in quiet hours too")
	return func(r *alerts.Rule) error {
		var err error
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "value":
				r.Value = *value
			case "minutes":
				r.Minutes = *minutes
			case "days":
				r.Days = *days
			case "hosts":
				r.Hosts = alerts.Hosts{All: *hosts == "all"}
				if !r.Hosts.All {
					r.Hosts.Names = commaList(*hosts)
				}
			case "channels":
				r.Channels = []string{}
				if *channels != "none" {
					r.Channels = commaList(*channels)
				}
			case "urgent":
				if *urgent != "yes" && *urgent != "no" {
					err = errors.New("-urgent takes yes or no")
				}
				r.Urgent = *urgent == "yes"
			}
		})
		return err
	}
}

func commaList(s string) []string {
	out := []string{}
	for v := range strings.SplitSeq(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func alertsRulesAdd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("alerts rules add", stderr)
	take := ruleFlags(fs)
	pos, code, ok := syncArgs(fs, args, "<kind> [flags]\n\nKinds: disk, disk_soon, memory, cpu, oom, restart, container, health, down, backup, docker.\n", 1, 1, stderr)
	if !ok {
		return code
	}
	r := alerts.Rule{Kind: pos[0], Hosts: alerts.Hosts{All: true}, Channels: []string{}, On: true}
	if err := take(&r); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	}
	if err := alertsDo(http.MethodPost, "/rules", r, &r); err != nil {
		return syncFail(fs, stderr, err)
	}
	fmt.Fprintf(stdout, "Rule %s: tells when %s.\n", r.ID, ruleWhen(r))
	return exitOK
}

func alertsRuleChange(fs *flag.FlagSet, id string, change func(*alerts.Rule) error, stdout, stderr io.Writer) int {
	rules, err := alertsRuleList()
	if err != nil {
		return syncFail(fs, stderr, err)
	}
	i := slices.IndexFunc(rules, func(r alerts.Rule) bool { return r.ID == id })
	if i < 0 {
		return syncFail(fs, stderr, fmt.Errorf("there is no rule %q: %s alerts rules", id, prog))
	}
	r := rules[i]
	if err := change(&r); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	}
	r.Last = nil
	if err := alertsDo(http.MethodPut, "/rules/"+url.PathEscape(id), r, &r); err != nil {
		return syncFail(fs, stderr, err)
	}
	state := "off"
	if r.On {
		state = "on"
	}
	fmt.Fprintf(stdout, "Rule %s is %s: tells when %s, for %s.\n", r.ID, state, ruleWhen(r), ruleHosts(r))
	return exitOK
}

func alertsRulesSet(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("alerts rules set", stderr)
	take := ruleFlags(fs)
	pos, code, ok := syncArgs(fs, args, "<id> [flags]\n\nWhat is left out stays.\n", 1, 1, stderr)
	if !ok {
		return code
	}
	if fs.NFlag() == 0 {
		fs.Usage()
		return exitUsage
	}
	return alertsRuleChange(fs, pos[0], take, stdout, stderr)
}

func alertsRulesSwitch(args []string, on bool, stdout, stderr io.Writer) int {
	name := "alerts rules off"
	if on {
		name = "alerts rules on"
	}
	fs := newFlagSet(name, stderr)
	pos, code, ok := syncArgs(fs, args, "<id>", 1, 1, stderr)
	if !ok {
		return code
	}
	return alertsRuleChange(fs, pos[0], func(r *alerts.Rule) error { r.On = on; return nil }, stdout, stderr)
}

func alertsRulesRemove(args []string, stdout, stderr io.Writer) int {
	return alertsRemove(newFlagSet("alerts rules rm", stderr), args, "/rules/", "Rule", stdout, stderr)
}

func alertsRemove(fs *flag.FlagSet, args []string, path, what string, stdout, stderr io.Writer) int {
	pos, code, ok := syncArgs(fs, args, "<id>", 1, 1, stderr)
	if !ok {
		return code
	}
	if err := alertsDo(http.MethodDelete, path+url.PathEscape(pos[0]), nil, nil); err != nil {
		return syncFail(fs, stderr, err)
	}
	fmt.Fprintf(stdout, "%s %s is removed.\n", what, pos[0])
	return exitOK
}

// ---- channels

func alertsChannelsList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("alerts channels ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if _, code, ok := syncArgs(fs, args, "[-json]", 0, 0, stderr); !ok {
		return code
	}
	var l struct {
		Channels []alerts.Channel `json:"channels"`
	}
	if err := alertsDo(http.MethodGet, "/channels", nil, &l); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, l)
	}
	now := time.Now()
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tGOES TO\tLAST")
	var notes []string
	for _, c := range l.Channels {
		last := "never"
		switch {
		case c.Failed != nil:
			last = "fails for " + shortDuration(now.Sub(c.Failed.Since))
			notes = append(notes, c.Name+": "+c.Failed.Why+" "+c.Failed.Fix)
		case c.Last != nil:
			last = shortDuration(now.Sub(*c.Last)) + " ago"
		}
		if c.Ends != nil {
			notes = append(notes, c.Name+": its key ends on "+c.Ends.Local().Format("2 January 2006")+".")
		}
		if c.Shared {
			notes = append(notes, c.Name+": all servers have the same key, as this one may not make others.")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", c.ID, c.Name, c.To, last)
	}
	tw.Flush()
	for i, n := range notes {
		if i == 0 {
			fmt.Fprintln(stdout)
		}
		fmt.Fprintln(stdout, n)
	}
	return exitOK
}

func alertsChannelsAdd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("alerts channels add", stderr)
	name := fs.String("name", "", "what to call it")
	server := fs.String("server", "", "email: the mail server, `host:port`; 465 or 587, never without TLS")
	user := fs.String("user", "", "email: the account's `name`")
	from := fs.String("from", "", "email: the `address` it comes from")
	to := fs.String("to", "", "email: the `address` it goes to")
	pos, code, ok := syncArgs(fs, args, `relay|slack|discord|ntfy|email|webhook [flags]

relay opens your browser's page to approve it. The others ask for the address
and the secret, or read them from standard input, a line each: an argument
would be in your shell's history.

  slack, discord  the webhook's address
  ntfy            the topic's address, then its token (empty: none)
  webhook         the address, then the secret that calls are signed with
  email           the password
`, 1, 1, stderr)
	if !ok {
		return code
	}
	kind := pos[0]
	if kind == send.Relay {
		return alertsConnect(fs, stdout, stderr)
	}
	in := alerts.ChannelInput{Kind: kind, Name: *name}
	var ask []string
	switch kind {
	case send.Slack, send.Discord:
		ask = []string{"Address of the webhook: "}
	case send.Ntfy:
		ask = []string{"Address of the topic: ", "Its token, if it has one: "}
	case send.Webhook:
		ask = []string{"Address: ", "Secret to sign with, 16 characters or more: "}
	case send.Email:
		in.Mail = &send.Mail{Server: *server, User: *user, From: *from, To: *to}
		if in.Mail.Server == "" || in.Mail.From == "" || in.Mail.To == "" {
			fmt.Fprintln(stderr, fs.Name()+": email needs -server, -from and -to")
			return exitUsage
		}
		ask = []string{"Password of the mail account: "}
	default:
		fmt.Fprintf(stderr, "%s: there is no kind of channel %q\n", fs.Name(), kind)
		return exitUsage
	}
	said, err := readSecretLines(stderr, ask)
	if err != nil {
		return syncFail(fs, stderr, err)
	}
	if kind == send.Email {
		in.Secret = said[0]
	} else if in.URL = said[0]; len(said) > 1 {
		in.Secret = said[1]
	}
	var c alerts.Channel
	if err := alertsDo(http.MethodPost, "/channels", in, &c); err != nil {
		return syncFail(fs, stderr, err)
	}
	fmt.Fprintf(stdout, "%s is added as %s.\n", c.Name, c.ID)
	// The first one is used by all rules, a further one by none.
	rules, err := alertsRuleList()
	if err == nil && !slices.ContainsFunc(rules, func(r alerts.Rule) bool { return slices.Contains(r.Channels, c.ID) }) {
		fmt.Fprintf(stdout, "No rule uses it yet. Choose some: %s alerts rules set <id> -channels %s,...\n", prog, c.ID)
	} else if err == nil {
		fmt.Fprintln(stdout, "All rules use it.")
	}
	fmt.Fprintf(stdout, "Try it: %s alerts test %s\n", prog, c.ID)
	return exitOK
}

// readSecretLines asks for each at a terminal, without showing it; else it
// reads a line for each from standard input.
func readSecretLines(stderr io.Writer, ask []string) ([]string, error) {
	out := make([]string, len(ask))
	if stdinIsTTY() {
		for i, prompt := range ask {
			b, err := readSecretLine(stderr, prompt)
			if err != nil {
				return nil, err
			}
			out[i] = strings.TrimSpace(string(b))
			store.Wipe(b)
		}
		return out, nil
	}
	raw, err := io.ReadAll(io.LimitReader(keysStdin, 16<<10))
	if err != nil {
		return nil, fmt.Errorf("reading stdin: %w", err)
	}
	defer store.Wipe(raw)
	lines := bufio.NewScanner(bytes.NewReader(raw))
	for i := range out {
		if lines.Scan() {
			out[i] = strings.TrimSpace(lines.Text())
		}
	}
	if out[0] == "" {
		return nil, errors.New("nothing on standard input")
	}
	return out, lines.Err()
}

// connectPause is a variable for tests.
var connectPause = 2 * time.Second

func alertsConnect(fs *flag.FlagSet, stdout, stderr io.Writer) int {
	var c alerts.Connect
	if err := alertsDo(http.MethodPost, "/channels/relay/connect", nil, &c); err != nil {
		return syncFail(fs, stderr, err)
	}
	fmt.Fprintf(stdout, "Open this page, and approve it there. The code is %s.\n\n  %s\n\nChoose a key without an end: when it ends, no alert arrives.\nWaiting.\n", c.Code, c.URL)
	for {
		switch c.State {
		case alerts.ConnectWaiting:
		case alerts.ConnectNoPhone:
			// It works from here on, so there is no need to wait.
			fmt.Fprintf(stdout, "Relay is connected, and no phone has the topic yet. Pair one in the Relay app.\n")
			return exitOK
		case alerts.ConnectDone:
			fmt.Fprintf(stdout, "Relay is connected. Try it: %s alerts channels, then %s alerts test <id>\n", prog, prog)
			return exitOK
		case alerts.ConnectExpired:
			return syncFail(fs, stderr, errors.New("nobody approved it in time"))
		default:
			why := c.Error
			if why == "" {
				why = "it was refused in the browser"
			}
			return syncFail(fs, stderr, errors.New(why))
		}
		time.Sleep(connectPause)
		if err := alertsDo(http.MethodGet, "/channels/relay/connect/"+url.PathEscape(c.ID), nil, &c); err != nil {
			return syncFail(fs, stderr, err)
		}
	}
}

func alertsChannelsRemove(args []string, stdout, stderr io.Writer) int {
	return alertsRemove(newFlagSet("alerts channels rm", stderr), args, "/channels/", "Channel", stdout, stderr)
}

func alertsTest(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("alerts test", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	pos, code, ok := syncArgs(fs, args, "[-json] <channel>\n\nSends a test from this computer, and from each monitored server.\n", 1, 1, stderr)
	if !ok {
		return code
	}
	var r alerts.TestResult
	if err := alertsDo(http.MethodPost, "/channels/"+url.PathEscape(pos[0])+"/test", nil, &r); err != nil {
		return syncFail(fs, stderr, err)
	}
	code = exitOK
	if !r.Mac.OK || slices.ContainsFunc(r.Hosts, func(t alerts.Tested) bool { return !t.OK }) {
		code = exitError
	}
	if *asJSON {
		if c := printJSON(stdout, stderr, r); c != exitOK {
			return c
		}
		return code
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	line := func(from string, ok bool, why string) {
		if ok {
			why = "sent"
		}
		fmt.Fprintf(tw, "%s\t%s\n", from, why)
	}
	line("this computer", r.Mac.OK, r.Mac.Error)
	for _, h := range r.Hosts {
		line(h.Host, h.OK, h.Error)
	}
	tw.Flush()
	return code
}

func alertsSettings(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("alerts settings", stderr)
	quiet := fs.String("quiet", "", "quiet `hours` like 22:00-07:30, or off")
	silent := fs.String("silent", "", "`yes` or no: Relay tells when a server goes silent")
	peers := fs.String("peers", "", "`yes` or no: servers check whether another one answers")
	asJSON := fs.Bool("json", false, "print JSON")
	if _, code, ok := syncArgs(fs, args, "[-quiet hours] [-silent yes|no] [-peers yes|no] [-json]\n\nWithout a flag it shows them.\n", 0, 0, stderr); !ok {
		return code
	}
	bad := func(s string) int { fmt.Fprintf(stderr, "%s: %s\n", fs.Name(), s); return exitUsage }
	in := map[string]any{}
	for k, v := range map[string]string{"silent": *silent, "peers": *peers} {
		switch v {
		case "":
		case "yes", "no":
			in[k] = v == "yes"
		default:
			return bad("-" + k + " takes yes or no")
		}
	}
	var s alerts.Settings
	if err := alertsDo(http.MethodGet, "/settings", nil, &s); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *quiet == "off" {
		q := *s.Quiet
		q.On = false
		in["quiet"] = q
	} else if from, to, ok := strings.Cut(*quiet, "-"); ok {
		in["quiet"] = alerts.Quiet{On: true, From: from, To: to}
	} else if *quiet != "" {
		return bad("-quiet takes hours like 22:00-07:30, or off")
	}
	if len(in) > 0 {
		if err := alertsDo(http.MethodPut, "/settings", in, &s); err != nil {
			return syncFail(fs, stderr, err)
		}
	}
	if *asJSON {
		return printJSON(stdout, stderr, s)
	}
	yes := map[bool]string{true: "yes", false: "no"}
	hours := "off"
	if s.Quiet.On {
		hours = s.Quiet.From + " to " + s.Quiet.To + "; urgent ones are told anyway"
	}
	fmt.Fprintf(stdout, "Quiet hours: %s\nRelay tells when a server goes silent: %s\nServers check each other: %s\n", hours, yes[*s.Silent], yes[*s.Peers])
	hosts := make([]string, 0, len(s.Sending))
	for h := range s.Sending {
		hosts = append(hosts, h)
	}
	slices.Sort(hosts)
	for _, h := range hosts {
		switch s.Sending[h] {
		case "waiting":
			fmt.Fprintf(stdout, "%s does not have these rules yet: it gets them at the next visit.\n", h)
		case "old":
			fmt.Fprintf(stdout, "%s has a probe that is too old to tell anybody.\n", h)
		}
	}
	return exitOK
}
