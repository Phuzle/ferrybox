package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/remotesh"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// sshEnv is keysEnv plus fakes for exec and the terminal launcher: nothing
// is run or opened. It returns the last exec'd argv and launch argv.
func sshEnv(t *testing.T) (home, ws string, execd, launched *[]string) {
	t.Helper()
	home, _ = keysEnv(t)
	ws = filepath.Join(home, "ws")
	os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	execd, launched = new([]string), new([]string)
	oldExec, oldLaunch, oldExe := sshExec, sshLaunch, sshExecutable
	sshExec = func(path string, argv, env []string) error { *execd = argv; return nil }
	sshLaunch = func(argv []string) error { *launched = argv; return nil }
	sshExecutable = func() (string, error) { return "/opt/fb/ferrybox", nil }
	t.Cleanup(func() { sshExec, sshLaunch, sshExecutable = oldExec, oldLaunch, oldExe })
	return home, ws, execd, launched
}

// loginScript decodes the remotesh script at the end of argv ("" if none).
func loginScript(t *testing.T, argv []string) string {
	t.Helper()
	if len(argv) == 0 {
		return ""
	}
	digits, ok := strings.CutPrefix(argv[len(argv)-1], remotesh.Bootstrap+" ")
	if !ok {
		return ""
	}
	s, err := remotesh.Decode(digits)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSSHPlain(t *testing.T) {
	_, _, execd, _ := sshEnv(t)
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"web"}, []string{"ssh", "--", "web"}},
		{[]string{"web", "--", "ls", "-la"}, []string{"ssh", "--", "web", "ls", "-la"}},
		{[]string{"web", "uptime"}, []string{"ssh", "--", "web", "uptime"}},
		{[]string{"--", "me@10.0.0.1"}, []string{"ssh", "--", "me@10.0.0.1"}},
		{[]string{"-keepalive", "web"}, []string{"ssh", "-o", "ServerAliveInterval 60", "-o", "ServerAliveCountMax 3", "--", "web"}},
	} {
		*execd = nil
		if code, _, errOut := runCLI(append([]string{"ssh"}, tc.args...)...); code != exitOK || !slices.Equal(*execd, tc.want) {
			t.Errorf("ssh %q: exit %d %s\ngot  %q\nwant %q", tc.args, code, errOut, *execd, tc.want)
		}
	}
	if code, _, _ := runCLI("ssh"); code != exitUsage {
		t.Errorf("no host: %d", code)
	}
	*execd = nil
	if code, _, _ := runCLI("ssh", "--", "-oProxyCommand=x"); code != exitError || *execd != nil {
		t.Errorf("host starting with -: %d %q", code, *execd)
	}
	*execd = nil
	code, out, _ := runCLI("ssh", "-print", "-keepalive", "web")
	if code != exitOK || *execd != nil || out != "ssh -o 'ServerAliveInterval 60' -o 'ServerAliveCountMax 3' -- web\n" {
		t.Errorf("-print: %d %q %q", code, out, *execd)
	}
}

func TestSSHKeyByName(t *testing.T) {
	home, ws, execd, _ := sshEnv(t)
	mustRun(t, "keys", "new", "-C", "me@test", "laptop")
	pubLine := strings.TrimSpace(mustRun(t, "keys", "pub", "laptop"))

	code, _, errOut := runCLI("ssh", "-key", "laptop", "web")
	if code != exitOK {
		t.Fatalf("ssh -key: %d %s", code, errOut)
	}
	pub := filepath.Join(home, ".ssh", "ferrybox", "keys", "laptop.pub")
	want := []string{"ssh", "-o", "IdentityFile " + pub, "-o", "IdentitiesOnly yes", "-o", "IdentityAgent " + filepath.Join(ws, "agent.sock"), "--", "web"}
	if !slices.Equal(*execd, want) {
		t.Errorf("got  %q\nwant %q", *execd, want)
	}
	if got := readFile(t, pub); got != pubLine+"\n" {
		t.Errorf("%s = %q, want the public key", pub, got)
	}
	for _, d := range []string{filepath.Dir(pub), filepath.Dir(filepath.Dir(pub))} {
		if st, _ := os.Stat(d); st.Mode().Perm() != 0o700 {
			t.Errorf("%s mode %v", d, st.Mode().Perm())
		}
	}
	if !strings.Contains(errOut, "agent is not running") {
		t.Errorf("no warning about the agent: %q", errOut)
	}
	if code, _, errOut := runCLI("ssh", "-key", "nope", "web"); code != exitError || !strings.Contains(errOut, "nope") {
		t.Errorf("unknown key: %d %q", code, errOut)
	}
}

