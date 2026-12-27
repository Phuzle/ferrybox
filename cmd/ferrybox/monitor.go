package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/monitor"
	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// newMonitor is the monitoring of servers, by the hosts of the ssh settings.
func newMonitor(config *sshm.Watcher, askpass *sshm.Askpass) *monitor.Service {
	var mu sync.Mutex
	var last *sshm.Config
	var hosts map[string]string
	s := &monitor.Service{Version: version, Askpass: askpass, SSHHosts: func() (map[string]string, bool) {
		c, _ := config.Config()
		mu.Lock()
		defer mu.Unlock()
		if c != last { // it asks every few seconds
			last, hosts = c, nil
			if c != nil {
				hosts = monitorHosts(c, sshm.LocalUser())
			}
		}
		return hosts, c != nil // nil: not read yet
	}}
	addProbe(s)
	return s
}

// monitorHosts are the hosts with user@name:port, by which one that was
// renamed is known again.
func monitorHosts(c *sshm.Config, me string) map[string]string {
	out := map[string]string{}
	for _, h := range c.Hosts(me) {
		if !h.Shadowed {
			out[h.Name] = fmt.Sprintf("%s@%s:%d", h.User, cmp.Or(h.HostName, h.Name), h.Port)
		}
	}
	return out
}

// monitorPoll is how often the command line asks how far a job is; tests
// shorten it.
var monitorPoll = 300 * time.Millisecond

// monitorSecret reads the sudo password; tests have no terminal.
var monitorSecret = readSecretLine

func monitorDo(ctx context.Context, method, path string, in, out any) error {
	ws, err := daemon.ResolveWorkspace(hostsWorkspace)
	if err != nil {
		return err
	}
	return dockerPlain(api.NewSocketClient(ws.SocketPath()).Do(ctx, method, "/v1/monitor"+path, in, out))
}

func monitorPath(host, rest string) string { return "/" + url.PathEscape(host) + rest }

const monitorUsage = `<host> on|off|status [flags]

on      puts a small program on the server that measures it, or updates it.
        ferrybox shows what it will put there, and asks first.
off     takes it away again. The figures from before stay here. If other
        ferryboxes monitor the server too, only your rules go; -everyone takes
        the program off for all of them.
status  says how it goes.
`

