package sshm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/remotesh"
)

func TestSSHArgsPlain(t *testing.T) {
	c := Connect{Host: "web", Command: []string{"ls", "-la", "a b"},
		Options: []Option{{Keyword: "IdentityFile", Args: []string{"/k/with space.pub"}}, {Keyword: "IdentitiesOnly", Args: []string{"yes"}}}}
	got, err := c.SSHArgs()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-o", `IdentityFile "/k/with space.pub"`, "-o", "IdentitiesOnly yes", "--", "web", "ls", "-la", "a b"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	for _, bad := range []string{"", "-oProxyCommand=x", "a b", "a\nb"} {
		if _, err := (Connect{Host: bad}).SSHArgs(); err == nil {
			t.Errorf("host %q accepted", bad)
		}
	}
	if _, err := (Connect{Host: "web", Options: []Option{{Keyword: "Host", Args: []string{"x"}}}}).SSHArgs(); err == nil {
		t.Error("a Host option accepted")
	}
}

// script returns the login script SSHArgs sends, decoded.
func script(t *testing.T, args []string) string {
	t.Helper()
	digits, ok := strings.CutPrefix(args[len(args)-1], remotesh.Bootstrap+" ")
	if !ok {
		t.Fatalf("last argument is not a remotesh command: %.60q", args[len(args)-1])
	}
	s, err := remotesh.Decode(digits)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSSHArgsWithLogin(t *testing.T) {
	c := Connect{Host: "web", Login: Login{Run: []string{"cd /srv"}}}
	args, err := c.SSHArgs()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(args[:3], []string{"-t", "--", "web"}) || len(args) != 4 {
		t.Errorf("interactive: %q", args)
	}
	if s := script(t, args); !strings.Contains(s, "cd /srv\n") || !strings.HasSuffix(s, `exec "${SHELL:-/bin/sh}" -l`+"\n") {
		t.Errorf("script %q", s)
	}
	c.Command = []string{"uptime"}
	args, _ = c.SSHArgs()
	if slices.Contains(args, "-t") {
		t.Errorf("-t with a command: %q", args)
	}
}

// runLogin runs the remote command for c the way sshd does (sh -c), with a
// fake login shell and a fake docker on PATH that print what they get.
func runLogin(t *testing.T, shell string, c Connect) string {
	t.Helper()
	args, err := c.SSHArgs()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	fake := "#!/bin/sh\nprintf '%s:' \"$(basename \"$0\")\"; printf ' [%s]' \"$@\"; printf ' FOO=%s PWD=%s\\n' \"$FOO\" \"$PWD\"\n"
	for _, n := range []string{"docker", "myshell"} {
		os.WriteFile(filepath.Join(bin, n), []byte(fake), 0o755)
	}
	cmd := exec.Command(shell, "-c", args[len(args)-1])
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=" + bin + ":" + os.Getenv("PATH"), "SHELL=" + filepath.Join(bin, "myshell")}
	cmd.Dir = "/"
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s: %v: %s", shell, err, out.String())
	}
	return out.String()
}

func TestLoginScriptRuns(t *testing.T) {
	tmp := t.TempDir()
	login := Login{
		Env: []EnvVar{{Name: "FOO", Value: `it's "quoted" $HOME !x`}},
		Run: []string{"cd " + ShellQuote(tmp), "false", "echo ran snippet"},
	}
	for _, sh := range []string{"sh", "dash", "bash", "zsh", "csh", "tcsh", "fish"} {
		path, err := exec.LookPath(sh)
		if err != nil {
			continue
		}
		t.Run(sh, func(t *testing.T) {
			// Interactive: snippets, then the login shell with the variables
			// and the directory the snippets left.
			out := runLogin(t, path, Connect{Host: "h", Login: login})
			want := "ran snippet\nmyshell: [-l] FOO=" + login.Env[0].Value + " PWD=" + tmp + "\n"
			if out != want {
				t.Errorf("interactive:\ngot  %q\nwant %q", out, want)
			}
			// A command: run by the login shell with -c, joined as ssh does.
			out = runLogin(t, path, Connect{Host: "h", Login: login, Command: []string{"echo", "a b"}})
			if !strings.HasSuffix(out, "myshell: [-c] [echo a b] FOO="+login.Env[0].Value+" PWD="+tmp+"\n") {
				t.Errorf("command: %q", out)
			}
			// A container: docker exec with the variables passed in.
			out = runLogin(t, path, Connect{Host: "h", Login: login, Container: "app-1"})
			if !strings.HasSuffix(out, "docker: [exec] [-e] [FOO] [-it] [app-1] [sh] [-c] [if command -v bash >/dev/null 2>&1; then exec bash -l; fi; exec sh -l] FOO="+login.Env[0].Value+" PWD="+tmp+"\n") {
				t.Errorf("container: %q", out)
			}
			out = runLogin(t, path, Connect{Host: "h", Container: "app-1", Command: []string{"ps", "aux"}})
			if out != "docker: [exec] [-i] [app-1] [sh] [-c] [ps aux] FOO= PWD=/\n" {
				t.Errorf("container command: %q", out)
			}
		})
	}
}

