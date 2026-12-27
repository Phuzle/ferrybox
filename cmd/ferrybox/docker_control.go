package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/docker"
)

// dockerRunPoll is how often `run` asks how far it is; tests shorten it.
var dockerRunPoll = 300 * time.Millisecond

func dockerSocket() (string, error) {
	ws, err := daemon.ResolveWorkspace(dockerWorkspace)
	if err != nil {
		return "", err
	}
	return ws.SocketPath(), nil
}

func dockerDo(ctx context.Context, method, path string, in, out any) error {
	sock, err := dockerSocket()
	if err != nil {
		return err
	}
	return dockerPlain(api.NewSocketClient(sock).Do(ctx, method, dockerAt(path), in, out))
}

// dockerPlain leaves out "daemon:": the daemon's sentences here are for
// people.
func dockerPlain(err error) error {
	var no *api.StatusError
	if errors.As(err, &no) {
		return errors.New(no.Message)
	}
	return err
}

func dockerPath(name, rest string) string {
	return "/v1/docker/containers/" + url.PathEscape(name) + rest
}

func dockerRunUsage(fs *flag.FlagSet, stderr io.Writer, usage string) {
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: %s %s\n", fs.Name(), usage)
		fs.PrintDefaults()
	}
}

// dockerEach does one thing to each name and goes on after an error, as
// docker does.
func dockerEach(fs *flag.FlagSet, stderr io.Writer, names []string, do func(name string) error) int {
	code := exitOK
	for _, name := range names {
		if err := do(name); err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
			code = exitError
		}
	}
	return code
}