func hostsMonitor(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("hosts monitor", stderr)
	asJSON := fs.Bool("json", false, "print the result as JSON")
	yes := fs.Bool("y", false, "do not ask")
	health := fs.Bool("health", false, "on: also ask Docker there for health checks, as root (-health=false ends that)")
	forget := fs.Bool("forget", false, "off: only here, for a server that is gone for good")
	everyone := fs.Bool("everyone", false, "off: also for the other ferryboxes that monitor the server")
	drop := fs.Bool("delete-history", false, "off: also delete the figures from before")
	pos, code, ok := syncArgs(fs, args, monitorUsage, 1, 2, stderr)
	if !ok {
		return code
	}
	host, do := pos[0], "status"
	if len(pos) == 2 {
		do = pos[1]
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["health"] && do != "on" || (set["forget"] || set["delete-history"] || set["everyone"]) && do != "off" || *forget && *everyone {
		fs.Usage()
		return exitUsage
	}
	ctx := context.Background()
	var err error
	switch do {
	case "status":
		var h monitor.Host
		if err = monitorDo(ctx, http.MethodGet, monitorPath(host, ""), nil, &h); err == nil {
			if *asJSON {
				return printJSON(stdout, stderr, h)
			}
			monitorStatus(stdout, h)
		}
	case "on":
		var part *bool
		if set["health"] {
			part = health
		}
		err = monitorOn(ctx, host, part, *yes, *asJSON, stdout, stderr)
	case "off":
		err = monitorOff(ctx, host, *forget, *everyone, *drop, *yes, *asJSON, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "%s: it is on, off or status, not %q\n", fs.Name(), do)
		return exitUsage
	}
	switch {
	case errors.Is(err, errSaidNo):
		return exitError
	case err != nil:
		return syncFail(fs, stderr, err)
	}
	return exitOK
}

// errSaidNo: the user did not want to, and was told that nothing happened.
var errSaidNo = errors.New("nothing was changed")

func monitorAsk(yes bool, stderr io.Writer, question string) error {
	if yes {
		return nil
	}
	if !stdinIsTTY() {
		return errors.New("it asks first, so it needs -y without a terminal")
	}
	if !confirm(stderr, question) {
		fmt.Fprintln(stderr, "Nothing was changed.")
		return errSaidNo
	}
	return nil
}

func monitorOn(ctx context.Context, host string, health *bool, yes, asJSON bool, stdout, stderr io.Writer) error {
	fmt.Fprintf(stderr, "Looking at %s. Nothing is changed yet.\n", host)
	var c monitor.Check
	if err := monitorDo(ctx, http.MethodGet, monitorPath(host, "/check"), nil, &c); err != nil {
		return err
	}
	if !c.Can {
		return errors.New(c.Reason)
	}
	if len(c.Others) > 0 {
		fmt.Fprintf(stderr, "Also monitored by %s.\nThe figures are the same for all. Your alert rules and channels are your own.\n", monitorOthers(c.Others))
	}
	if c.Joins {
		fmt.Fprintf(stderr, "%s, %s, kernel %s. The program is there already (%s), and stays as it is:\n", c.OS, c.Arch, c.Kernel, c.Installed)
	} else {
		fmt.Fprintf(stderr, "%s, %s, kernel %s. ferrybox puts this there:\n", c.OS, c.Arch, c.Kernel)
	}
	tw := tabwriter.NewWriter(stderr, 0, 4, 2, ' ', 0)
	for _, f := range c.Files {
		if with := health != nil && *health || health == nil && c.Health; !with && strings.Contains(f.Path, "ferrybox-health") {
			continue
		}
		fmt.Fprintf(tw, "  %s\t%s\n", f.Path, f.What)
	}
	tw.Flush()
	if !c.Joins {
		fmt.Fprintf(stderr, "The program is %s large. ", sizeText(c.Size))
	}
	if c.Root == "password" {
		fmt.Fprintf(stderr, "This needs the password of %s for sudo, once.", c.User)
	}
	fmt.Fprintln(stderr)
	if err := monitorAsk(yes, stderr, "Switch monitoring on for "+host+"?"); err != nil {
		return err
	}
	var j monitor.Job
	if err := monitorDo(ctx, http.MethodPost, monitorPath(host, ""), monitor.SwitchOn{Health: health}, &j); err != nil {
		return err
	}
	j, err := monitorFollow(ctx, host, j, stderr)
	if err != nil {
		return err
	}
	var h monitor.Host
	if err := monitorDo(ctx, http.MethodGet, monitorPath(host, ""), nil, &h); err != nil {
		return err
	}
	if asJSON {
		printJSON(stdout, stderr, h)
		return nil
	}
	word := "is monitored now"
	if j.Kind == monitor.JobUpdate && !c.Joins {
		word = "has the newest program now"
	}
	fmt.Fprintf(stdout, "%s %s. See its figures: %s hosts usage %s\n", host, word, prog, host)
	return nil
}

func monitorOff(ctx context.Context, host string, forget, everyone, drop, yes, asJSON bool, stdout, stderr io.Writer) error {
	question := "Take the program off " + host + "? Its figures stay here."
	var others []monitor.Other
	if !forget {
		var h monitor.Host
		if err := monitorDo(ctx, http.MethodGet, monitorPath(host, ""), nil, &h); err != nil {
			return err
		}
		others = h.Others
	}
	switch {
	case len(others) > 0 && everyone:
		question = fmt.Sprintf("Take the program off %s for everybody? It is also monitored by %s: they get no alerts and no new figures from it any more.", host, monitorOthers(others))
	case len(others) > 0:
		question = fmt.Sprintf("Take your alert rules off %s? The program stays, as it is also monitored by %s.", host, monitorOthers(others))
	}
	switch {
	case len(others) > 0 && drop:
		question += " Its figures here are deleted, and cannot be brought back."
	case len(others) > 0:
		question += " Its figures stay here."
	case forget && drop:
		question = "Forget " + host + ", with its figures here? The server is not asked, so the program stays there."
	case forget:
		question = "Stop asking " + host + "? The server is not asked, so the program stays there. Its figures stay here."
	case drop:
		question = "Take the program off " + host + ", and delete its figures here? They cannot be brought back."
	}
	if err := monitorAsk(yes, stderr, question); err != nil {
		return err
	}
	q := url.Values{"history": {"keep"}}
	if drop {
		q.Set("history", "remove")
	}
	if forget {
		q.Set("forget", "1")
	}
	if everyone {
		q.Set("everyone", "1")
	}
	var j monitor.Job
	if err := monitorDo(ctx, http.MethodDelete, monitorPath(host, "?"+q.Encode()), nil, &j); err != nil {
		return err
	}
	j, err := monitorFollow(ctx, host, j, stderr)
	if err != nil {
		return err
	}
	if asJSON {
		printJSON(stdout, stderr, j)
		return nil
	}
	fmt.Fprintf(stdout, "%s is not monitored any more.\n", host)
	return nil
}

// monitorFollow says each step of a job as it begins, and asks for the sudo
// password if it is needed.
func monitorFollow(ctx context.Context, host string, j monitor.Job, stderr io.Writer) (monitor.Job, error) {
	said, asked := map[string]bool{}, ""
	for {
		for _, s := range j.Steps {
			if s.State != monitor.StepWaiting && !said[s.ID] {
				said[s.ID] = true
				fmt.Fprintf(stderr, "- %s\n", s.Text)
			}
		}
		switch {
		case j.State == monitor.StepFailed:
			return j, errors.New(j.Error)
		case j.State == monitor.StepDone:
			return j, nil
		case j.Prompt != nil && j.Prompt.ID != asked:
			asked = j.Prompt.ID
			if !stdinIsTTY() {
				fmt.Fprintf(stderr, "%s Answer in the dashboard, or with: %s prompts answer %s\n", j.Prompt.Text, prog, asked)
				break
			}
			if err := monitorPassword(ctx, j.Prompt, stderr); err != nil {
				return j, err
			}
		}
		select {
		case <-time.After(monitorPoll):
		case <-ctx.Done():
			return j, ctx.Err()
		}
		var now monitor.Job
		if err := monitorDo(ctx, http.MethodGet, monitorPath(host, "/job"), nil, &now); err != nil {
			return j, err
		}
		if now.ID != j.ID {
			return j, errors.New("something else began to change it meanwhile")
		}
		j = now
	}
}

func monitorPassword(ctx context.Context, p *monitor.Prompt, stderr io.Writer) error {
	answer, err := monitorSecret(stderr, strings.TrimSpace(p.Text)+" ferrybox does not keep it: ")
	if err != nil {
		return err
	}
	ws, err := daemon.ResolveWorkspace(hostsWorkspace)
	if err != nil {
		return err
	}
	req := sshm.AnswerRequest{Answer: string(answer)}
	store.Wipe(answer)
	err = api.NewSocketClient(ws.SocketPath()).Do(ctx, http.MethodPost, "/v1/prompts/"+p.ID+"/answer", req, nil)
	var no *api.StatusError
	if errors.As(err, &no) && no.Code == http.StatusNotFound {
		return nil // answered in the dashboard meanwhile
	}
	return dockerPlain(err)
}

func monitorSince(t *time.Time) string {
	if t == nil {
		return "never"
	}
	d := hostsNow().Sub(*t)
	switch {
	case d < 5*time.Second:
		return "just now"
	case d < 2*time.Minute:
		return strconv.Itoa(int(d.Seconds())) + " seconds ago"
	case d < 2*time.Hour:
		return strconv.Itoa(int(d.Minutes())) + " minutes ago"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d.Hours())) + " hours ago"
	}
	return "on " + t.Local().Format("2 January 2006, 15:04")
}

