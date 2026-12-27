package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Providers.
const (
	ProviderColima = "colima"
	ProviderOther  = "other"
)

const defaultProfile = "default"

// place is somewhere Docker could be.
type place struct {
	socket   string
	provider string
	profile  string
	// lima is the folder of the virtual machine's own files, "" where
	// ferrybox knows of none.
	lima string
}

// system is what is asked of this computer. Tests replace its parts.
type system struct {
	getenv func(string) string
	home   string
	// socket is where Docker is when nothing says otherwise.
	socket string
	// proc is /proc on a Linux without a virtual machine in between.
	proc      string
	contained func() bool
	alive     func(pid int) bool
	run       func(ctx context.Context, name string, args ...string) ([]byte, error)

	// What Colima is started and stopped with (colima_starter.go).
	goos string
	uid  int
	// programs are where programs are that the PATH does not have.
	programs []string
	// agents is where the launchd jobs of all users are.
	agents string
	// detach runs a program that goes on when ferrybox ends.
	detach func(ctx context.Context, p detached) error
}

func thisSystem() *system {
	home, _ := os.UserHomeDir()
	return &system{getenv: os.Getenv, home: home, socket: "/var/run/docker.sock", proc: "/proc",
		contained: contained, alive: alive, run: runProgram,
		goos: runtime.GOOS, uid: os.Getuid(), programs: composeDirs, agents: "/Library/LaunchAgents", detach: runDetached}
}

// contained says whether ferrybox itself runs in a container. From there it
// cannot tell how Docker is, not even with the socket handed in.
func contained() bool {
	for _, f := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(f); err == nil {
			return true
		}
	}
	return false
}

// runError is a program that failed.
type runError struct {
	code int
	said string
	err  error
}

func (e *runError) Error() string {
	if e.said != "" {
		return e.said
	}
	return e.err.Error()
}

func (e *runError) Unwrap() error { return e.err }

func runProgram(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	var said bytes.Buffer
	cmd.Stderr = &said
	out, err := cmd.Output()
	if err == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		return out, errors.New("it took too long")
	}
	e := &runError{code: -1, err: err}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		e.code = exit.ExitCode()
	}
	// The last line is the reason; ssh can say other things before it.
	if lines := strings.Split(strings.TrimSpace(said.String()), "\n"); len(lines) > 0 {
		e.said = cut(strings.TrimSpace(lines[len(lines)-1]), 200)
	}
	return out, e
}

func cut(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most-1]) + "…"
	}
	return s
}

// places are where Docker could be, the likeliest first. Finding them asks
// nothing of Docker.
func (s *system) places() []place {
	if s.contained() {
		return nil
	}
	var out []place
	for _, home := range s.colimaHomes() {
		out = append(out, colimaPlaces(home)...)
	}
	add := func(socket string) {
		same := func(p place) bool { return p.socket == socket }
		if real, err := filepath.EvalSymlinks(socket); err == nil {
			same = func(p place) bool { return p.socket == socket || p.socket == real }
		}
		if !slices.ContainsFunc(out, same) {
			out = append(out, place{socket: socket, provider: ProviderOther})
		}
	}
	if path, ok := strings.CutPrefix(s.getenv("DOCKER_HOST"), "unix://"); ok && filepath.IsAbs(path) {
		add(filepath.Clean(path))
		return out // that is the one this user means
	}
	if _, err := os.Stat(s.socket); err == nil {
		add(s.socket)
	}
	return out
}

func (s *system) colimaHomes() []string {
	if dir := s.getenv("COLIMA_HOME"); dir != "" {
		return []string{dir}
	}
	if s.home == "" {
		return nil
	}
	config := s.getenv("XDG_CONFIG_HOME")
	if config == "" {
		config = filepath.Join(s.home, ".config")
	}
	return []string{filepath.Join(s.home, ".colima"), filepath.Join(config, "colima")}
}

// colimaPlaces are the profiles in Colima's folder that have a virtual
// machine and run Docker in it, the default one first.
func colimaPlaces(home string) []place {
	entries, _ := os.ReadDir(filepath.Join(home, "_lima"))
	var out []place
	for _, e := range entries {
		profile := defaultProfile
		if e.Name() != "colima" {
			var ok bool
			if profile, ok = strings.CutPrefix(e.Name(), "colima-"); !ok || profile == "" {
				continue
			}
		}
		p := place{socket: filepath.Join(home, profile, "docker.sock"), provider: ProviderColima, profile: profile,
			lima: filepath.Join(home, "_lima", e.Name())}
		if _, err := os.Stat(filepath.Join(p.lima, "ssh.config")); err != nil {
			continue // being made, or deleted
		}
		if _, err := os.Lstat(p.socket); err != nil && !runsDocker(filepath.Join(home, profile, "colima.yaml")) {
			continue
		}
		out = append(out, p)
	}
	slices.SortStableFunc(out, func(a, b place) int {
		switch {
		case a.profile == b.profile:
			return 0
		case a.profile == defaultProfile:
			return -1
		case b.profile == defaultProfile:
			return 1
		}
		return strings.Compare(a.profile, b.profile)
	})
	return out
}