func TestSSHContainerAndLogin(t *testing.T) {
	home, _, execd, _ := sshEnv(t)
	mustRun(t, "hosts", "add", "web", "-hostname", "10.0.0.1", "-group", "prod", "-container", "app")
	mustRun(t, "hosts", "login", "-group", "prod", "-env", "STAGE=prod", "-run", "cd /srv")
	out := mustRun(t, "hosts", "login", "web", "-env", "STAGE=web", "-run", "echo hi")
	if !strings.Contains(out, "Group prod (first):") || !strings.Contains(out, "STAGE=web") {
		t.Errorf("hosts login output:\n%s", out)
	}

	mustRun(t, "ssh", "web")
	if !slices.Equal((*execd)[:4], []string{"ssh", "-t", "--", "web"}) {
		t.Errorf("argv %q", *execd)
	}
	s := loginScript(t, *execd)
	for _, want := range []string{"export STAGE=web\n", "cd /srv\necho hi\n", "exec docker exec -e STAGE -it app sh -c "} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "STAGE=prod") {
		t.Errorf("the host's variable should win:\n%s", s)
	}
	mustRun(t, "ssh", "-plain", "web")
	if !slices.Equal(*execd, []string{"ssh", "--", "web"}) {
		t.Errorf("-plain: %q", *execd)
	}

	// hosts rm forgets the host's login, so a new host of that name starts clean.
	setStdin("y\n")
	mustRun(t, "hosts", "rm", "web")
	mustRun(t, "hosts", "add", "web", "-hostname", "10.0.0.2")
	if out := mustRun(t, "hosts", "login", "web"); strings.Contains(out, "echo hi") {
		t.Errorf("login survived hosts rm:\n%s", out)
	}
	_ = home
}

func TestSSHOpenInTerminal(t *testing.T) {
	home, ws, execd, launched := sshEnv(t)
	exe := "/opt/fb/ferrybox"

	// No config.json: macOS Terminal, and no config.json is made.
	mustRun(t, "ssh", "-open", "web", "--", "uptime")
	// $FERRYBOX_WORKSPACE (set by keysEnv) is passed on as -workspace.
	line := exe + " ssh -workspace " + ws + " -- web -- uptime"
	if (*launched)[0] != "osascript" || (*launched)[len(*launched)-1] != line || *execd != nil {
		t.Errorf("Terminal: %q (exec %q)", *launched, *execd)
	}
	if _, err := os.Stat(filepath.Join(ws, "config.json")); err == nil {
		t.Error("-open made a config.json")
	}

	// -in picks the app; flags are passed on.
	mustRun(t, "ssh", "-in", "ghostty", "-keepalive", "-workspace", ws, "web")
	want := []string{"open", "-na", "Ghostty", "--args", "--wait-after-command=true", "-e", exe, "ssh", "-workspace", ws, "-keepalive", "--", "web"}
	if !slices.Equal(*launched, want) {
		t.Errorf("Ghostty:\ngot  %q\nwant %q", *launched, want)
	}

	// The setting in config.json.
	os.MkdirAll(ws, 0o700)
	cfg := daemon.DefaultConfig()
	cfg.Terminal = "warp"
	writeConfig(t, ws, cfg)
	mustRun(t, "ssh", "-open", "web")
	if !slices.Equal(*launched, []string{"open", "warp://launch/ferrybox-web.yaml"}) {
		t.Errorf("Warp: %q", *launched)
	}
	if data := readFile(t, filepath.Join(home, ".warp", "launch_configurations", "ferrybox-web.yaml")); !strings.Contains(data, `exec: "`+exe+` ssh -workspace `+ws+` -- web"`) {
		t.Errorf("Warp launch file:\n%s", data)
	}

	*launched = nil
	t.Setenv(daemon.WorkspaceEnv, "")
	t.Setenv("HOME", home)
	if out := mustRun(t, "ssh", "-in", "print", "web"); out != exe+" ssh -- web\n" || *launched != nil {
		t.Errorf("print: %q %q", out, *launched)
	}
	if code, _, errOut := runCLI("ssh", "-in", "kitty", "web"); code != exitError || !strings.Contains(errOut, "kitty") {
		t.Errorf("kitty: %d %q", code, errOut)
	}
	cfg.Terminal = "kitty"
	writeConfig(t, ws, cfg)
	if code, _, errOut := runCLI("ssh", "-workspace", ws, "-open", "web"); code != exitError || !strings.Contains(errOut, "terminal") {
		t.Errorf("bad setting: %d %q", code, errOut)
	}
}