func TestLoginValidation(t *testing.T) {
	for _, l := range []Login{
		{Env: []EnvVar{{Name: "1X", Value: "v"}}},
		{Env: []EnvVar{{Name: "A-B", Value: "v"}}},
		{Env: []EnvVar{{Name: "X", Value: "a\x00b"}}},
		{Run: []string{"  "}},
		{Run: []string{"a\x00"}},
	} {
		if _, err := (Connect{Host: "h", Login: l}).SSHArgs(); err == nil {
			t.Errorf("accepted %+v", l)
		}
	}
	for _, c := range []string{"a b", "-x", "a;b", "$(id)", "a'b"} {
		if _, err := (Connect{Host: "h", Container: c}).SSHArgs(); err == nil {
			t.Errorf("container %q accepted", c)
		}
	}
	if _, err := (Connect{Host: "h", Login: Login{Run: []string{strings.Repeat("x", MaxLoginScript)}}}).SSHArgs(); err == nil {
		t.Error("oversized login accepted")
	}
}

func TestLoginMerge(t *testing.T) {
	g := Login{Env: []EnvVar{{"A", "g"}, {"B", "g"}}, Run: []string{"g1"}}
	h := Login{Env: []EnvVar{{"B", "h"}, {"C", "h"}}, Run: []string{"h1"}}
	m := g.Merge(h)
	if !slices.Equal(m.Run, []string{"g1", "h1"}) || !slices.Equal(m.Env, []EnvVar{{"A", "g"}, {"B", "h"}, {"C", "h"}}) {
		t.Errorf("merge: %+v", m)
	}
	if len(g.Env) != 2 || g.Env[1].Value != "g" {
		t.Error("Merge changed its receiver")
	}
}

func TestKeepAlive(t *testing.T) {
	f, err := Parse("cfg", []byte("Host web\n    HostName 10.0.0.1\n    ServerAliveInterval 15\n\nHost db\n    User x\n"))
	if err != nil {
		t.Fatal(err)
	}
	on, err := f.SetKeepAlive("web", true)
	if err != nil {
		t.Fatal(err)
	}
	if !on.KeepAlive("web") || on.KeepAlive("db") {
		t.Errorf("KeepAlive after on: web %v db %v\n%s", on.KeepAlive("web"), on.KeepAlive("db"), on.Bytes())
	}
	if want := "Host web\n    HostName 10.0.0.1\n    ServerAliveInterval 60\n    ServerAliveCountMax 3\n\nHost db\n    User x\n"; string(on.Bytes()) != want {
		t.Errorf("on:\n%s\nwant:\n%s", on.Bytes(), want)
	}
	off, err := on.SetKeepAlive("web", false)
	if err != nil {
		t.Fatal(err)
	}
	if want := "Host web\n    HostName 10.0.0.1\n\nHost db\n    User x\n"; string(off.Bytes()) != want {
		t.Errorf("off:\n%s", off.Bytes())
	}
	if _, err := f.SetKeepAlive("nope", true); !errors.Is(err, ErrNoHost) {
		t.Errorf("missing host: %v", err)
	}
}