// monitorOthers names the other ferryboxes that monitor a server.
func monitorOthers(list []monitor.Other) string {
	var who []string
	for _, o := range list {
		switch {
		case o.Old:
			who = append(who, "an older version")
		case o.User == "":
			who = append(who, "last there "+monitorSince(o.Seen))
		default:
			who = append(who, o.User+", last there "+monitorSince(o.Seen))
		}
	}
	word := "ferryboxes"
	if len(list) == 1 {
		word = "ferrybox"
	}
	return fmt.Sprintf("%d other %s (%s)", len(list), word, strings.Join(who, "; "))
}

func monitorStatus(w io.Writer, h monitor.Host) {
	word := map[monitor.State]string{
		monitor.StateOff: "off (its history is kept)", monitor.StateStarting: "on, no figures yet", monitor.StateOK: "on",
		monitor.StateQuiet: "on, but not heard from", monitor.StatePassword: "on, but ssh needs you", monitor.StateStopped: "on, but the program there does not run",
		monitor.StateOutdated: "on, but the program there is too old",
		monitor.StateLeft:     "on, but your alert rules have no place of their own there",
	}[h.State]
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "Monitoring\t%s\n", word)
	if h.OS != "" {
		fmt.Fprintf(tw, "Server\t%s, %d cores\n", h.OS, h.Cores)
	}
	if len(h.Others) > 0 {
		fmt.Fprintf(tw, "Also by\t%s\n", monitorOthers(h.Others))
	}
	fmt.Fprintf(tw, "Last heard\t%s\n", monitorSince(h.Heard))
	if h.Reason != "" {
		fmt.Fprintf(tw, "Why\t%s\n", h.Reason)
	}
	if h.Fix != "" {
		fmt.Fprintf(tw, "What to do\t%s\n", h.Fix)
	}
	if h.State != monitor.StateOff {
		if h.Version != "" {
			v := h.Version
			if h.Outdated {
				v += fmt.Sprintf(" (this ferrybox has a newer one: %s hosts monitor %s on)", prog, h.Host)
			}
			fmt.Fprintf(tw, "Program\t%s\n", v)
		}
		if h.Own != nil {
			fmt.Fprintf(tw, "It uses\t%.2f%% of one core, %s of memory, %s on disk\n", h.Own.CPU, sizeText(h.Own.Memory), sizeText(h.Own.Disk))
		}
		if h.Next != nil && h.State != monitor.StateOK {
			fmt.Fprintf(tw, "Asked again\tat %s\n", h.Next.Local().Format("15:04"))
		}
	}
	tw.Flush()
}

