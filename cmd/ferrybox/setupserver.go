package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/serversetup"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// setupPoll is how often the CLI asks the daemon how a setup goes.
var setupPoll = 500 * time.Millisecond

// setupWanted is what the flags of setup-server ask for.
type setupWanted struct {
	user, key       string
	addons, without []string
	inputs          map[string]map[string]string // by step
	explicit        map[string]bool              // steps that a flag names
}

func (w *setupWanted) set(step, input, value string) {
	if w.inputs[step] == nil {
		w.inputs[step] = map[string]string{}
	}
	w.inputs[step][input] = value
	w.explicit[step] = true
}

func words(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
}

func runSetupServer(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("setup-server", stderr)
	want := setupWanted{inputs: map[string]map[string]string{}, explicit: map[string]bool{}}
	workspace := fs.String("workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	look := fs.Bool("look", false, "only look at the server, and change nothing")
	dry := fs.Bool("dry-run", false, "show the plan, then stop")
	fs.StringVar(&want.user, "user", "", "`name` of the user to make and log in with (default deploy)")
	fs.StringVar(&want.key, "key", "", "the ferrybox `key` that user logs in with (default: the one the host uses now)")
	fs.Func("addons", "also install these addons, a comma-separated `list`: see "+prog+" plugins ls", func(v string) error { want.addons = append(want.addons, words(v)...); return nil })
	fs.Func("without", "leave these steps out, a comma-separated `list`, for example firewall", func(v string) error { want.without = append(want.without, words(v)...); return nil })
	step := func(flag, step, input, usage string) {
		fs.Func(flag, usage, func(v string) error { want.set(step, input, v); return nil })
	}
	step("swap", "swap", "size", "add a swap file of this `size`, for example 2G")
	step("hostname", "hostname", "hostname", "give the server this `name`")
	step("timezone", "timezone", "timezone", "set the time `zone`, for example Europe/Berlin")
	fs.Func("input", "a `value` that a step asks for, as step.name=value (repeat)", func(v string) error {
		name, value, ok := strings.Cut(v, "=")
		id, input, ok2 := strings.Cut(name, ".")
		if !ok || !ok2 || id == "" || input == "" {
			return errors.New("write it as step.name=value")
		}
		want.set(id, input, value)
		return nil
	})
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	verbose := fs.Bool("v", false, "show each step's log while it runs")
	resume := fs.Bool("resume", false, "go on with the host's last setup")
	status := fs.Bool("status", false, "show the host's last setup")
	cancel := fs.Bool("cancel", false, "end the running setup after the step it is in")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" setup-server [-look | -dry-run] [-user name] [-key key] [-addons list] [-without list]")
		fmt.Fprintln(stderr, "                    [-swap size] [-hostname name] [-timezone zone] [-input step.name=value]... [-yes] host")
		fmt.Fprintln(stderr, "       "+prog+" setup-server -status | -resume | -cancel  host")
		fmt.Fprintln(stderr, "Turns a new server (Ubuntu 22.04, 24.04 or 26.04, Debian 12 or 13) into a ready one: updates, a user of")
		fmt.Fprintln(stderr, "your own with your key, a firewall, no login for root or with a password, and automatic updates.")
		fmt.Fprintln(stderr, "ferrybox looks at the server, shows the plan and asks. If a new login does not work after a change")
		fmt.Fprintln(stderr, "to the firewall or SSH, the server undoes that change by itself.")
		fmt.Fprintln(stderr, "The daemon does the work ("+prog+" serve). The scripts are in "+prog+" plugins show.")
		fs.PrintDefaults()
	}
	pos, code, ok := parseMixed(fs, args)
	if !ok {
		return code
	}
	modes := 0
	for _, on := range []bool{*look, *dry, *status, *resume, *cancel} {
		if on {
			modes++
		}
	}
	choosing := want.user != "" || want.key != "" || len(want.addons)+len(want.without)+len(want.inputs) > 0
	if len(pos) != 1 || modes > 1 || choosing && modes == 1 && !*dry {
		fs.Usage()
		return exitUsage
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ws, err := daemon.ResolveWorkspace(*workspace)
	if err == nil {
		c := &setupClient{c: api.NewSocketClient(ws.SocketPath()), out: stdout, err: stderr, host: pos[0], yes: *yes, verbose: *verbose}
		switch {
		case *look:
			_, err = c.look(ctx)
		case *status:
			err = c.status(ctx)
		case *resume:
			err = c.act(ctx, "resume")
		case *cancel:
			err = c.act(ctx, "cancel")
		default:
			err = c.start(ctx, want, *dry)
		}
	}
	return setupFail(stderr, "setup-server", err)
}

