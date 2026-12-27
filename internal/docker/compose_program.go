package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// composeProgram is docker compose on this computer: also for the Docker of a
// server, which it is told the socket of.
type composeProgram struct {
	path    string
	args    []string // before its own: "compose" for docker itself
	version string
	// tried is when this was looked for.
	tried time.Time
}

// oldestCompose is the first with config --no-env-resolution, without which a
// file would be shown other files of this computer.
var oldestCompose = [2]int{2, 35}

// composeAgain is how long an answer about the program is good. An upgrade of
// it is seen after that.
const composeAgain = 5 * time.Minute

// ComposeProgram is what the API says of it.
type ComposeProgram struct {
	OK      bool   `json:"ok"`
	Version string `json:"version,omitempty"`
	Path    string `json:"path,omitempty"`
	// Why it cannot be used, and Install the command that helps, "" when it
	// is another way on each system.
	Why     string `json:"why,omitempty"`
	Install string `json:"install,omitempty"`
}

// composeDirs are where Docker's programs usually are, for a daemon whose PATH
// has none of them, and composePlugins where docker keeps its plugins.
var composeDirs = []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/snap/bin", "/home/linuxbrew/.linuxbrew/bin"}

func composePlugins(home string) []string {
	return []string{filepath.Join(home, ".docker/cli-plugins"), "/usr/local/lib/docker/cli-plugins", "/usr/local/libexec/docker/cli-plugins",
		"/usr/lib/docker/cli-plugins", "/usr/libexec/docker/cli-plugins", "/opt/homebrew/lib/docker/cli-plugins",
		"/Applications/Docker.app/Contents/Resources/cli-plugins", "/home/linuxbrew/.linuxbrew/lib/docker/cli-plugins"}
}

// findCompose looks for the program. As a plugin it also runs by itself, so
// docker is only needed when the plugin is somewhere else.
func findCompose(ctx context.Context, home string) (composeProgram, error) {
	exe := func(name string) string {
		if runtime.GOOS == "windows" {
			return name + ".exe"
		}
		return name
	}
	var try []composeProgram
	add := func(path string, args ...string) {
		if fi, err := os.Stat(path); err == nil && !fi.IsDir() {
			try = append(try, composeProgram{path: path, args: args})
		}
	}
	anywhere := func(name string, args ...string) {
		if p, err := exec.LookPath(name); err == nil {
			if abs, err := filepath.Abs(p); err == nil {
				add(abs, args...)
			}
		}
		for _, d := range composeDirs {
			add(filepath.Join(d, exe(name)), args...)
		}
	}
	for _, d := range composePlugins(home) {
		add(filepath.Join(d, exe("docker-compose")))
	}
	anywhere("docker-compose")
	anywhere("docker", "compose")
	old := ""
	for _, p := range try {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		cmd := exec.CommandContext(ctx, p.path, append(p.args, "version", "--short")...)
		cmd.Env = composeEnv(home, p.path, "")
		cmd.WaitDelay = time.Second
		out, err := cmd.Output()
		cancel()
		if err != nil {
			continue // docker without the plugin, or the old one in Python
		}
		p.version = strings.TrimPrefix(strings.TrimSpace(string(out)), "v")
		if composeOld(p.version) {
			old = p.version
			continue
		}
		return p, nil
	}
	if old != "" {
		return composeProgram{}, ctlRefuse(http.StatusFailedDependency, "no_compose", "docker compose %s is here, and ferrybox needs %d.%d or newer.", old, oldestCompose[0], oldestCompose[1])
	}
	return composeProgram{}, ctlRefuse(http.StatusFailedDependency, "no_compose", "docker compose is not installed on this computer. ferrybox needs it to read a compose file.")
}

func composeOld(version string) bool {
	major, rest, _ := strings.Cut(version, ".")
	minor, _, _ := strings.Cut(rest, ".")
	a, err1 := strconv.Atoi(major)
	b, err2 := strconv.Atoi(minor)
	if err1 != nil || err2 != nil {
		return false // one that was built by hand
	}
	return a < oldestCompose[0] || a == oldestCompose[0] && b < oldestCompose[1]
}