// hostUsage is the JSON of `ferrybox hosts usage`.
type hostUsage struct {
	Host    monitor.Host    `json:"host"`
	History monitor.History `json:"history"`
	Events  []monitor.Event `json:"events"`
}

func hostsUsageCmd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("hosts usage", stderr)
	long := fs.String("range", "24h", "how far back: `"+strings.Join(monitor.Ranges(), ", ")+"`")
	container := fs.String("container", "", "the past of one container, by its `name`")
	now := fs.Bool("now", false, "ask the server first, for the newest figures")
	asJSON := fs.Bool("json", false, "print it as JSON")
	pos, code, ok := syncArgs(fs, args, "<host> [flags]\n\nWhat a monitored server uses: now, and in the past.\n", 1, 1, stderr)
	if !ok {
		return code
	}
	host := pos[0]
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var out hostUsage
	method, rest := http.MethodGet, ""
	if *now {
		method, rest = http.MethodPost, "/collect"
	}
	if err := monitorDo(ctx, method, monitorPath(host, rest), nil, &out.Host); err != nil {
		return syncFail(fs, stderr, err)
	}
	q := url.Values{"range": {*long}}
	var events monitor.EventList
	if err := monitorDo(ctx, http.MethodGet, monitorPath(host, "/events?"+q.Encode()), nil, &events); err != nil {
		return syncFail(fs, stderr, err)
	}
	out.Events = events.Events
	if *container != "" {
		q.Set("container", *container)
	}
	if err := monitorDo(ctx, http.MethodGet, monitorPath(host, "/history?"+q.Encode()), nil, &out.History); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, out)
	}
	writeUsage(stdout, out, *long, *container)
	return exitOK
}