func setupFail(stderr io.Writer, name string, err error) int {
	var ee exitErr
	switch {
	case err == nil:
		return exitOK
	case errors.As(err, &ee):
		if ee.msg != "" {
			fmt.Fprintln(stderr, ee.msg)
		}
		return ee.code
	case errors.Is(err, api.ErrNotRunning):
		err = fmt.Errorf("%w; this needs the daemon (%s serve)", err, prog)
	}
	fmt.Fprintf(stderr, "%s %s: %v\n", prog, name, err)
	return exitError
}

type setupClient struct {
	c            *api.Client
	out, err     io.Writer
	host         string
	yes, verbose bool
	asked        string // the question of ssh that the user was told about
}

func (c *setupClient) path(rest string) string {
	return "/v1/hosts/" + url.PathEscape(c.host) + "/setup" + rest
}

// questions tells the user when ssh waits for an answer.
func (c *setupClient) questions(ctx context.Context) {
	var list struct {
		Prompts []sshm.PromptView `json:"prompts"`
	}
	if c.c.Get(ctx, "/v1/prompts", &list) != nil {
		return
	}
	for _, p := range list.Prompts {
		if p.Host == c.host && p.ID != c.asked {
			c.asked = p.ID
			fmt.Fprintln(c.err, "ssh is asking something: answer it with \""+prog+" prompts\" in another terminal, or on the dashboard.")
		}
	}
}

func (c *setupClient) look(ctx context.Context) (serversetup.Look, error) {
	fmt.Fprintf(c.err, "Looking at %s...\n", c.host)
	wctx, stop := context.WithCancel(ctx)
	quiet := make(chan struct{})
	go func() {
		defer close(quiet)
		for pause(wctx, 4*setupPoll) == nil {
			c.questions(wctx)
		}
	}()
	var l serversetup.Look
	err := c.c.Do(ctx, http.MethodPost, c.path("/look"), nil, &l)
	stop()
	<-quiet
	if err != nil {
		return l, err
	}
	yesNo := func(b bool, yes, no string) string {
		if b {
			return yes
		}
		return no
	}
	tw := tabwriter.NewWriter(c.out, 0, 4, 2, ' ', 0)
	row := func(k, v string) { fmt.Fprintf(tw, "%s\t%s\n", k, v) }
	row("System", strings.TrimSpace(l.OS.Name+" "+l.Arch))
	row("You log in as", l.User+yesNo(l.Root, "", map[string]string{"free": ", who can use sudo", "password": ", whose sudo asks for a password", "none": ", who may not use sudo"}[l.Sudo]))
	row("Root's login", map[string]string{"yes": "allowed", "prohibit-password": "with a key only", "no": "off", "": "not known"}[l.SSH.RootLogin])
	row("Password login", yesNo(l.SSH.RootLogin == "", "not known", yesNo(l.SSH.PasswordLogin, "allowed", "off")))
	row("Firewall", l.Firewall)
	var open []string
	for _, o := range l.Listening {
		open = append(open, o.String())
	}
	row("Ports in use", cmp.Or(strings.Join(open, ", "), "none"))
	row("Docker", yesNo(l.Docker, "installed", "not installed"))
	if l.MemoryMB > 0 {
		row("Memory", fmt.Sprintf("%.1f GB", float64(l.MemoryMB)/1024))
		row("Free disk", fmt.Sprintf("%.1f GB", float64(l.DiskFreeMB)/1024))
	}
	row("Swap", yesNo(l.SwapMB > 0, fmt.Sprintf("%d MB", l.SwapMB), "none"))
	row("Host name", l.Hostname)
	row("Time zone", l.Timezone)
	if l.RebootNeeded {
		row("Restart", "needed, updates wait for it")
	}
	var applied []string
	for _, a := range l.Applied {
		applied = append(applied, a.ID)
	}
	if len(applied) > 0 {
		row("Set up before", strings.Join(applied, ", "))
	}
	tw.Flush()
	switch {
	case !l.OS.Supported:
		fmt.Fprintln(c.out, "\nferrybox cannot set this server up: "+l.OS.Why+".")
	case l.New:
		fmt.Fprintln(c.out, "\nThis server looks new: "+strings.Join(l.Reasons, ", ")+".")
	}
	return l, nil
}

