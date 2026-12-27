package docker

import (
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/ns"
)

// Whoever starts Colima owns its virtual machine and the ssh connection that
// carries Docker's socket: when that program is ended, macOS can end them too.
// So ferrybox never starts Colima itself. launchd does, with the user's own
// job where there is one, else with one of ferrybox's that does nothing at
// login.

// detached is a program that goes on when ferrybox ends.
type detached struct {
	name string
	args []string
	env  []string
	log  string // the file for what it says
	// started hears its pid.
	started func(pid int)
}

var errStillRuns = errors.New("it still runs")

// runDetached waits for p until ctx is over, and then leaves it running.
func runDetached(ctx context.Context, p detached) error {
	out, err := os.OpenFile(p.log, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	cmd := exec.Command(p.name, p.args...)
	cmd.Env, cmd.Stdout, cmd.Stderr, cmd.SysProcAttr, cmd.Dir = p.env, out, out, ownSession(), "/"
	if err := cmd.Start(); err != nil {
		return err
	}
	if p.started != nil {
		p.started(cmd.Process.Pid)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return errStillRuns
	}
}

// colimaProgram is where the colima program is, or "".
func (s *system) colimaProgram() string {
	for _, dir := range append(filepath.SplitList(s.getenv("PATH")), s.programs...) {
		if !filepath.IsAbs(dir) {
			continue
		}
		file := filepath.Join(dir, "colima")
		if st, err := os.Stat(file); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return file
		}
	}
	return ""
}

// colimaEnv is all that colima gets of ferrybox's environment: a variable of
// Lima's or Colima's from somewhere else would have it find another machine.
func (s *system) colimaEnv(p place) [][2]string {
	dirs := []string{filepath.Dir(s.colimaProgram())}
	for _, d := range append(slices.Clone(s.programs), "/usr/bin", "/bin", "/usr/sbin", "/sbin") {
		if !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	env := [][2]string{{"HOME", s.home}, {"PATH", strings.Join(dirs, ":")},
		// It would write its settings file anew, without the user's comments.
		{"COLIMA_SAVE_CONFIG", "false"}}
	for _, name := range []string{"USER", "LOGNAME", "LANG", "TMPDIR", "SSH_AUTH_SOCK", "DOCKER_CONFIG"} {
		if v := s.getenv(name); v != "" {
			env = append(env, [2]string{name, v})
		}
	}
	if p.colimaHome() != filepath.Join(s.home, ".colima") {
		env = append(env, [2]string{"COLIMA_HOME", p.colimaHome()})
	}
	return env
}

// loginJob is a job of launchd's that starts Colima, made by the user.
type loginJob struct {
	label, file string
	// logs are where it writes what Colima says.
	logs []string
	// abandon: what it started goes on when it has ended.
	abandon bool
	// keeps: launchd starts it again whenever it ends.
	keeps bool
	// foreground: it does not end while the machine runs.
	foreground bool
	// fixed are the settings that it gives Colima, whatever the file says.
	fixed []string
	// loaded: launchd knows it, and busy: it runs now.
	loaded, busy bool
}

// loginJobs are the user's jobs that start p.
func (s *system) loginJobs(ctx context.Context, p place) []loginJob {
	var out []loginJob
	for _, dir := range []string{filepath.Join(s.home, "Library/LaunchAgents"), s.agents} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.plist"))
		for _, file := range files {
			b, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			if bytes.HasPrefix(b, []byte("bplist")) {
				if b, err = s.run(ctx, "plutil", "-convert", "xml1", "-o", "-", file); err != nil {
					continue
				}
			}
			j, ok := s.readJob(b, p)
			if !ok {
				continue
			}
			j.file = file
			if st, err := s.launchState(ctx, j.label); err == nil {
				j.loaded, j.busy = true, st.running
			}
			out = append(out, j)
		}
	}
	return out
}

