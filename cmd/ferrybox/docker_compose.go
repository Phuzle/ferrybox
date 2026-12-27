package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/docker"
)

var dockerComposeCommands = []command{
	{"up", "start a project from a compose file, or change one: up <file>", dockerComposeUp},
	{"ls", "list the projects that were started from here", dockerComposeList},
	{"update", "download newer images of a project and use them", dockerComposeUpdate},
	{"down", "remove a project; its volumes stay (asks first)", dockerComposeDown},
}

const composePath = "/v1/docker/compose"

func dockerCompose(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker compose", stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: %s <command> [flags]\nStarts whole projects from a compose file. ferrybox keeps the file, so that the\nproject can be changed and updated from the dashboard too. -on <server> does it on\na server: the file stays here. A project that was made elsewhere is only listed.\n\n", fs.Name())
		writeCommands(stderr, dockerComposeCommands)
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if args = fs.Args(); len(args) == 0 {
		fs.Usage()
		return exitUsage
	}
	for _, c := range dockerComposeCommands {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, "%s: unknown command %q\n", fs.Name(), args[0])
	return exitUsage
}

func dockerComposeUp(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker compose up", stderr)
	var profiles listFlag
	name := fs.String("name", "", "the project's `name` (default: the file's own)")
	env := fs.String("env-file", "", "the `file` with values for the ${VARIABLES} (default: .env beside the compose file)")
	fs.Var(&profiles, "profile", "a `profile` to switch on; can be there several times")
	open := fs.Bool("open-ports", false, "open the ports to other computers too, where the file says so")
	yes := fs.Bool("y", false, "do not ask")
	asJSON := fs.Bool("json", false, "print how it ended as JSON, and no progress")
	pos, code, ok := syncArgs(fs, args, "[flags] <compose file>\n\nShows what will be made, asks, and starts it. If the project was started from here\nbefore, it is changed to what the file says now. Only the computer that it runs on\nreaches its ports, unless -open-ports says otherwise. With -on <server>, a folder\nin the file is one of the server, so it needs its whole path.\n", 1, 1, stderr)
	if !ok {
		return code
	}
	q := docker.ComposeRequest{Name: *name, OpenPorts: *open}
	if len(profiles) > 0 {
		q.Profiles = profiles
	}
	dir := filepath.Dir(pos[0])
	if err := readCompose(&q, pos[0], *env, stderr); err != nil {
		return syncFail(fs, stderr, err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var plan docker.ComposePlan
	check := func() error {
		plan = docker.ComposePlan{}
		return dockerDo(ctx, http.MethodPost, composePath+"/check", q, &plan)
	}
	if err := check(); err != nil {
		return syncFail(fs, stderr, err)
	}
	// Files that the compose file names, from where it is.
	again := false
	for _, m := range plan.Missing {
		if !m.CanAdd {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(m.Path))); err == nil {
			q.Files = append(q.Files, docker.ComposeTextFile{Name: m.Path, Text: string(b)})
			again = true
		}
	}
	if again {
		if err := check(); err != nil {
			return syncFail(fs, stderr, err)
		}
	}
	if plan.Name != "" && !q.Edit {
		var list docker.ComposeList
		if err := dockerDo(ctx, http.MethodGet, composePath, nil, &list); err != nil {
			return syncFail(fs, stderr, err)
		}
		if slices.ContainsFunc(list.Projects, func(p docker.ComposeProjectShort) bool { return p.Name == plan.Name }) {
			q.Name, q.Edit = plan.Name, true
			if err := check(); err != nil {
				return syncFail(fs, stderr, err)
			}
		}
	}
	if !*asJSON || !plan.OK {
		writePlan(stderr, plan, pos[0], q.Edit)
	}
	if !plan.OK {
		return exitError
	}
	if !*yes {
		if !stdinIsTTY() {
			fmt.Fprintf(stderr, "%s: this needs a yes, so without a terminal it needs -y\n", fs.Name())
			return exitError
		}
		question := "Start " + plan.Name + dockerThere() + "?"
		if q.Edit {
			question = "Change " + plan.Name + dockerThere() + " to this?"
		}
		if !confirm(stderr, question) {
			return exitError
		}
	}
	// It can be old by now, when the question was thought about for long.
	was := plan
	if plan.Expires != nil && time.Until(*plan.Expires) < 10*time.Second {
		if err := check(); err != nil {
			return syncFail(fs, stderr, err)
		}
		a, _ := json.Marshal(was.Services)
		b, _ := json.Marshal(plan.Services)
		if !plan.OK || string(a) != string(b) {
			return syncFail(fs, stderr, errors.New("something changed in Docker meanwhile, so nothing was started. Try again"))
		}
	}
	var job docker.ComposeJob
	if err := dockerDo(ctx, http.MethodPost, composePath+"/up?confirm="+url.QueryEscape(plan.Confirm), q, &job); err != nil {
		return syncFail(fs, stderr, err)
	}
	return endCompose(ctx, job, *asJSON, stdout, stderr, fs.Name())
}

// readCompose reads the compose file and its .env file.
func readCompose(q *docker.ComposeRequest, file, env string, stderr io.Writer) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	q.File = string(b)
	beside := env == ""
	if beside {
		env = filepath.Join(filepath.Dir(file), ".env")
	}
	b, err = os.ReadFile(env)
	switch {
	case beside && errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case beside:
		fmt.Fprintf(stderr, "Values come from %s.\n", env)
	}
	q.Env = string(b)
	return nil
}