// request is the plan's request: the base steps that everybody should have
// and that are not done, and what the flags say.
func (w setupWanted) request(all []serversetup.Plugin, l serversetup.Look) (serversetup.PlanRequest, error) {
	req := serversetup.PlanRequest{Key: w.key, Steps: []serversetup.StepRequest{}}
	known := func(what string, ids []string) error {
		for _, id := range ids {
			if !slices.ContainsFunc(all, func(p serversetup.Plugin) bool { return p.ID == id }) {
				return exitErr{exitUsage, fmt.Sprintf("%s: there is no step %q; see %s plugins ls", what, id, prog)}
			}
		}
		return nil
	}
	named := make([]string, 0, len(w.inputs))
	for id := range w.inputs {
		named = append(named, id)
	}
	if err := errors.Join(known("-addons", w.addons), known("-without", w.without), known("-input", named)); err != nil {
		return req, err
	}
	if w.user != "" {
		w.set("user", "name", w.user)
	}
	// An addon brings the addons that it needs (dokploy: docker). The plan
	// shows them like the others.
	var needed []string
	for _, p := range all {
		if slices.Contains(w.addons, p.ID) {
			needed = append(needed, p.Needs...)
		}
	}
	for _, p := range all {
		on := p.Base && !p.Optional && l.Steps[p.ID] != "done"
		if p.ID == "user" && !l.Root && l.Sudo == "free" {
			on = false // the user that logs in is one already
		}
		on = on || w.explicit[p.ID] || slices.Contains(w.addons, p.ID) || p.Optional && slices.Contains(needed, p.ID) && l.Steps[p.ID] != "done"
		if on && !slices.Contains(w.without, p.ID) {
			req.Steps = append(req.Steps, serversetup.StepRequest{ID: p.ID, Inputs: w.inputs[p.ID]})
		}
	}
	return req, nil
}

func (c *setupClient) plugins(ctx context.Context) ([]serversetup.Plugin, error) {
	var list struct{ Plugins []serversetup.Plugin }
	err := c.c.Get(ctx, "/v1/plugins", &list)
	return list.Plugins, err
}

func (c *setupClient) start(ctx context.Context, want setupWanted, dry bool) error {
	l, err := c.look(ctx)
	if err != nil {
		return err
	}
	if !l.OS.Supported {
		return exitErr{code: exitError}
	}
	all, err := c.plugins(ctx)
	if err != nil {
		return err
	}
	req, err := want.request(all, l)
	if err != nil {
		return err
	}
	if len(req.Steps) == 0 {
		fmt.Fprintln(c.out, "\nThere is nothing to do: every base step is done. Addons: "+prog+" plugins ls")
		return nil
	}
	var p serversetup.Plan
	if err := c.c.Do(ctx, http.MethodPost, c.path("/plan"), req, &p); err != nil {
		return err
	}
	c.print(p)
	if len(p.Problems) > 0 {
		return exitErr{exitError, "This setup cannot start. Nothing was changed."}
	}
	if dry {
		fmt.Fprintln(c.out, "\nNothing was changed.")
		return nil
	}
	// The yes is for the plan on the screen: a token is only sent back with
	// one for the same plan.
	read, said, token := p.Hash, c.yes, ""
	for {
		var run serversetup.Run
		var ask serversetup.Ask
		var se *api.StatusError
		err := c.c.Do(ctx, http.MethodPost, c.path("/runs")+"?confirm="+url.QueryEscape(token), req, &run)
		if err == nil {
			if token == "" {
				return errors.New("the daemon did not ask to confirm")
			}
			return c.follow(ctx, run)
		}
		if !errors.As(err, &se) || se.Code != http.StatusConflict || json.Unmarshal(se.Body, &ask) != nil || ask.Confirm == "" {
			return err
		}
		if ask.Plan.Hash != read {
			fmt.Fprintln(c.err, "\nThe plan changed meanwhile.")
			c.print(ask.Plan)
			if c.yes {
				return exitErr{exitError, "Nothing was changed: -yes was for the plan before."}
			}
			read, said = ask.Plan.Hash, false
		}
		if !said {
			if !confirm(c.err, fmt.Sprintf("\nSet up %s like this?", c.host)) {
				return exitErr{exitError, "Nothing was changed."}
			}
			said = true
		}
		token = ask.Confirm
	}
}

