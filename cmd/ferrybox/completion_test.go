package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/ns"
)

// completionScript runs `ferrybox completion <shell>` and writes the script
// to a temp file.
func completionScript(t *testing.T, shell string) (script, path string) {
	t.Helper()
	code, out, errOut := runCLI("completion", shell)
	if code != exitOK || errOut != "" {
		t.Fatalf("completion %s: code %d, stderr %q", shell, code, errOut)
	}
	path = filepath.Join(t.TempDir(), "ferrybox."+shell)
	if err := os.WriteFile(path, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	return out, path
}

func TestCompletionUsage(t *testing.T) {
	for _, args := range [][]string{{"completion"}, {"completion", "tcsh"}, {"completion", "bash", "zsh"}} {
		if code, out, errOut := runCLI(args...); code != exitUsage || out != "" || !strings.Contains(errOut, "bash|zsh|fish") {
			t.Errorf("%v: code %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
	if code, _, _ := runCLI("completion", "-h"); code != exitOK {
		t.Errorf("completion -h: code %d", code)
	}
}

// Every script names every command, subcommand and flag, and registers
// both ferrybox and fbx.
func TestCompletionScriptsCoverEverything(t *testing.T) {
	tree := completionTree()
	register := map[string][]string{
		"bash": {"complete -F _ferrybox ferrybox fbx"},
		"zsh":  {"#compdef ferrybox fbx\n", "compdef _ferrybox ferrybox fbx"},
		"fish": {"complete -c ferrybox -f -a '(__ferrybox_complete)'", "complete -c fbx -f -a '(__ferrybox_complete)'"},
	}
	for _, shell := range compShells {
		script, _ := completionScript(t, shell)
		for _, want := range register[shell] {
			if !strings.Contains(script, want) {
				t.Errorf("%s: no %q", shell, want)
			}
		}
		for _, n := range tree.nodes() {
			if !strings.Contains(script, "'"+n.path+"'") {
				t.Errorf("%s: no case for %q", shell, n.path)
			}
			for _, f := range n.flags {
				if !strings.Contains(script, "-"+f.name) {
					t.Errorf("%s: %s has no -%s", shell, n.path, f.name)
				}
			}
		}
	}
	// Spot checks on the tree itself.
	names := map[string]bool{}
	for _, n := range tree.nodes() {
		names[n.path] = true
	}
	for _, want := range []string{"ferrybox completion", "ferrybox keys new", "ferrybox hosts groups", "ferrybox aws db tunnel", "ferrybox apps keys"} {
		if !names[want] {
			t.Errorf("tree has no %q", want)
		}
	}
	if names["ferrybox "+completeCommand] {
		t.Errorf("the hidden %s is in the tree", completeCommand)
	}
}

// The scripts are the same for every namespace: a release script is made by
// a development build (the GoReleaser before hook).
func TestCompletionNamespaceFree(t *testing.T) {
	scripts := map[string]string{}
	for _, name := range []string{"ferrybox-t7", "ferrybox-t8"} {
		t.Setenv(ns.Env, name)
		for _, shell := range compShells {
			script, _ := completionScript(t, shell)
			if strings.Contains(script, name) {
				t.Errorf("%s script for namespace %s names it", shell, name)
			}
			if prev, ok := scripts[shell]; ok && prev != script {
				t.Errorf("%s script differs between namespaces", shell)
			}
			scripts[shell] = script
		}
	}
}

// Every flag set the CLI makes under a fixed name is a command in the tree,
// so a new subcommand cannot be left out of completion; and every name in
// the hand-written tables is a command too.
func TestCompletionCoversFlagSets(t *testing.T) {
	names := map[string]bool{}
	for _, n := range completionTree().nodes() {
		names[strings.TrimPrefix(strings.TrimPrefix(n.path, "ferrybox"), " ")] = true
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`newFlagSet\("([^"]+)"[,)]`)
	seen := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			seen++
			if !names[m[1]] {
				t.Errorf("%s: flag set %q is not a command in the completion tree (add it to a table or compSubs)", f, m[1])
			}
		}
	}
	if seen < 50 {
		t.Errorf("found only %d flag sets; is the pattern still right?", seen)
	}
	for k := range compArgs {
		if !names[k] {
			t.Errorf("compArgs: %q is not a command", k)
		}
	}
	for k := range compSubs {
		if !names[k] {
			t.Errorf("compSubs: %q is not a command", k)
		}
	}
	for k := range compFlagPaths {
		i := strings.LastIndex(k, " -")
		if !names[k[:i]] {
			t.Errorf("compFlagPaths: %q is not a command", k[:i])
		}
	}
}

func TestCompletionSyntax(t *testing.T) {
	check := map[string][]string{"bash": {"-n"}, "zsh": {"-n"}, "fish": {"--no-execute"}}
	for _, shell := range compShells {
		t.Run(shell, func(t *testing.T) {
			bin, err := exec.LookPath(shell)
			if err != nil {
				t.Skipf("%s is not installed", shell)
			}
			_, path := completionScript(t, shell)
			if out, err := exec.Command(bin, append(check[shell], path)...).CombinedOutput(); err != nil {
				t.Errorf("%s %v: %v\n%s", shell, check[shell], err, out)
			}
		})
	}
}

// fakeCompleter is a program that answers `__complete <kind>` the way
// ferrybox does, so the script tests never run a real ferrybox.
func fakeCompleter(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fakefb")
	script := "#!/bin/sh\n[ \"$1\" = __complete ] || exit 2\ncase \"$2\" in\n" +
		"hosts) printf 'prod\\nstaging\\n' ;;\n" +
		"keys) printf 'deploy\\ted25519\\nci\\trsa\\n' ;;\n" +
		"forwards) printf '3\\tprod -L 5432:localhost:5432\\n' ;;\n" +
		"esac\n"
	if err := os.WriteFile(p, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

// The bash script, run in bash (3.2 on macOS, 5 on Linux), as bash runs it
// for a <tab>: COMP_WORDS and COMP_CWORD set, then _ferrybox.
func TestCompletionBash(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	_, path := completionScript(t, "bash")
	fake := fakeCompleter(t)
	for _, tc := range []struct {
		words []string // the last is the word being completed
		want  string
	}{
		{[]string{"ferrybox", "ke"}, "keys"},
		{[]string{"fbx", "kno"}, "knownhosts"},
		{[]string{"ferrybox", "keys", "n"}, "new"},
		{[]string{"ferrybox", "keys", "-workspace", "/tmp", "sh"}, "show"},
		{[]string{"ferrybox", "keys", "--workspace", "/tmp", "sh"}, "show"},
		{[]string{"ferrybox", "keys", "new", "-t", "ed"}, "ed25519 ed25519-sk"},
		{[]string{"ferrybox", "hosts", "rm", "-"}, "-h -y"},
		{[]string{"ferrybox", "completion", "z"}, "zsh"},
		{[]string{"ferrybox", "aws", "db", "t"}, "token tunnel tunnels"},
		{[]string{"ferrybox", "apps", "keys", "r"}, "rm rotate"},
		{[]string{"FAKE", "ssh", ""}, "prod staging"},
		{[]string{"FAKE", "ssh", "-key", ""}, "ci deploy"},
		{[]string{"FAKE", "ssh", "prod", ""}, ""},
		{[]string{"FAKE", "ssh", "prod", "--", ""}, ""},
		{[]string{"FAKE", "keys", "install", "d"}, "deploy"},
		{[]string{"FAKE", "keys", "install", "deploy", "st"}, "staging"},
		{[]string{"FAKE", "keys", "rm", "deploy", ""}, "ci deploy"},
		{[]string{"FAKE", "hosts", "keepalive", "o"}, "off on"},
		{[]string{"FAKE", "hosts", "keepalive", "on", "p"}, "prod"},
		{[]string{"FAKE", "forwards", "off", ""}, "3"},
		{[]string{"FAKE", "hosts", "add", "-jump", ""}, "prod staging"},
		{[]string{"FAKE", "drop", "-to", "x", "pr"}, "prod"},
	} {
		words := make([]string, len(tc.words))
		for i, w := range tc.words {
			words[i] = strings.ReplaceAll(w, "FAKE", fake)
		}
		prog := `source "$1"; shift; COMP_WORDS=("$@"); COMP_CWORD=$(($# - 1)); _ferrybox
printf '%s\n' "${COMPREPLY[@]}" | sort | tr '\n' ' '`
		out, err := exec.Command(bash, append([]string{"--norc", "--noprofile", "-c", prog, "bash", path}, words...)...).CombinedOutput()
		if got := strings.TrimSpace(string(out)); err != nil || got != tc.want {
			t.Errorf("%q: got %q (err %v), want %q", tc.words, got, err, tc.want)
		}
	}
}

// The zsh and fish walks, which decide what to complete; the rest is zsh's
// and fish's own completion functions, which only run in an interactive shell.
func TestCompletionWalk(t *testing.T) {
	cases := []struct {
		words []string // the words before the one being completed
		want  string   // path|positional args|value kind|argument kind
	}{
		{[]string{"ferrybox"}, "ferrybox|0||"},
		{[]string{"fbx", "keys", "new"}, "ferrybox keys new|0||"},
		{[]string{"ferrybox", "keys", "new", "-t"}, "ferrybox keys new|0|=ed25519,rsa,ecdsa,ed25519-sk,ecdsa-sk|"},
		{[]string{"ferrybox", "keys", "-workspace", "/x", "install"}, "ferrybox keys install|0||keys"},
		{[]string{"ferrybox", "keys", "install", "deploy"}, "ferrybox keys install|1||hosts"},
		{[]string{"ferrybox", "keys", "install", "deploy", "prod"}, "ferrybox keys install|2||"},
		{[]string{"ferrybox", "hosts", "rm", "a", "-y", "b"}, "ferrybox hosts rm|2||hosts"},
		{[]string{"ferrybox", "ssh", "--key", "k", "-plain"}, "ferrybox ssh|0||hosts"},
		{[]string{"ferrybox", "ssh", "-workspace=/x"}, "ferrybox ssh|0||hosts"},
		{[]string{"ferrybox", "aws", "db", "tunnel"}, "ferrybox aws db tunnel|0||profiles"},
		{[]string{"ferrybox", "hosts", "show", "ls"}, "ferrybox hosts show|1||"},
	}
	shells := map[string]struct {
		args []string
		prog string
	}{
		"zsh":  {[]string{"-f", "-c"}, `source "$1"; shift; _ferrybox_walk "$@"; print -r -- "$_fb_path|$_fb_pos|$_fb_valkind|$_fb_argkind"`},
		"fish": {[]string{"--no-config", "-c"}, `source $argv[1]; set -e argv[1]; __ferrybox_walk $argv; echo "$__fb_path|$__fb_pos|$__fb_valkind|$__fb_argkind"`},
	}
	for _, shell := range []string{"zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			bin, err := exec.LookPath(shell)
			if err != nil {
				t.Skipf("%s is not installed", shell)
			}
			_, path := completionScript(t, shell)
			sh := shells[shell]
			for _, tc := range cases {
				args := append(append(append([]string{}, sh.args...), sh.prog), shell, path)
				if shell == "fish" {
					args = append(append([]string{}, sh.args...), sh.prog, path) // fish's -c has no $0
				}
				out, err := exec.Command(bin, append(args, tc.words...)...).CombinedOutput()
				if got := strings.TrimSpace(string(out)); err != nil || got != tc.want {
					t.Errorf("%q: got %q (err %v), want %q", tc.words, got, err, tc.want)
				}
			}
			// After "--" (ssh's remote command) nothing is completed.
			if shell == "zsh" {
				out, err := exec.Command(bin, "-f", "-c", `source "$1"; shift; _ferrybox_walk "$@" && echo walked || echo stopped`, "zsh", path, "ferrybox", "ssh", "prod", "--").CombinedOutput()
				if strings.TrimSpace(string(out)) != "stopped" {
					t.Errorf("after --: %q (err %v)", out, err)
				}
			}
		})
	}
}

// writeCommands lines up every summary, however long a command name is
// (snapshots and knownhosts are longer than the old fixed column).
func TestHelpColumns(t *testing.T) {
	check := func(t *testing.T, help string, cmds []command) {
		t.Helper()
		col := -1
		for _, c := range cmds {
			var line string
			for _, l := range strings.Split(help, "\n") {
				if strings.HasPrefix(l, "  "+c.name+" ") && strings.HasSuffix(l, c.summary) {
					line = l
				}
			}
			if line == "" {
				t.Errorf("no help line for %q in\n%s", c.name, help)
				continue
			}
			at := len(line) - len(c.summary)
			if col == -1 {
				col = at
			} else if at != col {
				t.Errorf("%q: summary starts at column %d, others at %d:\n%s", c.name, at, col, help)
			}
			if strings.TrimRight(line[:at], " ") != "  "+c.name || !strings.HasSuffix(line[:at], "  ") {
				t.Errorf("%q: want the name, then at least two spaces: %q", c.name, line)
			}
		}
	}
	t.Run("ferrybox", func(t *testing.T) {
		_, out, _ := runCLI("-h")
		check(t, out, commands)
	})
	for name, cmds := range compGroups() {
		t.Run(name, func(t *testing.T) {
			_, out, errOut := runCLI(name, "-h")
			check(t, out+errOut, cmds)
		})
	}
}

func TestCompleteHelperQuiet(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(daemon.WorkspaceEnv, filepath.Join(t.TempDir(), "missing"))
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "missing"))
	for kind := range completeKinds {
		if kind == "plugins" {
			continue // in the binary, so always there
		}
		code, out, errOut := runCLI(completeCommand, kind)
		if code != exitOK || out != "" || errOut != "" {
			t.Errorf("%s with nothing set up: code %d, stdout %q, stderr %q", kind, code, out, errOut)
		}
	}
	// Nothing was created.
	if _, err := os.Stat(os.Getenv(daemon.WorkspaceEnv)); !os.IsNotExist(err) {
		t.Errorf("the workspace was created: %v", err)
	}
	// A broken file is no louder.
	ws := t.TempDir()
	t.Setenv(daemon.WorkspaceEnv, ws)
	if err := os.WriteFile(filepath.Join(ws, db.FileName), []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"keys", "apps", "tenants", "forwards", "groups"} {
		if code, out, errOut := runCLI(completeCommand, kind); code != exitOK || out != "" || errOut != "" {
			t.Errorf("%s with a broken database: code %d, stdout %q, stderr %q", kind, code, out, errOut)
		}
	}
	for _, args := range [][]string{{completeCommand}, {completeCommand, "nope"}, {completeCommand, "hosts", "keys"}} {
		if code, out, _ := runCLI(args...); code != exitUsage || out != "" {
			t.Errorf("%v: code %d, stdout %q", args, code, out)
		}
	}
}