// runsDocker reads the runtime out of a profile's settings: with containerd
// there is no Docker to find.
func runsDocker(file string) bool {
	b, err := os.ReadFile(file)
	if err != nil {
		return true
	}
	for line := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(line, "runtime:"); ok {
			v, _, _ = strings.Cut(v, "#")
			v = strings.Trim(v, " \t\r\n\"'")
			return v == "" || v == "docker"
		}
	}
	return true
}

// vmUp says whether p's virtual machine runs, since when, and how that was
// seen. Lima leaves the pid files behind when it is killed or the computer
// restarts, and another program can have the number by then.
func (s *system) vmUp(ctx context.Context, p place) (up bool, since time.Time, detail string) {
	detail = "no pid file"
	for _, name := range []string{"vz.pid", "qemu.pid", "ha.pid"} {
		file := filepath.Join(p.lima, name)
		b, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || pid <= 1 {
			continue
		}
		if !s.alive(pid) {
			detail = fmt.Sprintf("process %d of %s has ended", pid, name)
			continue
		}
		if comm, err := s.run(ctx, "ps", "-o", "comm=", "-p", strconv.Itoa(pid)); err == nil {
			if c := strings.ToLower(string(comm)); !strings.Contains(c, "lima") && !strings.Contains(c, "qemu") {
				detail = fmt.Sprintf("process %d of %s is another program now", pid, name)
				continue
			}
		}
		if st, err := os.Stat(file); err == nil {
			since = st.ModTime()
		}
		return true, since, fmt.Sprintf("process %d of %s runs", pid, name)
	}
	return false, time.Time{}, detail
}

// inside runs a command in p's virtual machine. Never over Lima's shared
// connection: that can be the dead part, and whoever opens it owns it.
// Docker's socket would then depend on ferrybox.
func (s *system) inside(ctx context.Context, p place, command ...string) ([]byte, error) {
	args := []string{"-F", filepath.Join(p.lima, "ssh.config"),
		"-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5",
		"lima-" + filepath.Base(p.lima)}
	return s.run(ctx, "ssh", append(args, command...)...)
}

// sshFailed says whether ssh itself failed, not the command it ran.
func sshFailed(err error) bool {
	var e *runError
	return errors.As(err, &e) && (e.code == 255 || e.code == -1)
}

// vmRow is a line of `docker ps`.
type vmRow struct {
	ID, Names, Image, State, Status, Labels string
}

// vmContainers asks Docker inside the virtual machine. All of them, stopped
// ones too, to tell a stopped container from a removed one.
func (s *system) vmContainers(ctx context.Context, p place) ([]vmRow, error) {
	out, err := s.inside(ctx, p, "docker", "ps", "--all", "--no-trunc", "--format", "json")
	if err != nil {
		return nil, err
	}
	rows := []vmRow{}
	lines := bufio.NewScanner(bytes.NewReader(out))
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		if len(bytes.TrimSpace(lines.Bytes())) == 0 {
			continue
		}
		var r vmRow
		if err := json.Unmarshal(lines.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("reading its containers: %w", err)
		}
		rows = append(rows, r)
	}
	return rows, lines.Err()
}

func (r vmRow) label(name string) string {
	for l := range strings.SplitSeq(r.Labels, ",") {
		if v, ok := strings.CutPrefix(l, name+"="); ok {
			return v
		}
	}
	return ""
}

var exitedRE = regexp.MustCompile(`^Exited \((\d+)\)`)

func (r vmRow) exit() *int {
	m := exitedRE.FindStringSubmatch(r.Status)
	if m == nil {
		return nil
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return nil
	}
	return &n
}

// onMac says whether ferrybox can start and stop Colima here.
var onMac = runtime.GOOS == "darwin"

// machineCommand starts or restarts p's virtual machine. ferrybox's own
// command is better than Colima's where there is one: Colima then does not
// depend on the terminal it was started from.
func (p Status) machineCommand(verb string) string {
	switch {
	case !onMac:
		return p.colimaCommand(verb)
	case p.Profile == "" || p.Profile == defaultProfile:
		return "ferrybox docker colima " + verb
	}
	return "ferrybox docker colima " + verb + " -profile " + p.Profile
}

// colimaCommand is a colima command for p, to show to people.
func (p Status) colimaCommand(verb string) string {
	if p.Profile == "" || p.Profile == defaultProfile {
		return "colima " + verb
	}
	return "colima " + verb + " --profile " + p.Profile
}