func (c *setupClient) print(p serversetup.Plan) {
	fmt.Fprintf(c.out, "\nPlan for %s:\n\n", p.Host)
	for i, s := range p.Steps {
		done := ""
		if s.State == "done" {
			done = " (done already)"
		}
		fmt.Fprintf(c.out, "%2d. %s%s\n    %s\n", i+1, s.Name, done, s.Summary)
		for _, o := range s.Ports {
			fmt.Fprintf(c.out, "    Port %d/%s: %s\n", o.Port, o.Proto, o.Why)
		}
		if s.Trusts != "" {
			fmt.Fprintf(c.out, "    Trusts: %s\n", s.Trusts)
		}
		for _, n := range s.Notes {
			fmt.Fprintf(c.out, "    Note: %s\n", n)
		}
		if s.Guarded {
			fmt.Fprintf(c.out, "    If a new login does not work after it, the server undoes it within %d seconds\n", p.GuardSeconds)
		}
	}
	switch p.After.HostEntry {
	case serversetup.EntryChanged:
		fmt.Fprintf(c.out, "\nAfterwards ferrybox changes its entry for %s, with a backup:\n%s\n", p.Host, indent(p.After.Lines))
	case serversetup.EntryShown:
		fmt.Fprintf(c.out, "\n%s is in your own ssh config, which ferrybox does not edit. Afterwards it needs these lines:\n%s\n", p.Host, indent(p.After.Lines))
	}
	for _, w := range p.Warnings {
		fmt.Fprintln(c.err, "Note: "+w)
	}
	for _, w := range p.Problems {
		fmt.Fprintln(c.err, "Problem: "+w)
	}
}

func indent(s string) string { return "  " + strings.ReplaceAll(s, "\n", "\n  ") }

// follow prints how each step goes until the setup ends.
func (c *setupClient) follow(ctx context.Context, run serversetup.Run) error {
	fmt.Fprintln(c.out)
	was, logs := map[string]string{}, map[string]int64{}
	for {
		for i, s := range run.Steps {
			if s.State != was[s.ID] && s.State != serversetup.StepWaiting {
				fmt.Fprintf(c.out, "%d/%d %s: %s\n", i+1, len(run.Steps), s.Name, stepWord(s))
			}
			was[s.ID] = s.State
			if c.verbose && s.State != serversetup.StepWaiting {
				logs[s.ID] = c.log(ctx, run.ID, s.ID, logs[s.ID])
			}
		}
		if run.State != serversetup.RunRunning {
			break
		}
		c.questions(ctx)
		if err := pause(ctx, setupPoll); err != nil {
			return exitErr{exitError, "ferrybox goes on with it. See " + prog + " setup-server -status " + c.host + ", or -cancel to stop."}
		}
		if err := c.c.Get(ctx, "/v1/setup-runs/"+url.PathEscape(run.ID), &run); err != nil {
			if ctx.Err() != nil {
				continue
			}
			return err
		}
	}
	fmt.Fprintln(c.out)
	c.end(ctx, run)
	if run.State != serversetup.RunDone {
		return exitErr{code: exitError}
	}
	return nil
}

func stepWord(s serversetup.Step) string {
	word := map[string]string{serversetup.StepPutBack: "put back", serversetup.StepSkipped: "done already", serversetup.StepUnknown: "not known"}[s.State]
	return cmp.Or(word, s.State)
}

// log prints a step's log from after on and returns where it ends.
func (c *setupClient) log(ctx context.Context, run, step string, after int64) int64 {
	for {
		var part struct {
			Text string
			Next int64
		}
		if err := c.c.Get(ctx, fmt.Sprintf("/v1/setup-runs/%s/log?step=%s&after=%d", url.PathEscape(run), url.QueryEscape(step), after), &part); err != nil || part.Next <= after {
			return after
		}
		io.WriteString(c.out, part.Text)
		after = part.Next
	}
}