// readJob reads a plist, and says whether it starts p.
func (s *system) readJob(b []byte, p place) (loginJob, bool) {
	top, err := readPlist(b)
	if err != nil {
		return loginJob{}, false
	}
	j := loginJob{}
	j.label, _ = top["Label"].(string)
	j.abandon, _ = top["AbandonProcessGroup"].(bool)
	switch keep := top["KeepAlive"].(type) {
	case bool:
		j.keeps = keep
	case map[string]any:
		j.keeps = len(keep) > 0
	}
	for _, k := range []string{"StandardErrorPath", "StandardOutPath"} {
		if f, _ := top[k].(string); filepath.IsAbs(f) && !slices.Contains(j.logs, f) {
			j.logs = append(j.logs, f)
		}
	}
	env, _ := top["EnvironmentVariables"].(map[string]any)
	get := func(name string) string { v, _ := env[name].(string); return v }
	var args []string
	list, _ := top["ProgramArguments"].([]any)
	for _, a := range list {
		t, _ := a.(string)
		args = append(args, t)
	}
	if prog, _ := top["Program"].(string); prog != "" {
		args = append([]string{prog}, args[min(1, len(args)):]...)
	}
	// sh -c "exec colima start"
	if len(args) == 3 && slices.Contains([]string{"sh", "bash", "zsh"}, filepath.Base(args[0])) && regexp.MustCompile(`^-[lic]*c$`).MatchString(args[1]) &&
		!strings.ContainsAny(args[2], "|&;<>()$`\\\"'*?~#\n") {
		args = strings.Fields(args[2])
		if len(args) > 0 && args[0] == "exec" {
			args = args[1:]
		}
	}
	if j.label == "" || len(args) < 2 || filepath.Base(args[0]) != "colima" {
		return j, false
	}
	starts, profile, edits := false, get("COLIMA_PROFILE"), false
	for i := 1; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			switch {
			case !starts && a != "start":
				return j, false // another command
			case !starts:
				starts = true
			default:
				profile = a
			}
			continue
		}
		name, value, has := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !has && !colimaSwitches[name] && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			i++
			value = args[i]
		}
		switch name {
		case "p", "profile":
			profile = value
		case "f", "foreground":
			j.foreground = value != "false"
		case "e", "edit":
			edits = value != "false"
		case "c", "cpu", "cpus":
			j.fixed = append(j.fixed, "processors")
		case "m", "memory":
			j.fixed = append(j.fixed, "memory")
		case "d", "disk":
			j.fixed = append(j.fixed, "disk")
		}
	}
	profile = strings.TrimPrefix(profile, "colima-")
	if profile == "" || profile == "colima" {
		profile = defaultProfile
	}
	home := cmp.Or(get("COLIMA_HOME"), p.colimaHome())
	return j, starts && !edits && profile == p.profile && filepath.Clean(home) == filepath.Clean(p.colimaHome())
}

// colimaSwitches are the flags of `colima start` that take no value.
var colimaSwitches = map[string]bool{"f": true, "foreground": true, "e": true, "edit": true, "k": true, "kubernetes": true, "s": true, "ssh-agent": true,
	"verbose": true, "very-verbose": true, "activate": true, "ssh-config": true, "save-config": true, "network-address": true, "network-host-addresses": true,
	"network-preferred-route": true, "nested-virtualization": true, "z": true, "vz-rosetta": true, "binfmt": true, "force": true}

// readPlist reads the dictionary of an XML property list.
func readPlist(b []byte) (map[string]any, error) {
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = true
	for {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		if s, ok := t.(xml.StartElement); ok && s.Name.Local == "dict" {
			v, err := plistValue(d, s, 0)
			top, _ := v.(map[string]any)
			return top, err
		}
	}
}

