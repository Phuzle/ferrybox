package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/docker"
	"github.com/Phuzle/ferrybox/internal/history"
)

// exitUnhealthy is for docker status and diagnose: ferrybox could tell, and
// Docker is not healthy.
const exitUnhealthy = 3

var dockerCommands = []command{
	{"status", "say whether Docker answers, and how busy its machine is", dockerStatus},
	{"diagnose", "say what is wrong with Docker, how that was seen, and what to do", dockerDiagnose},
	{"containers", "list the containers, with what they use now", dockerContainers},
	{"usage", "show what ferrybox itself uses: CPU, memory and the history's size", dockerUsage},
	{"history", "show what a container used, or the whole machine: history [name]", dockerHistory},
	{"logs", "print a container's log: logs [-f] <name>", dockerLogs},
	{"start", "start containers", dockerAct("start", "Started")},
	{"stop", "stop containers", dockerAct("stop", "Stopped")},
	{"restart", "restart containers", dockerAct("restart", "Restarted")},
	{"rm", "remove stopped containers; their volumes stay (asks first)", dockerRemove},
	{"limits", "change how much memory and CPU a container may use", dockerLimits},
	{"run", "make and start a new container from an image", dockerRun},
	{"compose", "start a whole project from a compose file, and look after it", dockerCompose},
	{"repair", "bring the connection to Docker back, without a restart", dockerRepair},
	{"colima", "start, stop or restart Colima, and change its processors, memory and disk", dockerColima},
	{"alerts", "list what is wrong with Docker and its containers, and what was", dockerAlerts},
	{"rules", "list the rules, turn them on or off, and see what they did", dockerRules},
	{"protect", "keep rules away from containers", dockerProtect("protect", true)},
	{"unprotect", "let rules stop, restart and limit containers", dockerProtect("unprotect", false)},
	{"cleanup", "show what Docker keeps and nothing uses, and free it", dockerCleanup},
	{"servers", "list the servers whose Docker ferrybox looks after, add and remove them", dockerServers},
}

var dockerWorkspace string

func runDocker(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker", stderr)
	fs.StringVar(&dockerWorkspace, "workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" docker [-workspace dir] [-on server] <command> [flags]")
		fmt.Fprintln(stderr, "How Docker is, what its containers use and used, and what can be done to them.")
		fmt.Fprintln(stderr, "If Docker does not answer, begin with "+prog+" docker diagnose.")
		fmt.Fprintln(stderr, "With -on <server> a command is about Docker on that server: see "+prog+" docker servers.")
		fmt.Fprintln(stderr)
		writeCommands(stderr, dockerCommands)
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "status and diagnose exit with 0 if Docker is healthy, 3 if it is not, and 1 if")
		fmt.Fprintln(stderr, "ferrybox could not say.")
	}
	dockerWorkspace, dockerOn = "", ""
	if code, ok := parse(fs, args); !ok {
		return code
	}
	args = fs.Args()
	if len(args) == 0 {
		fs.Usage()
		return exitUsage
	}
	for _, c := range dockerCommands {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, prog+" docker: unknown command %q\n", args[0])
	return exitUsage
}

func dockerFail(stderr io.Writer, name string, err error) int {
	fmt.Fprintf(stderr, prog+" docker %s: %v\n", name, err)
	return exitError
}

// dockerGet asks the daemon.
func dockerGet(path string, out any) error {
	ws, err := daemon.ResolveWorkspace(dockerWorkspace)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return api.NewSocketClient(ws.SocketPath()).Get(ctx, dockerAt(path), out)
}

// dockerFlags are the flags of a command without arguments.
func dockerFlags(name string, args []string, stderr io.Writer) (asJSON bool, code int, ok bool) {
	fs := newFlagSet("docker "+name, stderr)
	j := fs.Bool("json", false, "print JSON")
	if code, ok := parse(fs, args); !ok {
		return false, code, false
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" docker %s: unexpected argument %q\n", name, fs.Arg(0))
		return false, exitUsage, false
	}
	return *j, exitOK, true
}

func dockerCode(st docker.Status) int {
	if st.Health == docker.Healthy {
		return exitOK
	}
	return exitUnhealthy
}

func dockerStatus(args []string, stdout, stderr io.Writer) int {
	asJSON, code, ok := dockerFlags("status", args, stderr)
	if !ok {
		return code
	}
	var st docker.Status
	if err := dockerGet("/v1/docker", &st); err != nil {
		return dockerFail(stderr, "status", err)
	}
	if asJSON {
		if code := printJSON(stdout, stderr, st); code != exitOK {
			return code
		}
		return dockerCode(st)
	}
	writeDockerStatus(stdout, st, time.Now())
	if st.Health != docker.Healthy && st.Health != docker.Checking {
		fmt.Fprintln(stdout, "\nWhat to do: "+prog+" docker diagnose"+dockerOnArg())
	}
	return dockerCode(st)
}