func writeUsage(w io.Writer, u hostUsage, long, container string) {
	h := u.Host
	fmt.Fprintf(w, "%s: %s, %d cores. Last heard %s.\n", h.Host, cmp.Or(h.OS, "not known yet"), h.Cores, monitorSince(h.Heard))
	if h.Reason != "" {
		fmt.Fprintf(w, "%s %s\n", h.Reason, h.Fix)
	}
	if h.Now == nil {
		fmt.Fprintln(w, "There are no figures yet.")
		return
	}
	n := h.Now
	fmt.Fprintln(w)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	percent := func(v float64) string { return fmt.Sprintf("%.1f%%", v) }
	bytes := func(v float64) string { return sizeText(int64(v)) }
	rate := func(v float64) string { return sizeText(int64(v)) + "/s" }
	line := func(what, now string, v, peaks []*float64, text func(float64) string) {
		average, highest, any := summed(v, peaks)
		if !any {
			fmt.Fprintf(tw, "%s\t%s\t\t\t\n", what, now)
			return
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", what, now, text(average), text(highest), spark(v, 24))
	}
	head := "THE LAST " + strings.ToUpper(long)
	if container != "" {
		var c monitor.Container
		for _, x := range h.Containers {
			if x.Name == container {
				c = x
			}
		}
		fmt.Fprintf(tw, "%s\tNOW\tAVERAGE\tHIGHEST\t%s\n", strings.ToUpper(container), head)
		line("CPU", percent(c.CPU), u.History.CPU, u.History.CPUMax, percent)
		line("Memory", sizeText(c.Memory), u.History.Memory, nil, bytes)
		tw.Flush()
		return
	}
	fmt.Fprintf(tw, "\tNOW\tAVERAGE\tHIGHEST\t%s\n", head)
	line("CPU", percent(n.CPU), u.History.CPU, u.History.CPUMax, percent)
	line("Load", fmt.Sprintf("%.2f", n.Load), u.History.Load, nil, func(v float64) string { return fmt.Sprintf("%.2f", v) })
	line("Memory", sizeText(n.Memory)+" of "+sizeText(n.MemoryTotal), u.History.Memory, nil, bytes)
	if n.SwapTotal > 0 {
		line("Swap", sizeText(n.Swap)+" of "+sizeText(n.SwapTotal), u.History.Swap, nil, bytes)
	}
	line("Disk read", rate(float64(n.Read)), u.History.Read, nil, rate)
	line("Disk write", rate(float64(n.Write)), u.History.Write, nil, rate)
	line("Network in", rate(float64(n.NetIn)), u.History.NetIn, nil, rate)
	line("Network out", rate(float64(n.NetOut)), u.History.NetOut, nil, rate)
	tw.Flush()
	if len(n.Disks) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(tw, "DISK\tUSED\tSIZE\tA DAY\tFULL IN")
		for _, d := range n.Disks {
			pace, full := "", ""
			if d.PerDay != nil {
				if pace = sizeText(max(*d.PerDay, -*d.PerDay)); *d.PerDay < 0 {
					pace = "-" + pace
				}
			}
			if d.FullInDays != nil {
				full = strconv.Itoa(int(math.Floor(*d.FullInDays))) + " days"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", d.Mount, sizeText(d.Used), sizeText(d.Size), pace, full)
		}
		tw.Flush()
	}
	if len(h.Containers) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(tw, "CONTAINER\tCPU\tMEMORY\tLIMIT\tOUT OF MEMORY TODAY")
		for _, c := range h.Containers {
			limit, kills := "none", ""
			if c.Limit > 0 {
				limit = sizeText(c.Limit)
			}
			if c.Kills > 0 {
				kills = strconv.Itoa(c.Kills)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", c.Name, percent(c.CPU), sizeText(c.Memory), limit, kills)
		}
		tw.Flush()
	}
	if len(u.Events) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "WHAT HAPPENED")
		for i, e := range u.Events {
			if i == 10 {
				fmt.Fprintf(w, "and %d more: -json has them\n", len(u.Events)-i)
				break
			}
			fmt.Fprintf(tw, "%s\t%s\n", e.At.Local().Format("2 Jan 15:04"), eventText(e))
		}
		tw.Flush()
	}
}