func TestIdentityOptions(t *testing.T) {
	opts, err := IdentityOptions("/h/100%/k.pub", "/ws dir/agent.sock")
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, o := range opts {
		lines = append(lines, o.String())
	}
	want := []string{"IdentityFile /h/100%%/k.pub", "IdentitiesOnly yes", `IdentityAgent "/ws dir/agent.sock"`}
	if !slices.Equal(lines, want) {
		t.Errorf("got %q, want %q", lines, want)
	}
	if opts, _ := IdentityOptions("/k.pub", ""); len(opts) != 2 {
		t.Errorf("without an agent: %v", opts)
	}
	for _, bad := range []string{"/a/${HOME}/k", "/a\nb"} {
		if _, err := IdentityOptions(bad, ""); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestTerminals(t *testing.T) {
	if tt, err := ParseTerminal(""); err != nil || tt != TerminalApp {
		t.Errorf("default: %v %v", tt, err)
	}
	if tt, err := ParseTerminal("iTerm2"); err != nil || tt != ITerm2 {
		t.Errorf("iTerm2: %v %v", tt, err)
	}
	if _, err := ParseTerminal("kitty"); err == nil {
		t.Error("kitty accepted")
	}

	argv := []string{"/Applications/My Apps/ferrybox", "ssh", "-workspace", "/w/it's here", "--", "web"}
	home := t.TempDir()
	line, _ := CommandLine(argv)
	want := `'/Applications/My Apps/ferrybox' ssh -workspace '/w/it'\''s here' -- web`
	if line != want {
		t.Errorf("CommandLine = %s\nwant %s", line, want)
	}
	for _, bad := range [][]string{{"-x"}, {"a", "b!c"}, {"a", "b\nc"}, {"a", `b\\c`}, {"a", `it\'s`}, nil} {
		if _, err := CommandLine(bad); err == nil {
			t.Errorf("CommandLine(%q) accepted", bad)
		}
	}

	l, err := OpenIn(TerminalApp, argv, home, "web")
	if err != nil {
		t.Fatal(err)
	}
	// The command goes to osascript as an argument, never into the script.
	if l.Argv[0] != "osascript" || l.Argv[len(l.Argv)-1] != line || l.File != "" {
		t.Errorf("Terminal: %q", l.Argv)
	}
	for _, a := range l.Argv[1 : len(l.Argv)-1] {
		if strings.Contains(a, "ferrybox") || (a != "-e" && strings.Contains(a, "'")) {
			t.Errorf("Terminal: the command leaked into the AppleScript: %q", a)
		}
	}
	if !slices.Contains(l.Argv, "do script (item 1 of argv)") {
		t.Errorf("Terminal script: %q", l.Argv)
	}
	l, _ = OpenIn(ITerm2, argv, home, "web")
	if l.Argv[len(l.Argv)-1] != line || !slices.Contains(l.Argv, `tell application "iTerm"`) || !slices.Contains(l.Argv, "tell current session of w to write text (item 1 of argv)") {
		t.Errorf("iTerm2: %q", l.Argv)
	}
	l, _ = OpenIn(Ghostty, argv, home, "web")
	gpath := filepath.Join(home, ".ssh", ns.Name(), "launch", "ghostty-web.sh")
	if !slices.Equal(l.Argv, []string{"open", "-na", "Ghostty", "--args", "--wait-after-command=true", "-e", "/bin/sh", gpath}) ||
		l.File != gpath || string(l.Data) != "# ferrybox: run by Ghostty\nexec "+want+"\n" {
		t.Errorf("Ghostty: %q %s %q", l.Argv, l.File, l.Data)
	}
	if _, err := OpenIn(Ghostty, argv, "/Users/a b", "web"); err == nil {
		t.Error("Ghostty with a space in the script path accepted")
	}
	l, _ = OpenIn(Warp, argv, home, "../we b")
	if l.File != filepath.Join(home, ".warp", "launch_configurations", ns.Name()+"-_we_b.yaml") ||
		!slices.Equal(l.Argv, []string{"open", "warp://launch/" + ns.Name() + "-_we_b.yaml"}) {
		t.Errorf("Warp: %q %s", l.Argv, l.File)
	}
	var execLine string
	for _, ln := range strings.Split(string(l.Data), "\n") {
		if v, ok := strings.CutPrefix(ln, "            - exec: "); ok {
			if err := json.Unmarshal([]byte(v), &execLine); err != nil {
				t.Fatal(err)
			}
		}
	}
	if execLine != line {
		t.Errorf("Warp exec %q, want %q\n%s", execLine, line, l.Data)
	}
	if err := WriteLaunchFile(l); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(l.File); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("launch file: %v %v", st, err)
	}
	if l, err := OpenIn(PrintOnly, argv, home, "web"); err != nil || len(l.Argv) != 0 {
		t.Errorf("print: %v %v", l, err)
	}
}

// The line typed into a terminal reads back as the same words in the
// shells a user may have.
func TestCommandLineReadsBack(t *testing.T) {
	words := []string{"f", "plain", "a b", "it's", `"dq" $HOME`, "`id`", "*", "~", "%"}
	line, err := CommandLine(words)
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range []string{"sh", "bash", "zsh", "fish"} {
		path, err := exec.LookPath(sh)
		if err != nil {
			continue
		}
		def := `f() { printf '[%s]' "$@"; }; `
		if sh == "fish" {
			def = `function f; printf '[%s]' $argv; end; `
		}
		out, err := exec.Command(path, "-c", def+line).CombinedOutput()
		want := "[plain][a b][it's][\"dq\" $HOME][`id`][*][~][%]"
		if err != nil || string(out) != want {
			t.Errorf("%s: %q %v, want %q", sh, out, err, want)
		}
	}
}

func openLoginDB(t *testing.T) (*MetaStore, *LoginStore) {
	t.Helper()
	r := db.NewRegistry()
	RegisterMigrations(r)
	RegisterLoginMigrations(r)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "m.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return NewMetaStore(d.DB), NewLoginStore(d.DB)
}

func TestLoginStore(t *testing.T) {
	ctx := context.Background()
	meta, s := openLoginDB(t)
	if l, err := s.For(ctx, "web", ""); err != nil || !l.Empty() {
		t.Errorf("nothing yet: %+v %v", l, err)
	}
	if err := s.SetGroup(ctx, "prod", Login{Run: []string{"g"}}); !errors.Is(err, ErrNoGroup) {
		t.Errorf("missing group: %v", err)
	}
	if err := meta.Put(ctx, Meta{Name: "web", Group: "prod"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetGroup(ctx, "prod", Login{Run: []string{"g"}, Env: []EnvVar{{"A", "g"}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHost(ctx, "web", Login{Run: []string{"h"}, Env: []EnvVar{{"A", "h"}}}); err != nil {
		t.Fatal(err)
	}
	l, err := s.For(ctx, "web", "prod")
	if err != nil || !slices.Equal(l.Run, []string{"g", "h"}) || l.Env[0].Value != "h" {
		t.Errorf("For: %+v %v", l, err)
	}
	// The group's login follows a rename, and goes with the group.
	if err := meta.RenameGroup(ctx, "prod", "live"); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.Group(ctx, "live"); !slices.Equal(l.Run, []string{"g"}) {
		t.Errorf("after rename: %+v", l)
	}
	if err := meta.RemoveGroup(ctx, "live"); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.Group(ctx, "live"); !l.Empty() {
		t.Errorf("after removing the group: %+v", l)
	}
	// Empty deletes; DeleteHost forgets.
	if err := s.SetHost(ctx, "web", Login{}); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.Host(ctx, "web"); !l.Empty() {
		t.Errorf("after empty: %+v", l)
	}
	s.SetHost(ctx, "web", Login{Run: []string{"x"}})
	if err := s.DeleteHost(ctx, "web"); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.Host(ctx, "web"); !l.Empty() {
		t.Errorf("after DeleteHost: %+v", l)
	}
	if err := s.SetHost(ctx, "web", Login{Env: []EnvVar{{"1", "x"}}}); err == nil {
		t.Error("bad env stored")
	}
}

// TTY gives a command a terminal: -t before the host.
func TestConnectTTY(t *testing.T) {
	args, err := Connect{Host: "web", Command: []string{"docker exec -it 'c' 'sh'"}, TTY: true}.SSHArgs()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"-t", "--", "web", "docker exec -it 'c' 'sh'"}; !slices.Equal(args, want) {
		t.Errorf("args = %q, want %q", args, want)
	}
	if args, _ := (Connect{Host: "web", TTY: true}).SSHArgs(); slices.Contains(args, "-t") {
		t.Errorf("a login shell got -t twice or at all: %q", args)
	}
}