// dockerHealth is a state in words.
func dockerHealth(st docker.Status) string {
	switch h := st.Health; h {
	case docker.NoPermission:
		return "no permission to use it"
	case docker.Unreachable:
		if st.Kind == docker.KindServer {
			return "cannot be reached"
		}
		return "unreachable, but still running"
	case docker.Fault:
		return "not working"
	case docker.Absent:
		return "not found"
	}
	return string(st.Health)
}

func writeDockerStatus(w io.Writer, st docker.Status, now time.Time) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	line := func(name, format string, a ...any) { fmt.Fprintf(tw, "%s\t%s\n", name, fmt.Sprintf(format, a...)) }
	since := ""
	if !st.Since.IsZero() {
		since = ", for " + shortDuration(now.Sub(st.Since))
	}
	line("Docker", "%s%s", dockerHealth(st), since)
	if st.Why != "" {
		line("Why", "%s", st.Why)
	}
	if st.Version != "" {
		line("Version", "%s", st.Version)
	}
	switch {
	case st.Provider == docker.ProviderColima:
		line("Runs in", "Colima, profile %s", st.Profile)
	case st.Kind == docker.KindServer:
		line("Reached over", "ssh")
	case st.Socket != "":
		line("Socket", "%s", st.Socket)
	}
	if m := st.Machine; m != nil {
		if st.Health != docker.Healthy {
			line("Last seen", "%s ago:", shortDuration(now.Sub(st.At)))
		}
		by := ""
		if m.ContainersOnly {
			by = " by the containers"
		}
		line("CPU", "%.0f%%%s of %d", m.CPU, by, m.CPUs)
		line("Memory", "%s%s of %s", history.Size(m.MemoryUsed), by, history.Size(m.Memory))
		if m.Disk > 0 {
			line("Disk", "%s of %s", history.Size(m.DiskUsed), history.Size(m.Disk))
		}
	}
	tw.Flush()
}

// diagnosis is what docker diagnose -json prints.
type diagnosis struct {
	docker.Status
	docker.Advice
}

func dockerDiagnose(args []string, stdout, stderr io.Writer) int {
	asJSON, code, ok := dockerFlags("diagnose", args, stderr)
	if !ok {
		return code
	}
	var st docker.Status
	if err := dockerGet("/v1/docker", &st); err != nil {
		return dockerFail(stderr, "diagnose", err)
	}
	d := diagnosis{st, docker.AdviseFor(dockerOn, st)}
	if asJSON {
		if code := printJSON(stdout, stderr, d); code != exitOK {
			return code
		}
		return dockerCode(st)
	}
	writeDockerStatus(stdout, st, time.Now())
	if len(st.Evidence) > 0 {
		fmt.Fprintln(stdout, "\nChecked:")
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		for _, c := range st.Evidence {
			fmt.Fprintf(tw, "  %s\t%s\t%s\n", c.Name, map[bool]string{true: "yes", false: "no"}[c.OK], c.Detail)
		}
		tw.Flush()
	}
	fmt.Fprintf(stdout, "\nAffected: %s.\nNext: %s.\n", d.Affected, d.Next)
	return dockerCode(st)
}

// dockerListWait is how long to wait for the first list.
var dockerListWait = 15 * time.Second

func dockerContainers(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker containers", stderr)
	asJSON := fs.Bool("json", false, "print JSON, with all of them")
	all := fs.Bool("all", false, "stopped ones too")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" docker containers: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	var list docker.Containers
	// Just after a start or a new connection the list takes a moment.
	for end := time.Now().Add(dockerListWait); ; time.Sleep(300 * time.Millisecond) {
		if err := dockerGet("/v1/docker/containers", &list); err != nil {
			return dockerFail(stderr, "containers", err)
		}
		if list.Health != docker.Checking || time.Now().After(end) {
			break
		}
	}
	if *asJSON {
		return printJSON(stdout, stderr, list)
	}
	writeContainers(stdout, list, *all, time.Now())
	return exitOK
}

