package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/docker"
)

var dockerColimaCommands = []command{
	{"status", "say whether Colima runs, and with which settings", dockerColimaStatus},
	{"start", "start it, with the containers that ran when ferrybox stopped it", dockerColimaStart},
	{"stop", "stop it, and every container (asks first)", dockerColimaAct(docker.ColimaStop)},
	{"restart", "stop it and start it, with the containers that run now (asks first)", dockerColimaAct(docker.ColimaRestart)},
	{"set", "change its processors, memory and disk", dockerColimaSet},
}

const colimaPath = "/v1/docker/colima"

func dockerColima(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return dockerColimaStatus(nil, stdout, stderr)
	}
	for _, c := range dockerColimaCommands {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	name := prog + " docker colima"
	usage := func() {
		fmt.Fprintf(stderr, "Usage: %s [status|start|stop|restart|set] [flags]\n", name)
		fmt.Fprintln(stderr, "The virtual machine that Docker runs in on a Mac. Without a command it says how it is.")
		fmt.Fprintln(stderr)
		writeCommands(stderr, dockerColimaCommands)
	}
	switch args[0] {
	case "-h", "-help", "--help":
		usage()
		return exitOK
	}
	fmt.Fprintf(stderr, "%s: unknown command %q\n", name, args[0])
	usage()
	return exitUsage
}

func colimaName(profile string) string {
	if profile == "default" {
		return "Colima"
	}
	return "Colima (" + profile + ")"
}

func colimaGB(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) + " GB" }

func colimaCores(n int) string {
	if n == 1 {
		return "1 processor"
	}
	return strconv.Itoa(n) + " processors"
}

func colimaSizes(s docker.ColimaSettings) string {
	return colimaCores(s.CPUs) + ", " + colimaGB(s.Memory) + " of memory, " + colimaGB(float64(s.Disk)) + " of disk"
}

func readColimaList() (docker.ColimaList, error) {
	var list docker.ColimaList
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := dockerDo(ctx, http.MethodGet, colimaPath, nil, &list)
	return list, err
}

func dockerColimaStatus(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker colima status", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if _, code, ok := syncArgs(fs, args, "[-json]\n\nSays whether Colima runs, and with which settings.\n", 0, 0, stderr); !ok {
		return code
	}
	list, err := readColimaList()
	if err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, list)
	}
	switch {
	case !list.Supported:
		fmt.Fprintln(stdout, list.Why)
	case len(list.Profiles) == 0:
		fmt.Fprintln(stdout, "Colima has no virtual machine with Docker in it yet. `colima start` makes one.")
	}
	for i, p := range list.Profiles {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		writeColima(stdout, p, time.Now())
	}
	return exitOK
}

func writeColima(w io.Writer, p docker.ColimaProfile, now time.Time) {
	profile := ""
	if p.Name != "default" {
		profile = " -profile " + p.Name
	}
	state := "off"
	if p.Running {
		state = "running"
		if p.Since != nil {
			state += " for " + shortDuration(now.Sub(*p.Since))
		}
	}
	if p.Job != nil && p.Job.Ended == nil {
		state += "; ferrybox is busy with it now (" + p.Job.Action + ")"
	}
	fmt.Fprintf(w, "%s: %s\n", colimaName(p.Name), state)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if s := p.Settings; s != nil {
		row := func(name, is, was string) {
			if p.Pending && is != was {
				is = was + ", and " + is + " after a restart"
			}
			fmt.Fprintf(tw, "  %s\t%s\n", name, is)
		}
		used := *s
		if p.InUse != nil {
			used = *p.InUse
		}
		row("Processors", strconv.Itoa(s.CPUs), strconv.Itoa(used.CPUs))
		row("Memory", colimaGB(s.Memory), colimaGB(used.Memory))
		row("Disk", colimaGB(float64(s.Disk)), colimaGB(float64(used.Disk)))
	}
	if !p.Starter.Own {
		fmt.Fprintf(tw, "  Started by\tyour own job %s\n", p.Starter.Label)
	}
	tw.Flush()
	if p.SettingsWhy != "" {
		fmt.Fprintln(w, "  "+p.SettingsWhy)
	}
	if p.Kept != "" {
		fmt.Fprintln(w, "  "+p.Kept)
	}
	if j := p.Job; j != nil && p.Open {
		fmt.Fprintf(w, "  The last %s: %s\n", j.Action, j.Error)
	}
	if len(p.Missing) > 0 {
		fmt.Fprintf(w, "  Ran before, and not now: %s\n  To start them: %s docker colima start%s\n", strings.Join(p.Missing, ", "), prog, profile)
	}
}