// dockerAct is start, stop or restart.
func dockerAct(verb, done string) func([]string, io.Writer, io.Writer) int {
	return func(args []string, stdout, stderr io.Writer) int {
		fs := newFlagSet("docker "+verb, stderr)
		asJSON := fs.Bool("json", false, "print the containers as they are after it, as JSON")
		names, code, ok := syncArgs(fs, args, "[-json] <container>...", 1, 1000, stderr)
		if !ok {
			return code
		}
		list := []docker.Acted{}
		code = dockerEach(fs, stderr, names, func(name string) error {
			// A container can take long to stop: the daemon has the limit.
			var a docker.Acted
			if err := dockerDo(context.Background(), http.MethodPost, dockerPath(name, "/"+verb), nil, &a); err != nil {
				return err
			}
			list = append(list, a)
			if !*asJSON {
				fmt.Fprintf(stdout, "%s %s. It is %s now.\n", done, a.Name, a.State)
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

// dockerRepair brings the connection to Docker back.
func dockerRepair(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker repair", stderr)
	asJSON := fs.Bool("json", false, "print what was done as JSON")
	if _, code, ok := syncArgs(fs, args, "[-json]\n\nMakes a new connection to Colima's virtual machine, when Docker runs in there and\ncannot be reached from here. With -on it makes a new ssh connection to the server.\nNo container is restarted.\n", 0, 0, stderr); !ok {
		return code
	}
	if !*asJSON {
		fmt.Fprintln(stderr, "Repairing the connection to Docker. This can take half a minute.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	var did docker.Reconnected
	if err := dockerDo(ctx, http.MethodPost, "/v1/docker/reconnect", nil, &did); err != nil {
		code := syncFail(fs, stderr, err)
		// It was tried, and did not help: only then the next step is a restart.
		if dockerOn == "" && runtime.GOOS == "darwin" && strings.HasPrefix(err.Error(), "The connection could not be repaired") {
			fmt.Fprintln(stderr, "The next step is "+prog+" docker colima restart. It stops every container, and asks first.")
		}
		return code
	}
	if *asJSON {
		return printJSON(stdout, stderr, did)
	}
	fmt.Fprintln(stdout, "Docker answers again. No container was restarted.")
	if len(did.Ports) > 0 {
		fmt.Fprintln(stdout, "Ports that work again: "+strings.Join(did.Ports, ", "))
	}
	for _, l := range did.Lost {
		fmt.Fprintln(stdout, "Not back: "+l)
	}
	return exitOK
}

func dockerRemove(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker rm", stderr)
	yes := fs.Bool("y", false, "do not ask")
	names, code, ok := syncArgs(fs, args, "[-y] <container>...\n\nRemoves stopped containers, with their logs and what they wrote inside themselves.\nVolumes stay.\n", 1, 1000, stderr)
	if !ok {
		return code
	}
	if !*yes {
		if !stdinIsTTY() {
			fmt.Fprintf(stderr, "%s: this cannot be undone, so it needs -y without a terminal\n", fs.Name())
			return exitError
		}
		if !confirm(stderr, fmt.Sprintf("Remove %s%s for good? Volumes stay.", strings.Join(names, ", "), dockerThere())) {
			return exitError
		}
	}
	return dockerEach(fs, stderr, names, func(name string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := dockerDo(ctx, http.MethodDelete, dockerPath(name, ""), nil, nil); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Removed %s\n", name)
		return nil
	})
}

func dockerLimits(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker limits", stderr)
	var memory, cpus string
	fs.StringVar(&memory, "m", "", "the most `memory`: 512m, 2g, or 0 for no limit")
	fs.StringVar(&memory, "memory", "", "same as -m")
	fs.StringVar(&cpus, "cpus", "", "the most CPU, in `cores`: 1.5, or 0 for no limit")
	force := fs.Bool("force", false, "also when it uses more memory than that now, which can end it")
	asJSON := fs.Bool("json", false, "print the container after it as JSON")
	names, code, ok := syncArgs(fs, args, "[-m memory] [--cpus cores] [-force] [-json] <container>\n\nWorks at once, without a restart.\n", 1, 1, stderr)
	if !ok {
		return code
	}
	bad := func(err error) int {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	}
	q := docker.LimitsRequest{Force: *force}
	if memory != "" {
		n, err := parseMemory(memory)
		if err != nil {
			return bad(err)
		}
		q.Memory = &n
	}
	if cpus != "" {
		n, err := parseCores(cpus)
		if err != nil {
			return bad(err)
		}
		q.CPUs = &n
	}
	if q.Memory == nil && q.CPUs == nil {
		return bad(errors.New("say what to change, with -m or --cpus"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var l docker.Limited
	if err := dockerDo(ctx, http.MethodPatch, dockerPath(names[0], "/limits"), q, &l); err != nil {
		if !*force {
			err = errors.New(strings.Replace(err.Error(), `Send "force": true`, "Use -force", 1))
		}
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, l)
	}
	mem, cpu := "no limit", "no limit"
	if l.MemLimit > 0 {
		mem = dockerBytes(l.MemLimit)
	}
	if l.CPULimit > 0 {
		cpu = strconv.FormatFloat(l.CPULimit, 'g', -1, 64)
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "Container\t%s, %s\nMemory\t%s\nCPU cores\t%s\n", l.Name, l.State, mem, cpu)
	tw.Flush()
	for _, n := range l.Notes {
		fmt.Fprintln(stdout, n)
	}
	return exitOK
}

// parseMemory reads what docker run -m takes: 512m, 2g, or bytes.
func parseMemory(s string) (int64, error) {
	bad := fmt.Errorf("%q is not an amount of memory: use 512m or 2g", s)
	num := strings.TrimSuffix(strings.ToLower(s), "b")
	unit := 1.0
	for i, u := range []string{"k", "m", "g", "t"} {
		if n, ok := strings.CutSuffix(num, u); ok {
			num, unit = n, math.Pow(1024, float64(i+1))
			break
		}
	}
	f, err := strconv.ParseFloat(num, 64)
	if err != nil || math.IsNaN(f) || f < 0 || f*unit > 1<<50 {
		return 0, bad
	}
	return int64(f * unit), nil
}

func parseCores(s string) (float64, error) {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0, fmt.Errorf("%q is not a number of cores: use 0.5 or 2", s)
	}
	return f, nil
}

// dockerBytes is n in the units of -m.
func dockerBytes(n int64) string {
	f, unit := float64(n), "B"
	for _, u := range []string{"KB", "MB", "GB", "TB"} {
		if f < 1024 {
			break
		}
		f, unit = f/1024, u
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", f), ".0") + " " + unit
}

func dockerLogs(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker logs", stderr)
	var follow, times bool
	fs.BoolVar(&follow, "f", false, "go on with new lines until it stops, or Ctrl-C")
	fs.BoolVar(&follow, "follow", false, "same as -f")
	fs.BoolVar(&times, "t", false, "print the time of each line")
	n := fs.Int("n", 200, "how many `lines` from the end (0 to 5000)")
	fs.IntVar(n, "tail", 200, "same as -n")
	since := fs.String("since", "", "only lines since this `time`: 10m, or 2026-01-31T10:00:00Z")
	asJSON := fs.Bool("json", false, "print JSON; with -f one line each")
	names, code, ok := syncArgs(fs, args, "[-f] [-n lines] [-since time] [-t] [-json] <container>\n\nWhat the container wrote to stderr goes to stderr. Passwords and keys that are\nrecognised are hidden.\n", 1, 1, stderr)
	if !ok {
		return code
	}
	q := url.Values{"tail": {strconv.Itoa(*n)}}
	if *since != "" {
		q.Set("since", *since)
	}
	show := func(lines []docker.LogLine) {
		for _, l := range lines {
			if *asJSON {
				b, _ := json.Marshal(l)
				fmt.Fprintf(stdout, "%s\n", b)
				continue
			}
			w := stdout
			if l.Stream == "stderr" {
				w = stderr
			}
			if times && !l.At.IsZero() {
				fmt.Fprint(w, l.At.Local().Format("2006-01-02 15:04:05.000 "))
			}
			fmt.Fprint(w, l.Text)
			if l.Cut {
				fmt.Fprint(w, " …")
			}
			fmt.Fprintln(w)
		}
	}
	if !follow {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		var logs docker.Logs
		if err := dockerDo(ctx, http.MethodGet, dockerPath(names[0], "/logs?"+q.Encode()), nil, &logs); err != nil {
			return syncFail(fs, stderr, err)
		}
		if *asJSON {
			return printJSON(stdout, stderr, logs)
		}
		show(logs.Lines)
		return exitOK
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := dockerFollow(ctx, dockerPath(names[0], "/logs/stream?"+q.Encode()), show, func(note string) { fmt.Fprintf(stderr, "%s: %s\n", fs.Name(), note) })
	if err != nil && ctx.Err() == nil {
		return syncFail(fs, stderr, err)
	}
	return exitOK
}

// dockerFollow reads the daemon's stream of a log until it ends.
func dockerFollow(ctx context.Context, path string, show func([]docker.LogLine), note func(string)) error {
	sock, err := dockerSocket()
	if err != nil {
		return err
	}
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}}}
	defer hc.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://ferrybox"+dockerAt(path), nil)
	if err != nil {
		return err
	}
	res, err := hc.Do(req)
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("%w (no daemon on %s)", api.ErrNotRunning, sock)
	}
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		var no docker.Refusal
		if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&no) != nil || no.Error == "" {
			no.Error = res.Status
		}
		return errors.New(no.Error)
	}
	in := bufio.NewScanner(res.Body)
	in.Buffer(nil, 32<<20) // an event has many lines, each of them escaped
	event := ""
	for in.Scan() {
		if name, ok := strings.CutPrefix(in.Text(), "event: "); ok {
			event = name
			if event == "skipped" {
				note("it writes faster than can be shown, so some lines are left out")
			}
		}
		data, ok := strings.CutPrefix(in.Text(), "data: ")
		if !ok {
			continue
		}
		switch event {
		case "lines":
			var lines []docker.LogLine
			if err := json.Unmarshal([]byte(data), &lines); err != nil {
				return err
			}
			show(lines)
		case "end":
			var end docker.LogEnd
			if err := json.Unmarshal([]byte(data), &end); err != nil {
				return err
			}
			if end.Why != "" {
				return errors.New(end.Why)
			}
			return nil
		}
	}
	if err := in.Err(); err != nil {
		return err
	}
	return errors.New("ferrybox ended the stream")
}

func dockerRun(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker run", stderr)
	var q docker.RunRequest
	var ports, mounts, env listFlag
	var memory, cpus string
	for _, n := range []string{"p", "publish"} {
		fs.Var(&ports, n, "a `port` of this computer, or of the server with -on, that leads into it: 8080:80,\n53:53/udp, or 80 for a free one. Only that computer reaches it; 0.0.0.0:8080:80 opens it to others")
	}
	for _, n := range []string{"v", "volume"} {
		fs.Var(&mounts, n, "a volume or folder and where it sees it: `data:/data`, ./site:/site:ro.\nWith -on the folder is the server's: /srv/site:/site")
	}
	for _, n := range []string{"e", "env"} {
		fs.Var(&env, n, "a variable: `NAME=value`, or NAME to pass on this shell's")
	}
	fs.StringVar(&q.Name, "name", "", "its `name`")
	fs.StringVar(&memory, "m", "", "the most `memory`: 512m or 2g")
	fs.StringVar(&memory, "memory", "", "same as -m")
	fs.StringVar(&cpus, "cpus", "", "the most CPU, in `cores`: 1.5")
	fs.StringVar(&q.Restart, "restart", "", "the restart `rule`: no, on-failure[:3], unless-stopped or always")
	fs.StringVar(&q.Network, "network", "", "the `network` to join")
	fs.BoolVar(&q.Temporary, "temporary", false, "mark it as temporary, so that it shows among those to clean up")
	fs.Bool("d", true, "for those used to docker: it always runs in the background")
	asJSON := fs.Bool("json", false, "print how it ended as JSON, and no progress")
	dockerRunUsage(fs, stderr, "[flags] <image> [command...]\n\nRuns a new container in the background. Ferrybox refuses what would give a container\nthis computer: privileged, the host's network, your home folder, keys and Docker's socket.\n")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return exitUsage
	}
	q.Image, q.Command = fs.Arg(0), fs.Args()[1:]
	if err := fillRun(&q, ports, mounts, env, memory, cpus); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var run docker.Run
	if err := dockerDo(ctx, http.MethodPost, "/v1/docker/run", q, &run); err != nil {
		return syncFail(fs, stderr, err)
	}
	bar := &runProgress{w: stderr, tty: stdoutIsTTY(stderr), quiet: *asJSON}
	for asked := false; run.Ended == nil; {
		bar.show(run)
		select {
		case <-time.After(dockerRunPoll):
		case <-ctx.Done():
			if !asked {
				// Only a download can be cancelled. Past it, it takes seconds.
				asked = true
				bar.end()
				if err := dockerDo(context.Background(), http.MethodPost, "/v1/docker/runs/"+run.ID+"/cancel", nil, nil); err != nil {
					fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
				}
			}
			time.Sleep(dockerRunPoll)
		}
		var now docker.Run
		if err := dockerDo(context.Background(), http.MethodGet, "/v1/docker/runs/"+run.ID, nil, &now); err != nil {
			bar.end()
			return syncFail(fs, stderr, err)
		}
		run = now
	}
	bar.end()
	code := exitOK
	if run.Error != "" || run.State == docker.RunCancelled {
		code = exitError
	}
	if *asJSON {
		if c := printJSON(stdout, stderr, run); c != exitOK {
			return c
		}
		return code
	}
	for _, l := range run.Log {
		fmt.Fprintln(stdout, l.Text)
	}
	for _, n := range run.Notes {
		fmt.Fprintln(stderr, n)
	}
	switch {
	case run.Error != "":
		fmt.Fprintf(stderr, "%s: %s\n", fs.Name(), run.Error)
		if run.State == docker.RunEnded && run.Name != "" {
			fmt.Fprintf(stderr, "The container %s is still there.\n", run.Name)
		}
	case run.State == docker.RunCancelled:
		fmt.Fprintln(stderr, "Cancelled.")
	case run.State == docker.RunEnded:
		fmt.Fprintf(stdout, "%s ran and ended.\n", run.Name)
	default:
		fmt.Fprintf(stdout, "%s runs%s.\n", run.Name, dockerThere())
		for _, p := range run.Ports {
			if dockerOn != "" {
				fmt.Fprintf(stdout, "  Port %d of %s leads to its port %d/%s%s\n", p.Host, dockerOn, p.Container, p.Protocol, map[bool]string{true: ", from other computers too"}[p.Open])
				continue
			}
			fmt.Fprintf(stdout, "  localhost:%d leads to its port %d/%s%s\n", p.Host, p.Container, p.Protocol, map[bool]string{true: ", from other computers too"}[p.Open])
		}
	}
	return code
}

// runProgress prints how far a run is: on a terminal one line that changes,
// else a line for each step.
type runProgress struct {
	w          io.Writer
	tty, quiet bool
	state      string
	open       bool // the line is not ended
}

func (b *runProgress) show(r docker.Run) {
	if b.quiet {
		return
	}
	text := map[string]string{docker.RunPulling: "Downloading " + r.Image, docker.RunCreating: "Making the container",
		docker.RunStarting: "Starting it", docker.RunWatching: "Seeing whether it stays up"}[r.State]
	if !b.tty {
		if r.State != b.state && text != "" {
			fmt.Fprintln(b.w, text)
		}
		b.state = r.State
		return
	}
	if p := r.Pull; r.State == docker.RunPulling && p != nil && p.Total > 0 {
		text += fmt.Sprintf(": %s of %s, %d of %d layers", dockerBytes(p.Done), dockerBytes(p.Total), p.LayersDone, p.Layers)
	}
	fmt.Fprintf(b.w, "\r\x1b[K%s", text)
	b.open = true
}

func (b *runProgress) end() {
	if b.open {
		fmt.Fprint(b.w, "\r\x1b[K")
		b.open = false
	}
}

// fillRun reads the flags that docker run has its own words for. What it does
// not know is an error, never left out.
func fillRun(q *docker.RunRequest, ports, mounts, env []string, memory, cpus string) error {
	var err error
	if memory != "" {
		if q.Memory, err = parseMemory(memory); err != nil {
			return err
		}
	}
	if cpus != "" {
		if q.CPUs, err = parseCores(cpus); err != nil {
			return err
		}
	}
	for _, s := range ports {
		p, err := parsePort(s)
		if err != nil {
			return err
		}
		q.Ports = append(q.Ports, p)
	}
	for _, s := range mounts {
		m, err := parseMount(s)
		if err != nil {
			return err
		}
		q.Mounts = append(q.Mounts, m)
	}
	for _, s := range env {
		name, value, ok := strings.Cut(s, "=")
		if name == "" {
			return fmt.Errorf("-e needs NAME=value")
		}
		if !ok {
			if value, ok = os.LookupEnv(name); !ok {
				return fmt.Errorf("-e %s: this shell has no such variable", name)
			}
		}
		if q.Env == nil {
			q.Env = map[string]string{}
		}
		q.Env[name] = value
	}
	return nil
}

// parsePort reads [address:][port:]port[/udp].
func parsePort(s string) (docker.Port, error) {
	p := docker.Port{Protocol: "tcp"}
	bad := fmt.Errorf("-p %s: use 8080:80, 8080:80/udp or 0.0.0.0:8080:80", s)
	rest, proto, ok := strings.Cut(s, "/")
	if ok {
		p.Protocol = strings.ToLower(proto)
	}
	i := strings.LastIndexByte(rest, ':')
	var err error
	if p.Container, err = strconv.Atoi(rest[i+1:]); err != nil {
		return p, bad
	}
	if i < 0 {
		return p, nil
	}
	rest = rest[:i]
	host := rest
	if i := strings.LastIndexByte(rest, ':'); i >= 0 {
		host = rest[i+1:]
		switch strings.Trim(rest[:i], "[]") {
		case "127.0.0.1", "localhost", "::1":
		case "0.0.0.0", "::", "*":
			p.Open = true
		default:
			return p, fmt.Errorf("-p %s: the address is 127.0.0.1 for that computer only, or 0.0.0.0 for all", s)
		}
	}
	if host != "" { // 127.0.0.1::80 is any free port
		if p.Host, err = strconv.Atoi(host); err != nil || p.Host == 0 {
			return p, bad
		}
	}
	return p, nil
}

// parseMount reads source:target[:ro]. A source with a / or a dot in front is
// a folder, as for docker.
func parseMount(s string) (docker.RunMount, error) {
	var m docker.RunMount
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 || parts[0] == "" || parts[1] == "" {
		return m, fmt.Errorf("-v %s: use volume:/path, folder:/path or either with :ro", s)
	}
	m.Target = parts[1]
	if len(parts) == 3 {
		if !slices.Contains([]string{"ro", "rw"}, parts[2]) {
			return m, fmt.Errorf("-v %s: ferrybox knows ro and rw, not %q", s, parts[2])
		}
		m.ReadOnly = parts[2] == "ro"
	}
	src := parts[0]
	if dockerOn != "" && (strings.HasPrefix(src, "~") || strings.HasPrefix(src, ".") || strings.ContainsRune(src, '/') && !strings.HasPrefix(src, "/")) {
		return m, fmt.Errorf("-v %s: the folder is one on %s, so write its whole path: /srv/site:/site", s, dockerOn)
	}
	if src == "~" || strings.HasPrefix(src, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return m, err
		}
		src = home + src[1:]
	}
	if !strings.HasPrefix(src, ".") && !strings.ContainsRune(src, '/') {
		m.Volume = src
		return m, nil
	}
	if filepath.IsAbs(src) || dockerOn != "" {
		m.Folder = src // not cleaned: the daemon follows links before ..
		return m, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return m, err
	}
	m.Folder = wd + string(filepath.Separator) + src
	return m, nil
}