// writePlan prints what will be made, and what is in the way.
func writePlan(w io.Writer, p docker.ComposePlan, file string, edit bool) {
	at := func(l docker.ComposeProblem) string {
		name := filepath.Base(file)
		if l.File != "" && l.File != "compose.yaml" {
			name = l.File
		}
		switch {
		case l.Line > 0:
			return fmt.Sprintf("%s:%d: %s", name, l.Line, l.Text)
		case l.File != "":
			return name + ": " + l.Text
		}
		return l.Text
	}
	if len(p.Services) > 0 {
		if edit {
			fmt.Fprintf(w, "The project %s was started from here before. It becomes:\n", p.Name)
		} else {
			fmt.Fprintf(w, "The project %s:\n", p.Name)
		}
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, s := range p.Services {
			if !s.On {
				fmt.Fprintf(tw, "  %s\t%s\toff: its profile is %s\t\n", s.Name, s.Image, strings.Join(s.Profiles, ", "))
				continue
			}
			var ports, more []string
			for _, o := range s.Ports {
				host := o.Range
				if host == "" {
					host = map[bool]string{true: "a free port", false: strconv.Itoa(o.Host)}[o.Host == 0]
				}
				ports = append(ports, fmt.Sprintf("%s -> %d%s", host, o.Container, map[bool]string{true: " (other computers too)"}[o.Open]))
			}
			if !s.Here {
				more = append(more, "to download")
			}
			if s.Memory > 0 {
				more = append(more, dockerBytes(s.Memory))
			}
			if s.Once {
				more = append(more, "runs once")
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", s.Name, s.Image, strings.Join(ports, ", "), strings.Join(more, ", "))
		}
		tw.Flush()
		var vols []string
		for _, v := range p.Volumes {
			vols = append(vols, v.Name)
		}
		if len(vols) > 0 {
			fmt.Fprintf(w, "Volumes: %s\n", strings.Join(vols, ", "))
		}
	}
	for _, l := range p.Warnings {
		fmt.Fprintln(w, "Note: "+at(l))
	}
	for _, l := range slices.Concat(p.Errors, p.Refused) {
		fmt.Fprintln(w, at(l))
	}
	for _, m := range p.Missing {
		fmt.Fprintln(w, at(docker.ComposeProblem{File: "compose.yaml", Line: m.Line, Text: m.Text + map[bool]string{true: " There is no such file beside it."}[m.CanAdd]}))
	}
	var none []string
	for _, v := range p.Vars {
		if v.Required && !v.Set {
			none = append(none, v.Name)
		} else if !v.Set && len(p.Services) > 0 {
			fmt.Fprintf(w, "Note: %s has no value, so it is empty.\n", v.Name)
		}
	}
	if len(none) > 0 {
		fmt.Fprintf(w, "No value for %s. Write it into the .env file.\n", strings.Join(none, ", "))
	}
}

// endCompose follows a job to its end and says how it went. Ctrl-C cancels it.
func endCompose(ctx context.Context, job docker.ComposeJob, asJSON bool, stdout, stderr io.Writer, prog string) int {
	path := composePath + "/jobs/" + url.PathEscape(job.ID)
	bar := &runProgress{w: stderr, tty: stdoutIsTTY(stderr), quiet: asJSON}
	for asked := false; job.Ended == nil; {
		bar.text(job.State, composeDoing(job))
		select {
		case <-time.After(dockerRunPoll):
		case <-ctx.Done():
			if !asked {
				asked = true
				bar.end()
				if err := dockerDo(context.Background(), http.MethodPost, path+"/cancel", nil, nil); err != nil {
					fmt.Fprintf(stderr, "%s: %v\n", prog, err)
				}
			}
			time.Sleep(dockerRunPoll)
		}
		var now docker.ComposeJob
		if err := dockerDo(context.Background(), http.MethodGet, path, nil, &now); err != nil {
			bar.end()
			fmt.Fprintf(stderr, "%s: %v\n", prog, err)
			return exitError
		}
		job = now
	}
	bar.end()
	code := exitOK
	if job.State != docker.ComposeRunning && job.State != docker.ComposeRemoved {
		code = exitError
	}
	if asJSON {
		if c := printJSON(stdout, stderr, job); c != exitOK {
			return c
		}
		return code
	}
	for _, s := range job.Services {
		if s.Error == "" {
			continue
		}
		fmt.Fprintf(stderr, "%s: %s\n", s.Name, s.Error)
		for _, l := range s.Log {
			fmt.Fprintf(stderr, "  | %s\n", l.Text)
		}
	}
	for _, n := range job.Notes {
		fmt.Fprintln(stderr, n)
	}
	switch job.State {
	case docker.ComposeRunning:
		fmt.Fprintf(stdout, "%s runs%s.\n", job.Project, dockerThere())
	case docker.ComposeRemoved:
		fmt.Fprintf(stdout, "Removed %s%s\n", job.Project, dockerThere())
	case docker.ComposeCancelled:
		fmt.Fprintln(stderr, "Cancelled.")
	default:
		fmt.Fprintf(stderr, "%s: %s\n", prog, job.Error)
	}
	if m := job.Made; code != exitOK && len(m.Containers)+len(m.Volumes)+len(m.Networks) > 0 {
		fmt.Fprintf(stderr, "Made by then: %s\n", strings.Join(slices.Concat(m.Containers, m.Volumes, m.Networks), ", "))
		if job.Kind == docker.ComposeUp {
			fmt.Fprintf(stderr, "To remove it: %s docker compose down%s %s\n", prog, dockerOnArg(), job.Project)
		}
	}
	return code
}

func composeDoing(j docker.ComposeJob) string {
	if j.Waits != "" {
		return j.Waits
	}
	switch j.State {
	case docker.ComposePulling:
		var done, total int64
		for _, i := range j.Images {
			done, total = done+i.Done, total+i.Total
		}
		if total > 0 {
			return fmt.Sprintf("Downloading: %s of %s", dockerBytes(done), dockerBytes(total))
		}
		return "Downloading"
	case docker.ComposeRemoving:
		return "Stopping and removing " + j.Project
	}
	up := 0
	for _, s := range j.Services {
		if s.State == docker.SvcRunning || s.State == docker.SvcDone {
			up++
		}
	}
	return fmt.Sprintf("Starting: %d of %d ready", up, len(j.Services))
}

// text shows a line, on a terminal over the last one and else once for each
// step.
func (b *runProgress) text(step, line string) {
	switch {
	case b.quiet:
	case b.tty:
		fmt.Fprintf(b.w, "\r\x1b[K%s", line)
		b.open = true
	case step != b.state:
		b.state = step
		word, _, _ := strings.Cut(line, ":")
		fmt.Fprintln(b.w, word)
	}
}

func dockerComposeList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker compose ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if _, code, ok := syncArgs(fs, args, "[-json]\n", 0, 0, stderr); !ok {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var list docker.ComposeList
	if err := dockerDo(ctx, http.MethodGet, composePath, nil, &list); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, list)
	}
	if !list.Program.OK {
		fmt.Fprintln(stderr, list.Program.Why)
		if list.Program.Install != "" {
			fmt.Fprintln(stderr, "To install it: "+list.Program.Install)
		}
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	if len(list.Projects) > 0 {
		fmt.Fprintln(tw, "PROJECT\tCONTAINERS\tSERVICES\tCHANGED")
	}
	for _, p := range list.Projects {
		n := strconv.Itoa(p.Containers)
		if p.Containers < 0 {
			n = "?"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.Name, n, strings.Join(p.Services, ", "), p.Changed.Local().Format("2006-01-02 15:04"))
	}
	tw.Flush()
	if len(list.Projects) == 0 {
		fmt.Fprintf(stdout, "No project%s was started from here.\n", dockerThere())
	}
	for _, o := range list.Others {
		from := ""
		if o.Folder != "" {
			from = ", in " + o.Folder
		}
		fmt.Fprintf(stdout, "%s was made elsewhere%s. ferrybox does not change it.\n", o.Name, from)
	}
	return exitOK
}