func TestCompleteHelper(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	sshConfig := "Host prod\n  HostName 192.0.2.1\nHost *.internal\n  User x\nHost staging web\n  HostName 192.0.2.2\n"
	if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte(sshConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	awsDir := t.TempDir()
	awsConfig := "[default]\nregion = eu-west-1\n[profile dev]\nsso_session = corp\nsso_account_id = 1\nsso_role_name = r\n" +
		"[sso-session corp]\nsso_start_url = https://corp.example/start\nsso_region = eu-west-1\n"
	if err := os.WriteFile(filepath.Join(awsDir, "config"), []byte(awsConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(awsDir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(awsDir, "credentials"))

	ws := t.TempDir()
	t.Setenv(daemon.WorkspaceEnv, ws)
	ctx := context.Background()
	d, err := db.Open(ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO keys (id, name, type, bits, fingerprint, public_key, created_at, location) VALUES
			('k1', 'deploy', 'ed25519', 256, 'SHA256:a', 'ssh-ed25519 AAAA', '2026-01-01T00:00:00Z', 'store'),
			('k2', 'ci', 'rsa', 3072, 'SHA256:b', 'ssh-rsa AAAA', '2026-01-01T00:00:00Z', 'store')`,
		`INSERT INTO sync_tenants (name, created_at, disabled) VALUES ('myapp', '2026-01-01T00:00:00Z', 0), ('old', '2026-01-01T00:00:00Z', 1)`,
		`INSERT INTO ssh_forwards (host, kind, bind_port, target_host, target_port, created_at) VALUES ('prod', 'L', 5432, 'localhost', 5432, '2026-01-01T00:00:00Z')`,
		`INSERT INTO ssh_groups (name, created_at) VALUES ('web', '2026-01-01T00:00:00Z')`,
		`INSERT INTO docker_series (name, seen) VALUES ('', unixepoch() / 3600), ('shop-db', unixepoch() / 3600), ('long-gone', 1)`,
		`INSERT INTO docker_places (host, file, socket, added) VALUES ('prod', 'a.db', '/var/run/docker.sock', 1)`,
	} {
		if _, err := d.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}

	want := map[string]string{
		"hosts":      "prod\nstaging\nweb\n",
		"keys":       "ci\trsa\ndeploy\ted25519\n",
		"apps":       "myapp\nold\tdisabled\n",
		"tenants":    "myapp\nold\tdisabled\n", // scripts from before
		"forwards":   "1\tprod -L 5432:localhost:5432\n",
		"groups":     "web\n",
		"containers": "shop-db\n",
		"servers":    "prod\n",
		"profiles":   "default\tother\ndev\tsso\n",
		"sessions":   "corp\thttps://corp.example/start\n",
	}
	check := func(when string) {
		t.Helper()
		for kind, w := range want {
			if code, out, errOut := runCLI(completeCommand, kind); code != exitOK || out != w || errOut != "" {
				t.Errorf("%s, %s: code %d, stdout %q, stderr %q; want %q", when, kind, code, out, errOut, w)
			}
		}
	}
	check("database open") // WAL with its -shm file: opened read-only
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	check("database closed") // no -wal file: read as immutable
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(filepath.Join(ws, db.FileName+suffix)); err == nil {
			t.Errorf("reading the closed database made a %s file", suffix)
		}
	}
}

// zsh's _ferrybox with the completion system's functions stubbed out to
// print what they were given: what would be offered, and how.
func TestCompletionZsh(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh is not installed")
	}
	_, path := completionScript(t, "zsh")
	fake := fakeCompleter(t)
	stubs := `
_describe() { local -a items; items=("${(@P)${@[-1]}}"); print -r -- "describe ${@[-2]}: ${(j: :)${items[@]%%:*}}" }
compadd() { print -r -- "compadd: ${(j: :)${(@P)${@[-1]}}}" }
_files() { print -r -- "files $*" }
_message() { print -r -- "message $*" }
`
	for _, tc := range []struct {
		words []string // the last is the word being completed
		want  string
	}{
		{[]string{"ferrybox", "ke"}, "describe command: " + strings.Join(completionTree().subNames(), " ")},
		{[]string{"fbx", "hosts", "rm", "-"}, "describe flag: -h -y"},
		{[]string{"ferrybox", "keys", "new", "-t", ""}, "compadd: ed25519 rsa ecdsa ed25519-sk ecdsa-sk"},
		{[]string{"ferrybox", "restore", "-to", ""}, "files -/"},
		{[]string{"ferrybox", "keys", "import", ""}, "files"},
		{[]string{"ferrybox", "hosts", "add", "-port", ""}, "message value"},
		{[]string{"FAKE", "ssh", ""}, "describe host: prod staging"},
		{[]string{"FAKE", "keys", "show", ""}, "describe key: deploy ci"},
		{[]string{"FAKE", "forwards", "rm", ""}, "describe forward: 3"},
		{[]string{"FAKE", "ssh", "prod", "--", ""}, ""},
	} {
		words := make([]string, len(tc.words))
		for i, w := range tc.words {
			words[i] = strings.ReplaceAll(w, "FAKE", fake)
		}
		prog := `source "$1"; shift` + stubs + `words=("$@"); CURRENT=$#; _ferrybox`
		out, _ := exec.Command(zsh, append([]string{"-f", "-c", prog, "zsh", path}, words...)...).CombinedOutput()
		if got := strings.TrimSpace(string(out)); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.words, got, tc.want)
		}
	}
}