// composeInstall is the command that installs or upgrades it, where one does.
func composeInstall() string {
	switch runtime.GOOS {
	case "darwin":
		return "brew install docker-compose"
	case "linux":
		if _, err := os.Stat("/etc/debian_version"); err == nil {
			return "sudo apt-get install docker-compose-plugin"
		}
	}
	return ""
}

// composeEnv is all that docker compose gets of this computer's environment: a
// file can ask for any variable, and the ones of ferrybox are not its concern.
func composeEnv(home, program, socket string) []string {
	path := []string{filepath.Dir(program)}
	if p := os.Getenv("PATH"); p != "" {
		path = append(path, p)
	}
	path = append(path, composeDirs...)
	env := []string{"PATH=" + strings.Join(append(path, "/bin"), string(os.PathListSeparator)), "HOME=" + home,
		// A file does not come from somewhere else in the middle of it.
		"COMPOSE_EXPERIMENTAL_GIT_REMOTE=false", "COMPOSE_EXPERIMENTAL_OCI_REMOTE=false", "COMPOSE_MENU=false", "COMPOSE_ANSI=never"}
	if socket != "" {
		env = append(env, "DOCKER_HOST=unix://"+socket)
	}
	if dir := os.Getenv("DOCKER_CONFIG"); dir != "" { // sign-ins to registries
		env = append(env, "DOCKER_CONFIG="+dir)
	}
	if runtime.GOOS == "windows" {
		for _, n := range []string{"SystemRoot", "USERPROFILE", "TEMP"} {
			env = append(env, n+"="+os.Getenv(n))
		}
	}
	return env
}

// program is docker compose, looked for once in a while.
func (x *Compose) program(ctx context.Context) (composeProgram, error) {
	x.finding.Lock()
	defer x.finding.Unlock()
	if x.found.path != "" && time.Since(x.found.tried) < composeAgain {
		if _, err := os.Stat(x.found.path); err == nil {
			return x.found, nil
		}
	}
	find := x.find
	if find == nil {
		find = findCompose
	}
	p, err := find(ctx, x.Control.Home)
	if err != nil {
		return p, err
	}
	p.tried = time.Now()
	x.found = p
	return p, nil
}

// composeRun is one run of docker compose.
type composeRun struct {
	dir  string // where the project's files are
	name string // "": what the file says
	// profiles are those that are on; nil: what .env says.
	profiles []string
	ports    bool // composePorts goes on top of the file
	args     []string
	// each hears what it says while it runs, a line at a time.
	each func(string)
	// slow: without a limit in time.
	slow bool
}

// composeError is docker compose saying no.
type composeError struct {
	said string // the last thing it said
	all  string
}

func (e *composeError) Error() string { return e.said }

// runCompose runs it and gives back what it printed.
func (x *Compose) runCompose(ctx context.Context, socket string, r composeRun) ([]byte, error) {
	if x.runs != nil {
		return x.runs(ctx, r)
	}
	p, err := x.program(ctx)
	if err != nil {
		return nil, err
	}
	args := append([]string{}, p.args...)
	args = append(args, "--project-directory", r.dir)
	if r.name != "" {
		args = append(args, "--project-name", r.name)
	}
	args = append(args, "--file", filepath.Join(r.dir, composeFile))
	if r.ports {
		args = append(args, "--file", filepath.Join(r.dir, composePorts))
	}
	args = append(args, "--env-file", filepath.Join(r.dir, composeDotenv))
	args = append(args, r.args...)
	if !r.slow {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, askFor)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, p.path, args...)
	cmd.Dir = r.dir
	cmd.Env = composeEnv(x.Control.Home, p.path, socket)
	if r.profiles != nil { // over what .env says, also when none is on
		cmd.Env = append(cmd.Env, "COMPOSE_PROFILES="+strings.Join(r.profiles, ","))
	}
	// It ends what it does and leaves nothing half written, when asked.
	cmd.Cancel = func() error {
		if cmd.Process.Signal(os.Interrupt) == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
	cmd.WaitDelay = 15 * time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	said := &saidLines{each: r.each}
	cmd.Stderr = said
	err = cmd.Run()
	said.end()
	if err == nil {
		return out.Bytes(), nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return nil, ctlRefuse(http.StatusBadGateway, "no_compose", "docker compose could not be run: %v", err)
	}
	e := &composeError{said: said.why(), all: said.text()}
	if e.said == "" {
		e.said = fmt.Sprintf("docker compose ended with code %d and said nothing.", exit.ExitCode())
	}
	return nil, e
}