func dockerComposeUpdate(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker compose update", stderr)
	asJSON := fs.Bool("json", false, "print how it ended as JSON, and no progress")
	pos, code, ok := syncArgs(fs, args, "[-json] <project>\n\nDownloads the images again and makes the containers anew whose image is newer.\n", 1, 1, stderr)
	if !ok {
		return code
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var job docker.ComposeJob
	if err := dockerDo(ctx, http.MethodPost, composePath+"/projects/"+url.PathEscape(pos[0])+"/update", nil, &job); err != nil {
		return syncFail(fs, stderr, err)
	}
	return endCompose(ctx, job, *asJSON, stdout, stderr, fs.Name())
}

func dockerComposeDown(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker compose down", stderr)
	var volumes listFlag
	fs.Var(&volumes, "volume", "also remove the volume with this `name`, and all data in it; can be there several times")
	yes := fs.Bool("y", false, "do not ask")
	pos, code, ok := syncArgs(fs, args, "[-volume name]... [-y] <project>\n\nStops the project and removes its containers, its networks and its file in ferrybox.\n", 1, 1, stderr)
	if !ok {
		return code
	}
	if !*yes && !stdinIsTTY() {
		fmt.Fprintf(stderr, "%s: this cannot be undone, so it needs -y without a terminal\n", fs.Name())
		return exitError
	}
	ctx := context.Background()
	path := composePath + "/projects/" + url.PathEscape(pos[0])
	q := url.Values{"volume": volumes}
	ask, err := askComposeDown(ctx, strings.TrimSuffix(path+"?"+q.Encode(), "?"))
	if err != nil {
		return syncFail(fs, stderr, err)
	}
	if !*yes {
		fmt.Fprintf(stderr, "Containers that go: %s\n", strings.Join(ask.Containers, ", "))
		for _, v := range ask.Volumes {
			if v.Goes {
				fmt.Fprintf(stderr, "The volume %s goes, with all data in it. That cannot be brought back.\n", v.Name)
			} else {
				fmt.Fprintf(stderr, "The volume %s stays.\n", v.Name)
			}
		}
		if !confirm(stderr, "Remove the project "+pos[0]+dockerThere()+"?") {
			return exitError
		}
	}
	q.Set("confirm", ask.Confirm)
	var job docker.ComposeJob
	if err := dockerDo(ctx, http.MethodDelete, path+"?"+q.Encode(), nil, &job); err != nil {
		return syncFail(fs, stderr, err)
	}
	return endCompose(ctx, job, false, stdout, stderr, fs.Name())
}

// askComposeDown sends the removal without a token: the answer is the
// question.
func askComposeDown(ctx context.Context, path string) (docker.ConfirmComposeRemove, error) {
	var ask docker.ConfirmComposeRemove
	sock, err := dockerSocket()
	if err != nil {
		return ask, err
	}
	err = api.NewSocketClient(sock).Do(ctx, http.MethodDelete, dockerAt(path), nil, nil)
	var no *api.StatusError
	if errors.As(err, &no) && no.Code == http.StatusConflict && json.Unmarshal(no.Body, &ask) == nil && ask.Confirm != "" {
		return ask, nil
	}
	if err == nil {
		err = errors.New("the daemon answered without asking to confirm")
	}
	return ask, dockerPlain(err)
}