func writeContainers(w io.Writer, list docker.Containers, all bool, now time.Time) {
	if list.Health != docker.Healthy {
		fmt.Fprintf(w, "Docker is %s.", dockerHealth(docker.Status{Health: list.Health}))
		if len(list.Containers) > 0 {
			fmt.Fprintf(w, " This is the list from %s ago.", shortDuration(now.Sub(list.At)))
		}
		fmt.Fprintln(w)
	}
	stopped := 0
	var shown []docker.Container
	for _, c := range list.Containers {
		if c.State == docker.StateStopped && !all {
			stopped++
			continue
		}
		shown = append(shown, c)
	}
	if len(shown) > 0 {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tSTATE\tFOR\tCPU\tMEMORY\tMOST IN 30 DAYS\tPORTS")
		for _, c := range shown {
			state := c.State
			if c.Exit != nil && *c.Exit != 0 {
				state += " (" + strconv.Itoa(*c.Exit) + ")"
			}
			cpu, memory, most := "-", "-", "-"
			if c.Usage != nil {
				cpu, memory = fmt.Sprintf("%.1f%%", c.Usage.CPU), history.Size(c.Usage.Memory)
			}
			if c.MemPeak > 0 {
				most = history.Size(c.MemPeak)
			}
			since := "-"
			if !c.Since.IsZero() {
				since = shortDuration(now.Sub(c.Since))
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", c.Name, state, since, cpu, memory, most, dash(dockerPorts(c.Ports)))
		}
		tw.Flush()
	} else if list.Health == docker.Healthy {
		fmt.Fprintln(w, "No container is running.")
	}
	if stopped > 0 {
		fmt.Fprintf(w, "%d stopped, not shown: -all shows them.\n", stopped)
	}
}

func dockerPorts(ports []docker.Port) string {
	var out []string
	for _, p := range ports {
		if p.Host == 0 {
			continue
		}
		s := fmt.Sprintf("%d->%d", p.Host, p.Container)
		if p.Protocol != "tcp" {
			s += "/" + p.Protocol
		}
		if p.Open {
			s += " (open to the network)"
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

func dockerUsage(args []string, stdout, stderr io.Writer) int {
	asJSON, code, ok := dockerFlags("usage", args, stderr)
	if !ok {
		return code
	}
	var u docker.OwnUsage
	if err := dockerGet("/v1/docker/usage", &u); err != nil {
		return dockerFail(stderr, "usage", err)
	}
	if asJSON {
		return printJSON(stdout, stderr, u)
	}
	fmt.Fprintf(stdout, "ferrybox itself uses:\n  CPU      %.2f%% of one core, in the last minute\n  Memory   %s\n  History  %s on disk\n",
		u.CPU, history.Size(u.Memory), history.Size(u.History))
	return exitOK
}

// historyRows is how many lines docker history prints at most.
const historyRows = 24

func dockerHistory(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker history", stderr)
	span := fs.String("range", "24h", "how far back: "+docker.Ranges())
	asJSON := fs.Bool("json", false, "print JSON, with every point")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" docker history [-range 24h] [-json] [name]")
		fmt.Fprintln(stderr, "What a container used, or without a name the machine that Docker runs on. A - is a")
		fmt.Fprintln(stderr, "time with no reading: it did not run, or ferrybox or Docker did not.")
		fmt.Fprintln(stderr, "\nFlags:")
		fs.PrintDefaults()
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	name := fs.Arg(0)
	if fs.NArg() > 1 { // flags after the name
		if code, ok := parse(fs, fs.Args()[1:]); !ok {
			return code
		}
		if fs.NArg() > 0 {
			fmt.Fprintf(stderr, prog+" docker history: unexpected argument %q\n", fs.Arg(0))
			return exitUsage
		}
	}
	path := "/v1/docker/history"
	if name != "" {
		path = "/v1/docker/containers/" + url.PathEscape(name) + "/history"
	}
	var s docker.Series
	if err := dockerGet(path+"?range="+url.QueryEscape(*span), &s); err != nil {
		var se *api.StatusError
		if errors.As(err, &se) && se.Code == http.StatusBadRequest {
			dockerFail(stderr, "history", err)
			return exitUsage
		}
		return dockerFail(stderr, "history", err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, s)
	}
	writeHistory(stdout, s, name == "")
	return exitOK
}

// writeHistory prints a series in few lines, each the average of several
// points.
func writeHistory(w io.Writer, s docker.Series, machine bool) {
	each := max(1, (len(s.CPU)+historyRows-1)/historyRows)
	step := time.Duration(s.Step) * time.Second
	layout := "15:04"
	if span := step * time.Duration(len(s.CPU)); span > 48*time.Hour {
		layout = "2 Jan 15:04"
		if span > 60*24*time.Hour {
			layout = "2 Jan 2006"
		}
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprint(tw, "FROM\tCPU\tMEMORY")
	if !machine {
		fmt.Fprint(tw, "\tNETWORK IN\tNETWORK OUT")
	}
	fmt.Fprintln(tw)
	measured := false
	for i := 0; i < len(s.CPU); i += each {
		row := func(values []*float64, show func(float64) string) string {
			sum, n := 0.0, 0
			for _, v := range values[min(i, len(values)):min(i+each, len(values))] {
				if v != nil {
					sum, n = sum+*v, n+1
				}
			}
			if n == 0 {
				return "-"
			}
			measured = true
			return show(sum / float64(n))
		}
		percent := func(f float64) string { return fmt.Sprintf("%.1f%%", f) }
		bytes := func(f float64) string { return history.Size(int64(f)) }
		rate := func(f float64) string { return bytes(f) + "/s" }
		fmt.Fprintf(tw, "%s\t%s\t%s", s.From.Add(time.Duration(i)*step).Local().Format(layout), row(s.CPU, percent), row(s.Memory, bytes))
		if !machine {
			fmt.Fprintf(tw, "\t%s\t%s", row(s.NetIn, rate), row(s.NetOut, rate))
		}
		fmt.Fprintln(tw)
	}
	if !measured {
		fmt.Fprintln(w, "Nothing was measured in that time.")
		return
	}
	tw.Flush()
}