// colimaSet are the flags of a command that does something.
type colimaSet struct {
	*flag.FlagSet
	profile *string
	asJSON  *bool
}

func (s *colimaSet) path(rest string) string {
	return colimaPath + "/" + url.PathEscape(*s.profile) + "/" + rest
}

// more is what a command needs for the same profile.
func (s *colimaSet) more() string {
	if *s.profile == "default" {
		return ""
	}
	return " -profile " + *s.profile
}

// colimaFlags are the flags of all commands that do something.
func colimaFlags(name string, stderr io.Writer) *colimaSet {
	fs := &colimaSet{FlagSet: newFlagSet("docker colima "+name, stderr)}
	fs.profile = fs.String("profile", "default", "the `name` of Colima's profile")
	fs.asJSON = fs.Bool("json", false, "print the end as JSON, and no progress")
	return fs
}

func dockerColimaStart(args []string, stdout, stderr io.Writer) int {
	fs := colimaFlags("start", stderr)
	if _, code, ok := syncArgs(fs.FlagSet, args, "[-profile name] [-json]\n\nStarts Colima, and then the containers that ran when ferrybox stopped it. When it runs\nalready, it starts those of them that are missing.\n", 0, 0, stderr); !ok {
		return code
	}
	return colimaBegin(fs, docker.ColimaStart, "", docker.ColimaRequest{}, stdout, stderr)
}

func dockerColimaAct(action string) func(args []string, stdout, stderr io.Writer) int {
	return func(args []string, stdout, stderr io.Writer) int {
		fs := colimaFlags(action, stderr)
		yes := fs.Bool("y", false, "do not ask")
		text := "Stops Colima, and every container in it. It shows them and asks first."
		if action == docker.ColimaRestart {
			text = "Stops Colima and starts it again. Every container stops; those that run now run again\nafter it. It shows them and asks first. If only the connection to Docker is broken,\n`" + prog + " docker repair` mends it and stops nothing."
		}
		if _, code, ok := syncArgs(fs.FlagSet, args, "[-profile name] [-y] [-json]\n\n"+text+"\n", 0, 0, stderr); !ok {
			return code
		}
		return colimaAsk(fs, action, docker.ColimaRequest{}, *yes, stdout, stderr)
	}
}