func eventText(e monitor.Event) string {
	what := cmp.Or(e.Container, strings.Join(e.Containers, ", "))
	long := ""
	if e.Ended != nil {
		if d := e.Ended.Sub(e.At).Round(time.Minute); d >= time.Minute {
			long = " for " + strings.TrimSuffix(d.String(), "0s")
		}
	}
	switch e.Kind {
	case probe.EventBoot:
		if e.Clean {
			return "The server was restarted, and was off" + cmp.Or(long, " for less than a minute")
		}
		return "The server went off without a shutdown" + long
	case probe.EventStart:
		return "Nothing was measured" + long + ": the program was started again"
	case probe.EventOOM:
		text := cmp.Or(what, "A program") + " was ended because memory ran out"
		if len(e.Times) > 1 {
			text += fmt.Sprintf(", %d times", len(e.Times))
		}
		if e.Limit > 0 {
			text += " (its limit is " + sizeText(e.Limit) + ")"
		}
		return text
	case probe.EventNew:
		return "New container: " + what
	case probe.EventGone:
		return "Container gone: " + what
	case monitor.EventRestarted:
		if e.Count > 1 {
			return fmt.Sprintf("%s was started again, %d times", what, e.Count)
		}
		return what + " was started again"
	case monitor.EventReplaced:
		return "Container replaced by a new one: " + what
	case probe.EventUnhealthy:
		if e.Open {
			return what + " fails its health check"
		}
		return what + " failed its health check" + long
	case probe.EventClock:
		return "The clock of the server jumped"
	case probe.EventFreed:
		return sizeText(e.Bytes) + " was freed on " + cmp.Or(e.Mount, "a disk")
	case monitor.EventSilent:
		if e.Open {
			return "The server does not answer"
		}
		return "The server did not answer" + long
	case monitor.EventLater:
		return "The server could not be reached" + long + ". It went on measuring, and ferrybox collected that later"
	case monitor.EventStopped:
		if e.Open {
			return "The program there does not run"
		}
		return "The program there did not run" + long
	}
	return strings.TrimSpace(e.Kind + " " + what)
}

// summed is the average of what was measured, and the highest.
func summed(v, peaks []*float64) (average, highest float64, any bool) {
	n := 0
	for i, x := range v {
		if x == nil {
			continue
		}
		n++
		average += *x
		if i < len(peaks) && peaks[i] != nil {
			highest = max(highest, *peaks[i])
		}
		highest = max(highest, *x)
	}
	if n == 0 {
		return 0, 0, false
	}
	return average / float64(n), highest, true
}

// spark draws values as a line of n small bars, from 0 to their highest. A
// time that nobody measured is a gap.
func spark(v []*float64, n int) string {
	bars := []rune("▁▂▃▄▅▆▇█")
	means := make([]float64, n)
	most := 0.0
	for i := range means {
		part := v[len(v)*i/n : len(v)*(i+1)/n]
		if average, _, any := summed(part, nil); any {
			means[i] = average
			most = max(most, average)
		} else {
			means[i] = -1
		}
	}
	var b strings.Builder
	for _, m := range means {
		switch {
		case m < 0:
			b.WriteRune(' ')
		case most == 0:
			b.WriteRune(bars[0])
		default:
			b.WriteRune(bars[min(len(bars)-1, int(m/most*float64(len(bars))))])
		}
	}
	return b.String()
}

// monitoredOf are those of names that ferrybox monitors, as far as a running
// ferrybox says so: a hint when hosts are removed.
func monitoredOf(names []string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var out []string
	for _, n := range names {
		var h monitor.Host
		if monitorDo(ctx, http.MethodGet, monitorPath(n, ""), nil, &h) == nil && h.State != monitor.StateOff {
			out = append(out, n)
		}
	}
	return out
}