func plistValue(d *xml.Decoder, at xml.StartElement, deep int) (any, error) {
	if deep > 20 {
		return nil, errors.New("too deep")
	}
	kind := at.Name.Local
	if kind != "dict" && kind != "array" {
		var text string
		if err := d.DecodeElement(&text, &at); err != nil {
			return nil, err
		}
		switch kind {
		case "true", "false":
			return kind == "true", nil
		}
		return text, nil
	}
	dict, list, key := map[string]any{}, []any{}, ""
	for {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch t := t.(type) {
		case xml.EndElement:
			if kind == "dict" {
				return dict, nil
			}
			return list, nil
		case xml.StartElement:
			if kind == "dict" && t.Name.Local == "key" {
				if err := d.DecodeElement(&key, &t); err != nil {
					return nil, err
				}
				continue
			}
			v, err := plistValue(d, t, deep+1)
			if err != nil {
				return nil, err
			}
			dict[key], list = v, append(list, v)
		}
	}
}

// launchState is what launchd says of a job.
type launchState struct {
	running bool
	runs    int
	exit    int // the last exit code; -1 when there is none
}

var (
	launchRuns = regexp.MustCompile(`(?m)^\s*runs = (\d+)$`)
	launchExit = regexp.MustCompile(`(?m)^\s*last exit code = (\d+)`)
	launchIs   = regexp.MustCompile(`(?m)^\tstate = (.+)$`)
)

func (s *system) launchDomain() string { return "gui/" + strconv.Itoa(s.uid) }

// launchState fails when launchd does not know the job.
func (s *system) launchState(ctx context.Context, label string) (launchState, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := s.run(ctx, "launchctl", "print", s.launchDomain()+"/"+label)
	if err != nil {
		return launchState{}, err
	}
	st := launchState{exit: -1}
	if m := launchIs.FindSubmatch(out); m != nil {
		st.running = strings.TrimSpace(string(m[1])) != "not running"
	}
	if m := launchRuns.FindSubmatch(out); m != nil {
		st.runs, _ = strconv.Atoi(string(m[1]))
	}
	if m := launchExit.FindSubmatch(out); m != nil {
		st.exit, _ = strconv.Atoi(string(m[1]))
	}
	return st, nil
}

// starter is what starts p.
type starter struct {
	label string
	own   bool
	// file is the job's.
	file string
	logs []string
	// stays: the job does not end while the machine runs.
	stays bool
}

// starterFor picks what starts p, out of the user's jobs.
func (x *Colima) starterFor(p place, jobs []loginJob) starter {
	for _, j := range jobs {
		// A job in the foreground goes on after `colima stop`, and then starts
		// nothing when it is asked to.
		if j.loaded && (j.foreground && !j.busy || !j.foreground && j.abandon) {
			return starter{label: j.label, file: j.file, logs: j.logs, stays: j.foreground}
		}
	}
	label := ns.Label(ns.Name()) + ".colima"
	if p.profile != defaultProfile {
		label += "-" + p.profile
	}
	return starter{label: label, own: true, file: filepath.Join(x.dir, label+".plist"), logs: []string{filepath.Join(x.dir, filepath.Base(p.lima)+"-start.log")}}
}

// keptBy is the job that would start p again right after it was stopped.
func keptBy(jobs []loginJob) *loginJob {
	for i, j := range jobs {
		if j.loaded && j.keeps && !j.foreground {
			return &jobs[i]
		}
	}
	return nil
}