// end says how a setup ended, and what is left to the user.
func (c *setupClient) end(ctx context.Context, run serversetup.Run) {
	done := 0
	var bad *serversetup.Step
	for i, s := range run.Steps {
		switch s.State {
		case serversetup.StepDone, serversetup.StepSkipped:
			done++
		case serversetup.StepFailed, serversetup.StepPutBack, serversetup.StepUnknown:
			if bad == nil {
				bad = &run.Steps[i]
			}
		}
	}
	fmt.Fprintf(c.out, "%s: %s, %d of %d steps done\n", run.Host, run.State, done, len(run.Steps))
	if run.Error != "" {
		fmt.Fprintln(c.out, indent(run.Error))
	}
	if bad != nil && !c.verbose {
		if lines := c.tail(ctx, run.ID, bad.ID); lines != "" {
			fmt.Fprintf(c.out, "The end of the log of %s:\n%s\n", bad.Name, indent(lines))
		}
	}
	for _, s := range run.Steps {
		if u := s.Facts["login_url"]; u != "" {
			fmt.Fprintf(c.out, "%s waits for you to log in: %s\n", s.Name, u)
		}
		c.adminPage(run.Host, s)
		if s.Facts["reboot_needed"] != "" {
			fmt.Fprintf(c.out, "The updates need a restart, when it suits you: %s ssh %s sudo reboot\n", prog, run.Host)
		}
	}
	secured := slices.ContainsFunc(run.Steps, func(s serversetup.Step) bool {
		return s.ID == "sshd" && (s.State == serversetup.StepDone || s.State == serversetup.StepSkipped)
	})
	if run.After.HostEntry == serversetup.EntryShown && (secured || run.State == serversetup.RunDone) {
		if secured {
			fmt.Fprintf(c.out, "root's login is off now, so ssh %s as root no longer works until you change its entry in your own ssh config:\n%s\n", run.Host, indent(run.After.Lines))
		} else {
			fmt.Fprintf(c.out, "To log in as the new user, change the entry of %s in your own ssh config:\n%s\n", run.Host, indent(run.After.Lines))
		}
	}
	switch run.State {
	case serversetup.RunDone:
	case serversetup.RunRunning:
		fmt.Fprintln(c.out, "ferrybox is working on it now.")
	default:
		fmt.Fprintf(c.out, "What is done stays. Go on with: %s setup-server -resume %s\n", prog, run.Host)
	}
}

// adminPage says how to reach the admin page of an addon that has one. Its
// first visitor becomes the admin, so this comes with the end of the setup.
func (c *setupClient) adminPage(host string, s serversetup.Step) {
	ports := strings.Split(s.Facts["admin_ports"], ",")
	if ports[0] == "" {
		return
	}
	fmt.Fprintf(c.out, "\nOpen %s's admin page now and make the first account. Whoever opens it first becomes its admin.\n", s.Name)
	if s.Facts["admin_page"] == "public" {
		fmt.Fprintf(c.out, "It is open to the whole internet: http://<address of %s>:%s\n", host, ports[0])
	} else {
		fmt.Fprintln(c.out, "Only a tunnel reaches it. Open one, then the page:")
		for _, p := range ports {
			fmt.Fprintf(c.out, "  %s forwards add %s -L %s:localhost:%s\n", prog, host, p, p)
		}
		fmt.Fprintf(c.out, "  http://localhost:%s\n", ports[0])
	}
	if s.ID == "coolify" {
		fmt.Fprintln(c.out, "Coolify takes the first account only in the 10 minutes after it starts. Later, run this first: "+prog+" ssh "+host+" sudo docker restart coolify")
	}
}

// tail is the end of a step's log.
func (c *setupClient) tail(ctx context.Context, run, step string) string {
	var b strings.Builder
	(&setupClient{c: c.c, out: &b}).log(ctx, run, step, 0)
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	return strings.Join(lines[max(0, len(lines)-15):], "\n")
}

// last is the host's newest setup.
func (c *setupClient) last(ctx context.Context) (serversetup.Run, error) {
	var got struct{ Runs []serversetup.Run }
	if err := c.c.Get(ctx, c.path(""), &got); err != nil {
		return serversetup.Run{}, err
	}
	if len(got.Runs) == 0 {
		return serversetup.Run{}, fmt.Errorf("ferrybox has not set %s up yet", c.host)
	}
	return got.Runs[0], nil
}

