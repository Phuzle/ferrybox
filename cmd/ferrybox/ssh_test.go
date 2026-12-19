package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/remotesh"
	"github.com/Phuzle/ferrybox/internal/sshm"
	"golang.org/x/crypto/ssh"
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
	pub := pubPath(home, pubLine)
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
	script := filepath.Join(home, ".ssh", ns.Name(), "launch", "ghostty-web.sh")
	want := []string{"open", "-na", "Ghostty", "--args", "--wait-after-command=true", "-e", "/bin/sh", script}
	if !slices.Equal(*launched, want) {
		t.Errorf("Ghostty:\ngot  %q\nwant %q", *launched, want)
	}
	if got, line := readFile(t, script), "exec "+sshm.ShellQuote(exe)+" ssh -workspace "+sshm.ShellQuote(ws)+" -keepalive -- web\n"; !strings.HasSuffix(got, line) {
		t.Errorf("Ghostty script %q, want it to end %q", got, line)
	}

	// The setting in config.json.
	os.MkdirAll(ws, 0o700)
	cfg := daemon.DefaultConfig()
	cfg.Terminal = "warp"
	writeConfig(t, ws, cfg)
	mustRun(t, "ssh", "-open", "web")
	if !slices.Equal(*launched, []string{"open", "warp://launch/" + ns.Name() + "-web.yaml"}) {
		t.Errorf("Warp: %q", *launched)
	}
	if data := readFile(t, filepath.Join(home, ".warp", "launch_configurations", ns.Name()+"-web.yaml")); !strings.Contains(data, `exec: "`+exe+` ssh -workspace `+ws+` -- web"`) {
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
	pub := pubPath(home, strings.TrimSpace(mustRun(t, "keys", "pub", "laptop")))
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

// pubPath is where IdentityFile writes the key in an authorized_keys line:
// ~/.ssh/ferrybox/pubkeys/<id>.pub.
func pubPath(home, line string) string {
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(pub.Marshal())
	return filepath.Join(home, ".ssh", ns.Name(), "pubkeys", hex.EncodeToString(sum[:6])+".pub")
}

// T-28: two workspaces with keys "Work" and "work" (one file on a
// case-insensitive disk under T-14's naming) each keep logging in with
// their own key.
func TestSSHKeyFilesPerKey(t *testing.T) {
	home, ws1, execd, _ := sshEnv(t)
	mustRun(t, "keys", "new", "work")
	line1 := strings.TrimSpace(mustRun(t, "keys", "pub", "work"))
	ws2 := filepath.Join(home, "ws2")
	mustRun(t, "keys", "-workspace", ws2, "new", "Work")
	line2 := strings.TrimSpace(mustRun(t, "keys", "-workspace", ws2, "pub", "Work"))

	mustRun(t, "ssh", "-workspace", ws1, "-key", "work", "web")
	first := slices.Clone(*execd)
	mustRun(t, "ssh", "-workspace", ws2, "-key", "Work", "web")
	mustRun(t, "ssh", "-workspace", ws1, "-key", "work", "web")
	if !slices.Equal(first, *execd) {
		t.Errorf("ws1's argv changed after ws2 used its key:\n%q\n%q", first, *execd)
	}
	for _, line := range []string{line1, line2} {
		if got := readFile(t, pubPath(home, line)); got != line+"\n" {
			t.Errorf("%s holds %q, want %q", pubPath(home, line), got, line)
		}
	}

	// A file that holds another key than its name says is never replaced.
	os.WriteFile(pubPath(home, line1), []byte(line2+"\n"), 0o600)
	if code, _, errOut := runCLI("ssh", "-workspace", ws1, "-key", "work", "web"); code != exitError || !strings.Contains(errOut, "different key") {
		t.Errorf("mismatched file: %d %q", code, errOut)
	}
	if got := readFile(t, pubPath(home, line1)); got != line2+"\n" {
		t.Errorf("mismatched file was replaced: %q", got)
	}
}

// T-28: hosts saved by T-14 with -key point at ~/.ssh/ferrybox/keys/<name>.pub;
// any hosts or ssh command moves them to pubkeys/<id>.pub, by the key of that
// name in this workspace, and says so (loudly if the old file held another key).
func TestMigrateLegacyKeyRefs(t *testing.T) {
	home, _, _, _ := sshEnv(t)
	p := sshm.Paths{Home: home}
	mustRun(t, "keys", "new", "work")
	mine := strings.TrimSpace(mustRun(t, "keys", "pub", "work"))
	g, _ := keys.Generate(nil, keys.Ed25519, 0, "", nil)
	other := keys.AuthorizedLine(g.Pub, "other workspace")
	g2, _ := keys.Generate(nil, keys.Ed25519, 0, "", nil)
	stranger := keys.AuthorizedLine(g2.Pub, "elsewhere")

	legacy := filepath.Join(home, ".ssh", ns.Name(), "keys")
	os.MkdirAll(legacy, 0o700)
	os.WriteFile(filepath.Join(legacy, "work.pub"), []byte(other+"\n"), 0o600) // overwritten by another workspace's "Work"
	os.WriteFile(filepath.Join(legacy, "gone.pub"), []byte(stranger+"\n"), 0o600)
	os.MkdirAll(filepath.Dir(p.FerryboxConfig()), 0o700)
	os.WriteFile(p.FerryboxConfig(), []byte("Host web\n    HostName 10.0.0.1\n    IdentityFile "+filepath.Join(legacy, "work.pub")+
		"\n    IdentitiesOnly yes\n\nHost db\n    IdentityFile ~/.ssh/id_ed25519\n    IdentityFile "+filepath.Join(legacy, "gone.pub")+"\n"), 0o600)

	code, _, errOut := runCLI("hosts", "ls")
	if code != exitOK {
		t.Fatalf("hosts ls: %d %s", code, errOut)
	}
	if !strings.Contains(errOut, "WARNING") || !strings.Contains(errOut, "moved the key files of db, web") {
		t.Errorf("stderr: %q", errOut)
	}
	cfg := readFile(t, p.FerryboxConfig())
	want := "Host web\n    HostName 10.0.0.1\n    IdentityFile " + pubPath(home, mine) + "\n    IdentitiesOnly yes\n\nHost db\n    IdentityFile ~/.ssh/id_ed25519\n    IdentityFile " + pubPath(home, stranger) + "\n"
	if cfg != want {
		t.Errorf("config:\n%s\nwant:\n%s", cfg, want)
	}
	if readFile(t, filepath.Join(legacy, "work.pub")) != other+"\n" {
		t.Error("the old file was changed")
	}
	// Done once: nothing more to say.
	if _, _, errOut := runCLI("hosts", "ls"); strings.Contains(errOut, "moved") {
		t.Errorf("migrated twice: %q", errOut)
	}
}