// colimaPlist is ferrybox's own job. It has no RunAtLoad and is in no folder
// that launchd reads at login, so it starts nothing by itself.
func colimaPlist(label, program, profile, log string, env [][2]string) []byte {
	var b bytes.Buffer
	str := func(tag, v string) {
		b.WriteString("<" + tag + ">")
		xml.EscapeText(&b, []byte(v))
		b.WriteString("</" + tag + ">\n")
	}
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- ferrybox writes this file. It starts Colima when you ask ferrybox to, never at login. -->
<plist version="1.0">
<dict>
`)
	key := func(k string) { b.WriteString("\t<key>" + k + "</key>\n") }
	key("Label")
	b.WriteString("\t")
	str("string", label)
	key("ProgramArguments")
	b.WriteString("\t<array>\n")
	for _, a := range []string{program, "start", "--profile=" + profile} {
		b.WriteString("\t\t")
		str("string", a)
	}
	b.WriteString("\t</array>\n")
	key("EnvironmentVariables")
	b.WriteString("\t<dict>\n")
	for _, e := range env {
		b.WriteString("\t\t")
		str("key", e[0])
		b.WriteString("\t\t")
		str("string", e[1])
	}
	b.WriteString("\t</dict>\n")
	// The virtual machine goes on when `colima start` has ended.
	key("AbandonProcessGroup")
	b.WriteString("\t<true/>\n")
	key("ProcessType")
	b.WriteString("\t<string>Interactive</string>\n")
	for _, k := range []string{"StandardOutPath", "StandardErrorPath"} {
		key(k)
		b.WriteString("\t")
		str("string", log)
	}
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes()
}

// kick has launchd start p. Only while its machine is off: loading ferrybox's
// job anew ends what is left of its last run.
func (x *Colima) kick(ctx context.Context, p place, st starter) (before launchState, err error) {
	s := x.sys()
	target := s.launchDomain() + "/" + st.label
	launchctl := func(args ...string) error {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		_, err := s.run(ctx, "launchctl", args...)
		return err
	}
	if st.own {
		program := s.colimaProgram()
		if program == "" {
			return before, errors.New("the colima program is not there any more")
		}
		if err := writeSurely(st.file, colimaPlist(st.label, program, p.profile, st.logs[0], s.colimaEnv(p)), 0o600); err != nil {
			return before, err
		}
		_ = os.Remove(st.logs[0])
		_ = launchctl("bootout", target) // not loaded is fine
		// Right after that, launchd can still be busy with the old one.
		for try := 1; ; try++ {
			if err = launchctl("bootstrap", s.launchDomain(), st.file); err == nil {
				break
			}
			if try == 5 || !pauseFor(ctx, x.wait.settle) {
				return before, fmt.Errorf("launchd does not take the job that starts Colima: %w", err)
			}
		}
	}
	before, err = s.launchState(ctx, st.label)
	if err != nil {
		return before, fmt.Errorf("launchd does not know the job that starts Colima: %w", err)
	}
	if err := launchctl("kickstart", target); err != nil {
		return before, fmt.Errorf("launchd does not start Colima: %w", err)
	}
	return before, nil
}

// pauseFor waits, and says whether ctx still goes on.
func pauseFor(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// logSizes notes how long the logs are, for lastError.
func logSizes(files []string) map[string]int64 {
	out := map[string]int64{}
	for _, f := range files {
		if st, err := os.Stat(f); err == nil {
			out[f] = st.Size()
		}
	}
	return out
}

var logrusMsg = regexp.MustCompile(`level=(\w+) msg=("(?:[^"\\]|\\.)*"|\S+)`)

// lastError is what Colima said last in its logs after they had these sizes:
// its last error, else its last line.
func lastError(files []string, sizes map[string]int64) string {
	last, bad := "", ""
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			continue
		}
		from := sizes[name]
		if st, err := f.Stat(); err == nil {
			if st.Size() < from {
				from = 0
			}
			from = max(from, st.Size()-32<<10)
		}
		b, _ := io.ReadAll(io.NewSectionReader(f, from, 32<<10))
		f.Close()
		for line := range strings.Lines(string(b)) {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if m := logrusMsg.FindStringSubmatch(line); m != nil {
				msg := m[2]
				if t, err := strconv.Unquote(msg); err == nil {
					msg = t
				}
				if m[1] == "fatal" || m[1] == "error" {
					bad = msg
				}
				line = msg
			}
			last = line
		}
		if last != "" {
			break
		}
	}
	return cmp.Or(bad, last)
}