func writeConfig(t *testing.T, ws string, cfg daemon.Config) {
	t.Helper()
	data := `{"http_addr": "` + cfg.HTTPAddr + `", "push_addr": "` + cfg.PushAddr + `", "terminal": "` + cfg.Terminal + `"}`
	if err := os.WriteFile(filepath.Join(ws, "config.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The daemon's list of terminal settings and sshm's agree.
func TestTerminalSettingsAgree(t *testing.T) {
	var names []string
	for _, tt := range sshm.Terminals {
		names = append(names, string(tt))
	}
	if !slices.Equal(names, daemon.Terminals) {
		t.Errorf("sshm %q, daemon %q", names, daemon.Terminals)
	}
	if err := (daemon.Config{HTTPAddr: daemon.DefaultHTTPAddr, PushAddr: daemon.DefaultPushAddr, LogLevel: "info", Terminal: "kitty"}).Validate(); err == nil {
		t.Error("terminal kitty accepted")
	}
}

func TestHostsKeepAliveAndKey(t *testing.T) {
	home, ws, _, _ := sshEnv(t)
	p := sshm.Paths{Home: home}
	os.WriteFile(p.UserConfig(), []byte("Host theirs\n  HostName t.example\n"), 0o600)
	mustRun(t, "hosts", "add", "web", "-hostname", "10.0.0.1")
	mustRun(t, "hosts", "add", "db", "-hostname", "10.0.0.2")

	if out := mustRun(t, "hosts", "keepalive"); !strings.Contains(out, "web   off") || !strings.Contains(out, "db    off") {
		t.Errorf("keepalive list:\n%s", out)
	}
	mustRun(t, "hosts", "keepalive", "on")
	cfg := readFile(t, p.FerryboxConfig())
	if strings.Count(cfg, "ServerAliveInterval 60") != 2 || strings.Count(cfg, "ServerAliveCountMax 3") != 2 {
		t.Errorf("keepalive on:\n%s", cfg)
	}
	mustRun(t, "hosts", "keepalive", "off", "db")
	if out := mustRun(t, "hosts", "keepalive"); !strings.Contains(out, "web   on") || !strings.Contains(out, "db    off") {
		t.Errorf("after off db:\n%s", out)
	}
	if code, _, errOut := runCLI("hosts", "keepalive", "on", "theirs"); code != exitError || !strings.Contains(errOut, "move") {
		t.Errorf("user's host: %d %q", code, errOut)
	}
	if code, _, _ := runCLI("hosts", "keepalive", "on", "nope"); code != exitError {
		t.Error("unknown host")
	}
	if code, _, _ := runCLI("hosts", "keepalive", "maybe"); code != exitUsage {
		t.Error("bad switch")
	}

	// -key on add and edit.
	mustRun(t, "keys", "new", "laptop")
	mustRun(t, "hosts", "add", "api", "-hostname", "10.0.0.3", "-key", "laptop")
	pub := filepath.Join(home, ".ssh", "ferrybox", "keys", "laptop.pub")
	opts := hostOptions(t, p, "api")
	for _, want := range []string{"IdentityFile " + pub, "IdentitiesOnly yes", "IdentityAgent " + filepath.Join(ws, "agent.sock")} {
		if !slices.Contains(opts, want) {
			t.Errorf("api lacks %q: %q", want, opts)
		}
	}
	mustRun(t, "hosts", "edit", "web", "-key", "laptop")
	if opts := hostOptions(t, p, "web"); !slices.Contains(opts, "IdentityFile "+pub) || !slices.Contains(opts, "IdentityAgent "+filepath.Join(ws, "agent.sock")) {
		t.Errorf("edit -key: %q", opts)
	}
	if code, _, errOut := runCLI("hosts", "add", "x", "-key", "laptop", "-i", "/k"); code != exitError || !strings.Contains(errOut, "not both") {
		t.Errorf("-key with -i: %d %q", code, errOut)
	}
	if code, _, _ := runCLI("hosts", "edit", "web", "-key", "laptop", "-agent=false"); code != exitError {
		t.Error("-key with -agent=false accepted")
	}

	// login errors.
	if code, _, _ := runCLI("hosts", "login", "web", "-env", "NOEQUALS"); code != exitError {
		t.Error("-env without =")
	}
	if code, _, _ := runCLI("hosts", "login", "-group", "nope", "-run", "x"); code != exitError {
		t.Error("login for a missing group")
	}
	if code, _, _ := runCLI("hosts", "login"); code != exitUsage {
		t.Error("login without a host")
	}
	mustRun(t, "hosts", "login", "web", "-run", "a")
	if out := mustRun(t, "hosts", "login", "web", "-clear"); !strings.Contains(out, "(nothing)") {
		t.Errorf("-clear:\n%s", out)
	}
}

func hostOptions(t *testing.T, p sshm.Paths, name string) []string {
	t.Helper()
	c, err := sshm.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	opts, err := c.Ferrybox.HostOptions(name)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, o := range opts {
		out = append(out, o.String())
	}
	return out
}