// saidLines keeps what docker compose says on stderr.
type saidLines struct {
	each func(string)
	mu   sync.Mutex
	part []byte
	// lines are those that are no warnings and no progress.
	lines []string
	fault string
}

func (s *saidLines) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.part = append(s.part, p...)
	for {
		i := bytes.IndexByte(s.part, '\n')
		if i < 0 {
			if len(s.part) > 1<<20 {
				s.part = s.part[:0]
			}
			return len(p), nil
		}
		s.line(string(s.part[:i]))
		s.part = s.part[i+1:]
	}
}

func (s *saidLines) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.part) > 0 {
		s.line(string(s.part))
		s.part = nil
	}
}

func (s *saidLines) line(l string) {
	l = strings.TrimRight(l, "\r ")
	if l == "" {
		return
	}
	if s.each != nil {
		s.each(l)
	}
	if i := strings.IndexByte(l, '{'); i >= 0 && json.Valid([]byte(l[i:])) {
		var e struct {
			Error   bool
			Message string
		}
		if json.Unmarshal([]byte(l[i:]), &e) == nil && e.Error {
			s.fault = e.Message
		}
		return
	}
	if strings.HasPrefix(l, "time=") && strings.Contains(l, "level=warning") {
		return
	}
	if s.lines = append(s.lines, l); len(s.lines) > 50 {
		s.lines = s.lines[1:]
	}
}

func (s *saidLines) text() string { return strings.Join(s.lines, "\n") }

func (s *saidLines) why() string {
	if s.fault != "" {
		return s.fault
	}
	return s.text()
}

// composeEvent is a line of --progress json.
type composeEvent struct {
	ID      string `json:"id"`
	Parent  string `json:"parent_id"`
	Status  string `json:"status"` // Working, Done, Warning, Error
	Text    string `json:"text"`
	Details string `json:"details"`
	Current int64  `json:"current"`
	Total   int64  `json:"total"`
}

func readEvent(line string) (composeEvent, bool) {
	var e composeEvent
	i := strings.IndexByte(line, '{') // a question can be in front of it
	if i < 0 || json.Unmarshal([]byte(line[i:]), &e) != nil || e.ID == "" {
		return e, false
	}
	return e, true
}

// dotenvNames are the variables that docker compose sees, with their values:
// those of the .env file in dir, and the few of composeEnv.
func (x *Compose) dotenvNames(ctx context.Context, dir string) (map[string]string, error) {
	nothing, err := os.MkdirTemp(dir, "env-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(nothing)
	if err := os.WriteFile(filepath.Join(nothing, composeFile), []byte("services: {}\n"), 0o600); err != nil {
		return nil, err
	}
	in, err := os.Open(filepath.Join(dir, composeDotenv))
	if err != nil {
		return nil, err
	}
	defer in.Close()
	text, err := io.ReadAll(io.LimitReader(in, 4<<20))
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(nothing, composeDotenv), text, 0o600); err != nil {
		return nil, err
	}
	out, err := x.runCompose(ctx, "", composeRun{dir: nothing, name: "x", args: []string{"config", "--environment"}})
	if err != nil {
		return nil, err
	}
	vars := map[string]string{}
	lines := bufio.NewScanner(bytes.NewReader(out))
	lines.Buffer(nil, 4<<20)
	last := ""
	for lines.Scan() {
		name, value, ok := strings.Cut(lines.Text(), "=")
		if !ok || !dotenvLine.MatchString(name+"=") {
			if last != "" { // the next line of a long value
				vars[last] += "\n" + lines.Text()
			}
			continue
		}
		vars[name], last = value, name
	}
	return vars, lines.Err()
}