func dockerColimaSet(args []string, stdout, stderr io.Writer) int {
	fs := colimaFlags("set", stderr)
	cpus := fs.Int("cpus", 0, "how many processors it has")
	memory := fs.Float64("memory", 0, "its memory, in `GB`")
	disk := fs.Int("disk", 0, "its disk, in `GB`; it can only become larger")
	restart := fs.Bool("restart", false, "restart Colima, so that the settings are in use (asks first)")
	yes := fs.Bool("y", false, "do not ask")
	if _, code, ok := syncArgs(fs.FlagSet, args, "[-cpus n] [-memory GB] [-disk GB] [-restart [-y]] [-profile name] [-json]\n\nChanges Colima's settings file, after a backup. They are in use after a restart.\n", 0, 0, stderr); !ok {
		return code
	}
	want := docker.ColimaSettings{CPUs: *cpus, Memory: *memory, Disk: *disk}
	if want == (docker.ColimaSettings{}) {
		fmt.Fprintf(stderr, "%s: say what to change, with -cpus, -memory or -disk\n", fs.Name())
		return exitUsage
	}
	if *restart {
		return colimaAsk(fs, docker.ColimaRestart, docker.ColimaRequest{Settings: &want}, *yes, stdout, stderr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var saved docker.ColimaSaved
	if err := dockerDo(ctx, http.MethodPut, fs.path("settings"), want, &saved); err != nil {
		return syncFail(fs.FlagSet, stderr, err)
	}
	if *fs.asJSON {
		return printJSON(stdout, stderr, saved)
	}
	if saved.From == saved.To {
		fmt.Fprintln(stdout, "Colima has these settings already.")
		return exitOK
	}
	fmt.Fprintf(stdout, "Saved: %s.\n", colimaSizes(saved.To))
	if saved.Restart {
		fmt.Fprintf(stdout, "They are in use after a restart: %s docker colima restart%s\n", prog, fs.more())
	}
	return exitOK
}

// colimaAsk shows what stops, asks, and has it done.
func colimaAsk(fs *colimaSet, action string, q docker.ColimaRequest, yes bool, stdout, stderr io.Writer) int {
	if !yes && !stdinIsTTY() {
		fmt.Fprintf(stderr, "%s: this stops containers, so without a terminal it needs -y\n", fs.Name())
		return exitError
	}
	sock, err := dockerSocket()
	if err != nil {
		return syncFail(fs.FlagSet, stderr, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	err = api.NewSocketClient(sock).Do(ctx, http.MethodPost, dockerAt(fs.path(action)), q, nil)
	var ask docker.ConfirmColima
	var no *api.StatusError
	if !errors.As(err, &no) || no.Code != http.StatusConflict || json.Unmarshal(no.Body, &ask) != nil || ask.Confirm == "" {
		if err == nil {
			err = errors.New("the daemon answered without asking to confirm")
		}
		return syncFail(fs.FlagSet, stderr, dockerPlain(err))
	}
	if !yes {
		writeColimaAsk(stderr, ask)
		if !confirm(stderr, map[string]string{docker.ColimaStop: "Stop ", docker.ColimaRestart: "Restart "}[action]+colimaName(ask.Profile)+"?") {
			return exitError
		}
	}
	return colimaBegin(fs, action, ask.Confirm, q, stdout, stderr)
}

func writeColimaAsk(w io.Writer, ask docker.ConfirmColima) {
	if ask.To != nil {
		fmt.Fprintf(w, "New settings: %s.\nNow:          %s.\n", colimaSizes(*ask.To), colimaSizes(*ask.From))
	}
	if len(ask.Containers) == 0 {
		fmt.Fprintln(w, "No container runs now.")
		return
	}
	fmt.Fprintln(w, "These containers stop:")
	after := map[string]string{docker.BackDocker: "starts again by itself", docker.BackFerrybox: "ferrybox starts it again", docker.BackGone: "is removed when it stops (--rm)"}
	if ask.Action == docker.ColimaStop {
		after[docker.BackDocker] = "starts again with Colima"
		after[docker.BackFerrybox] = "ferrybox starts it again when you start Colima with ferrybox"
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, c := range ask.Containers {
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", c.Name, c.Project, after[c.Back])
	}
	tw.Flush()
}

// colimaBegin starts a job and follows it to its end.
func colimaBegin(fs *colimaSet, action, token string, q docker.ColimaRequest, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	path := fs.path(action)
	if token != "" {
		path += "?confirm=" + url.QueryEscape(token)
	}
	var job docker.ColimaJob
	if err := dockerDo(ctx, http.MethodPost, path, q, &job); err != nil {
		return syncFail(fs.FlagSet, stderr, err)
	}
	said := ""
	for job.Ended == nil {
		for _, s := range job.Steps {
			if s.State == "running" && s.ID != said && !*fs.asJSON {
				said = s.ID
				fmt.Fprintln(stderr, colimaSteps[s.ID])
			}
		}
		select {
		case <-ctx.Done():
			fmt.Fprintf(stderr, "ferrybox goes on with it. To see how it is: %s docker colima\n", prog)
			return exitError
		case <-time.After(dockerRunPoll):
		}
		var now docker.ColimaJob
		if err := dockerDo(context.Background(), http.MethodGet, colimaPath+"/jobs/"+url.PathEscape(job.ID), nil, &now); err != nil {
			return syncFail(fs.FlagSet, stderr, err)
		}
		job = now
	}
	code := exitOK
	if job.State != docker.ColimaDone {
		code = exitError
	}
	if *fs.asJSON {
		if c := printJSON(stdout, stderr, job); c != exitOK {
			return c
		}
		return code
	}
	if code == exitOK {
		fmt.Fprintln(stdout, colimaEnd(job))
		return code
	}
	for _, c := range job.Containers {
		if c.State == docker.BoxFailed && c.Why != "" {
			fmt.Fprintf(stderr, "%s: %s\n", c.Name, c.Why)
		}
	}
	fmt.Fprintf(stderr, "%s: %s\n", fs.Name(), job.Error)
	if job.From != nil && job.State == docker.ColimaFailed {
		fmt.Fprintf(stderr, "The settings before were %s.\n", colimaSizes(*job.From))
	}
	return code
}

// colimaSteps are the steps while they go on.
var colimaSteps = map[string]string{
	docker.StepSave: "Saving the settings", docker.StepStop: "Stopping the virtual machine", docker.StepStart: "Starting the virtual machine. This can take a minute",
	docker.StepContainers: "Starting containers", docker.StepCheck: "Checking that all is back",
}

func colimaEnd(j docker.ColimaJob) string {
	name, n := colimaName(j.Profile), 0
	for _, c := range j.Containers {
		if c.State == docker.BoxRuns {
			n++
		}
	}
	switch {
	case j.Action == docker.ColimaStop:
		return name + " is off."
	case n == 0:
		return name + " runs."
	case n == 1:
		return name + " runs, and so does the container that ran before."
	}
	return fmt.Sprintf("%s runs, and so do the %d containers that ran before.", name, n)
}