func (c *setupClient) status(ctx context.Context) error {
	run, err := c.last(ctx)
	if err != nil {
		return err
	}
	for i, s := range run.Steps {
		fmt.Fprintf(c.out, "%d/%d %s: %s\n", i+1, len(run.Steps), s.Name, stepWord(s))
		if s.Detail != "" {
			fmt.Fprintln(c.out, "    "+strings.ReplaceAll(s.Detail, "\n", "\n    "))
		}
	}
	fmt.Fprintln(c.out)
	c.end(ctx, run)
	return nil
}

func (c *setupClient) act(ctx context.Context, what string) error {
	run, err := c.last(ctx)
	if err != nil {
		return err
	}
	if err := c.c.Post(ctx, "/v1/setup-runs/"+url.PathEscape(run.ID)+"/"+what, &run); err != nil {
		return err
	}
	if what == "cancel" {
		fmt.Fprintln(c.err, "It ends after the step it is in.")
	}
	return c.follow(ctx, run)
}

var pluginsCommands = []command{
	{"ls", "list the steps and addons of a server setup", pluginsList},
	{"show", "show what one does, with its scripts: show <id>", pluginsShow},
}

func runPlugins(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("plugins", stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" plugins ls | show <id>")
		fmt.Fprintln(stderr, "The steps and addons that "+prog+" setup-server can run on a server.")
		writeCommands(stderr, pluginsCommands)
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	args = fs.Args()
	if len(args) == 0 {
		return pluginsList(nil, stdout, stderr)
	}
	for _, c := range pluginsCommands {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, prog+" plugins: unknown command %q\n", args[0])
	return exitUsage
}

// The plugins are in this binary, so these two need no daemon.
func pluginsList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("plugins ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" plugins ls: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	all := serversetup.Builtin()
	if *asJSON {
		return printJSON(stdout, stderr, all)
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tKIND\tWHAT IT DOES")
	for _, p := range all {
		kind := "addon"
		if p.Base {
			kind = "base"
			if p.Optional {
				kind = "base, optional"
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", p.ID, kind, p.Summary)
	}
	tw.Flush()
	return exitOK
}

func pluginsShow(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("plugins show", stderr)
	fs.Usage = func() { fmt.Fprintln(stderr, "Usage: "+prog+" plugins show <id>"); fs.PrintDefaults() }
	pos, code, ok := parseMixed(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fs.Usage()
		return exitUsage
	}
	all := serversetup.Builtin()
	i := slices.IndexFunc(all, func(p serversetup.Plugin) bool { return p.ID == pos[0] })
	if i < 0 {
		fmt.Fprintf(stderr, "%s plugins show: there is no %q; see %s plugins ls\n", prog, pos[0], prog)
		return exitError
	}
	p := all[i]
	fmt.Fprintf(stdout, "%s (%s, version %s)\n%s\n", p.Name, p.ID, p.Version, p.Summary)
	line := func(k string, v ...string) {
		if s := strings.Join(v, ", "); s != "" {
			fmt.Fprintf(stdout, "%s: %s\n", k, s)
		}
	}
	line("Systems", p.OS...)
	line("Needs", p.Needs...)
	line("Not together with", p.Conflicts...)
	line("Trusts", p.Trusts)
	for _, o := range p.Ports {
		line("Port", fmt.Sprintf("%d/%s, %s", o.Port, o.Proto, o.Why))
	}
	for _, in := range p.Inputs {
		if p.ID == "user" && in.ID == "public_key" {
			continue // ferrybox fills it in
		}
		def := ""
		if in.Default != "" {
			def = " (default " + in.Default + ")"
		}
		line("Asks for", fmt.Sprintf("-input %s.%s=... %s%s", p.ID, in.ID, in.Label, def))
	}
	for _, n := range p.Notes {
		line("Note", n)
	}
	fmt.Fprintln(stdout, "Scripts hash: "+p.Hash)
	for _, f := range p.Files {
		if strings.HasSuffix(f.Name, ".sh") {
			fmt.Fprintf(stdout, "\n---- %s\n%s", f.Name, f.Text)
		}
	}
	return exitOK
}

func completePlugins(context.Context) []string {
	var out []string
	for _, p := range serversetup.Builtin() {
		out = append(out, completeLine(p.ID, p.Summary))
	}
	return out
}
