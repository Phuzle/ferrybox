package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// hostsEnv gives a test a clean ~/.ssh under the temp HOME (TestMain) and its
// own workspace, and returns runCLI for "hosts -workspace ws ...".
func hostsEnv(t *testing.T) (sshm.Paths, string, func(stdin string, args ...string) (int, string, string)) {
	t.Helper()
	home, _ := os.UserHomeDir()
	if !strings.Contains(home, "fbhome") {
		t.Fatalf("HOME is %s, not the test's temp folder", home)
	}
	p := sshm.Paths{Home: home}
	os.RemoveAll(filepath.Join(home, ".ssh"))
	os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	ws, err := os.MkdirTemp("", "fbws")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(ws); os.RemoveAll(filepath.Join(home, ".ssh")) })
	hostsNow = func() time.Time { return time.Date(2026, 12, 18, 7, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { hostsNow = time.Now })
	return p, ws, func(stdin string, args ...string) (int, string, string) {
		setStdin(stdin)
		return runCLI(append([]string{"hosts", "-workspace", ws}, args...)...)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, _ := os.ReadFile(path)
	return string(b)
}

func TestHostsLinkAndUnlink(t *testing.T) {
	p, _, hosts := hostsEnv(t)
	mine := "Host old\n  HostName old.example\n"
	os.WriteFile(p.UserConfig(), []byte(mine), 0o600)

	if code, _, errOut := hosts("n\n", "link"); code != exitError || !strings.Contains(errOut, sshm.IncludeLine) {
		t.Fatalf("declined link: %d %q", code, errOut)
	}
	if got := readFile(t, p.UserConfig()); got != mine {
		t.Fatalf("declined link changed the file: %q", got)
	}
	code, out, errOut := hosts("y\n", "link")
	if code != exitOK {
		t.Fatalf("link: %d %s", code, errOut)
	}
	backup := filepath.Join(p.BackupDir(), "ssh_config-20261218T070000Z")
	if !strings.Contains(out, backup) || readFile(t, backup) != mine {
		t.Errorf("link output %q; backup %q", out, readFile(t, backup))
	}
	if got := readFile(t, p.UserConfig()); got != sshm.IncludeLine+"\n"+mine {
		t.Errorf("linked file %q", got)
	}
	if code, out, _ := hosts("", "link"); code != exitOK || !strings.Contains(out, "Already linked") {
		t.Errorf("second link: %d %q", code, out)
	}
	hostsNow = func() time.Time { return time.Date(2026, 12, 18, 7, 0, 1, 0, time.UTC) }
	if code, _, errOut := hosts("", "unlink", "-y"); code != exitOK {
		t.Fatalf("unlink: %s", errOut)
	}
	if got := readFile(t, p.UserConfig()); got != mine {
		t.Errorf("after unlink %q", got)
	}
}

func TestHostsAddEditRemove(t *testing.T) {
	p, ws, hosts := hostsEnv(t)
	os.WriteFile(p.UserConfig(), []byte("Host mine\n  HostName mine.example\n"), 0o600)

	code, _, errOut := hosts("", "add", "web", "-hostname", "web.example", "-user", "deploy", "-port", "2222",
		"-i", "~/.ssh/id_web", "-o", "ForwardAgent=no", "-group", "prod", "-container", "app")
	if code != exitOK {
		t.Fatalf("add: %d %s", code, errOut)
	}
	if !strings.Contains(errOut, "ferrybox hosts link") {
		t.Errorf("no link hint: %q", errOut)
	}
	file := readFile(t, p.FerryboxConfig())
	for _, want := range []string{"Host web\n", "    HostName web.example\n", "    User deploy\n", "    Port 2222\n",
		"    IdentityFile ~/.ssh/id_web\n", "    ForwardAgent no\n", "    IdentityAgent " + filepath.Join(ws, "agent.sock") + "\n"} {
		if !strings.Contains(file, want) {
			t.Errorf("ferrybox file lacks %q:\n%s", want, file)
		}
	}
	if fi, _ := os.Stat(p.FerryboxConfig()); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}

	if code, _, errOut := hosts("", "add", "web"); code != exitError || !strings.Contains(errOut, "hosts edit web") {
		t.Errorf("add twice: %d %q", code, errOut)
	}
	if code, _, errOut := hosts("", "add", "mine"); code != exitError || !strings.Contains(errOut, "hosts move mine") {
		t.Errorf("add a name from the user's file: %d %q", code, errOut)
	}
	if code, _, errOut := hosts("", "add", "bad", "-port", "70000"); code != exitError {
		t.Errorf("bad port: %d %q", code, errOut)
	}
	if code, _, _ := hosts("", "add", "evil", "-user", "x\nHost *"); code != exitError {
		t.Error("a newline in a value was accepted")
	}

	// ls and show, with the metadata.
	code, out, _ := hosts("", "ls", "-json")
	var views []hostView
	if code != exitOK || json.Unmarshal([]byte(out), &views) != nil || len(views) != 2 {
		t.Fatalf("ls -json: %d %s", code, out)
	}
	if v := views[0]; v.Name != "web" || v.Group != "prod" || v.Container != "app" || v.User != "deploy" || v.Port != 2222 || v.Source != sshm.FromFerrybox {
		t.Errorf("web = %+v", v)
	}
	if code, out, _ := hosts("", "ls", "-group", "prod"); code != exitOK || !strings.Contains(out, "deploy@web.example:2222") || strings.Contains(out, "mine") {
		t.Errorf("ls -group: %q", out)
	}
	if code, out, _ := hosts("", "show", "web"); code != exitOK || !strings.Contains(out, "Container:  app") || !strings.Contains(out, "IdentityAgent") {
		t.Errorf("show: %q", out)
	}

	// edit: flags after the name, -unset, -agent=false.
	if code, _, errOut := hosts("", "edit", "web", "-user", "root", "-unset", "Port", "-agent=false", "-group", ""); code != exitOK {
		t.Fatalf("edit: %s", errOut)
	}
	file = readFile(t, p.FerryboxConfig())
	if !strings.Contains(file, "User root") || strings.Contains(file, "Port") || strings.Contains(file, "IdentityAgent") {
		t.Errorf("after edit:\n%s", file)
	}
	code, out, _ = hosts("", "show", "-json", "web")
	var v hostView
	json.Unmarshal([]byte(out), &v)
	if code != exitOK || v.Group != "" || v.Container != "app" {
		t.Errorf("after edit: %+v", v)
	}
	if code, _, errOut := hosts("", "edit", "mine", "-user", "x"); code != exitError || !strings.Contains(errOut, "hosts move mine") {
		t.Errorf("edit a user host: %d %q", code, errOut)
	}
	if code, _, errOut := hosts("", "edit", "mine", "-group", "personal"); code != exitOK {
		t.Errorf("group on a user host: %s", errOut)
	}
	if code, _, _ := hosts("", "edit", "web"); code != exitError {
		t.Error("edit with nothing to change")
	}

	// rm: asks; refuses the user's hosts.
	if code, _, errOut := hosts("", "rm", "mine", "-y"); code != exitError || !strings.Contains(errOut, "remove it there") {
		t.Errorf("rm a user host: %d %q", code, errOut)
	}
	if code, _, _ := hosts("no\n", "rm", "web"); code != exitError || !strings.Contains(readFile(t, p.FerryboxConfig()), "Host web") {
		t.Error("declined rm removed the host")
	}
	if code, _, errOut := hosts("y\n", "rm", "web"); code != exitOK || strings.Contains(readFile(t, p.FerryboxConfig()), "Host web") {
		t.Errorf("rm: %d %q", code, errOut)
	}
	if got := readFile(t, p.UserConfig()); got != "Host mine\n  HostName mine.example\n" {
		t.Errorf("the user's file changed: %q", got)
	}
}

func TestHostsMove(t *testing.T) {
	p, _, hosts := hostsEnv(t)
	mine := "User bob\n\nHost web\n  HostName web.example\n  User alice\n"
	os.WriteFile(p.UserConfig(), []byte(mine), 0o600)
	if code, _, errOut := hosts("", "move", "web", "-y"); code != exitError || !strings.Contains(errOut, "hosts link") {
		t.Fatalf("move before link: %d %q", code, errOut)
	}
	hosts("", "link", "-y")
	code, _, errOut := hosts("n\n", "move", "web")
	if code != exitError || !strings.Contains(errOut, "user: bob -> alice") || !strings.Contains(errOut, "lines 4-6") {
		t.Errorf("declined move: %d %q", code, errOut)
	}
	if code, out, errOut := hosts("y\n", "move", "web"); code != exitOK || !strings.Contains(out, "Backup of") {
		t.Fatalf("move: %d %q %q", code, out, errOut)
	}
	if !strings.Contains(readFile(t, p.FerryboxConfig()), "Host web\n    HostName web.example\n    User alice\n") {
		t.Errorf("ferrybox file:\n%s", readFile(t, p.FerryboxConfig()))
	}
	if !strings.Contains(readFile(t, p.UserConfig()), "# moved to "+ns.Name()+": Host web\n") {
		t.Errorf("user file:\n%s", readFile(t, p.UserConfig()))
	}
}

func TestHostsGroups(t *testing.T) {
	_, _, hosts := hostsEnv(t)
	if code, _, errOut := hosts("", "groups"); code != exitOK || !strings.Contains(errOut, "No groups") {
		t.Errorf("groups with no database: %d %q", code, errOut)
	}
	for _, args := range [][]string{{"groups", "add", "prod"}, {"groups", "add", "staging"}, {"groups", "rename", "prod", "production"}, {"groups", "rm", "staging"}} {
		if code, _, errOut := hosts("", args...); code != exitOK {
			t.Fatalf("%v: %s", args, errOut)
		}
	}
	if code, out, _ := hosts("", "groups", "ls", "-json"); code != exitOK || strings.TrimSpace(out) != "[\n  {\n    \"name\": \"production\",\n    \"hosts\": 0\n  }\n]" {
		t.Errorf("groups: %q", out)
	}
	if code, _, _ := hosts("", "groups", "rm", "nope"); code != exitError {
		t.Error("removed a missing group")
	}
	if code, _, _ := hosts("", "groups", "frob"); code != exitUsage {
		t.Error("unknown groups command")
	}
}

func TestHostsCheck(t *testing.T) {
	p, _, hosts := hostsEnv(t)
	os.WriteFile(p.UserConfig(), []byte("Host web\n  HostName web.example\n"), 0o600)
	dir := t.TempDir()
	bin := filepath.Join(dir, "ssh")
	os.WriteFile(bin, []byte("#!/bin/sh\necho 'me@web: Permission denied (publickey).' >&2\nexit 255\n"), 0o700)
	hostsCheckSSH = bin
	t.Cleanup(func() { hostsCheckSSH = "ssh" })
	code, out, _ := hosts("", "check", "web")
	if code != exitError || !strings.Contains(out, "refused every key") || !strings.Contains(out, "Permission denied") {
		t.Errorf("check: %d %q", code, out)
	}
	if code, _, errOut := hosts("", "check", "nope"); code != exitError || !strings.Contains(errOut, "no host named") {
		t.Errorf("check unknown: %d %q", code, errOut)
	}
}

func TestHostsHealthAndDoctor(t *testing.T) {
	p, ws, hosts := hostsEnv(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			io.WriteString(c, "SSH-2.0-fake\r\n")
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	os.WriteFile(p.UserConfig(), []byte("Host local\n  HostName 127.0.0.1\n  Port "+port+"\n"), 0o600)

	// No daemon: the list works, without health.
	if code, out, errOut := hosts("", "ls"); code != exitOK || !strings.Contains(out, "STATUS") || !strings.Contains(errOut, "Health needs the daemon") {
		t.Errorf("ls without a daemon: %q %q", out, errOut)
	}

	w := &sshm.Watcher{Paths: p}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0", Version: version,
		Services: []daemon.Service{w, &sshm.HealthChecker{Watcher: w}}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, out, _ := hosts("", "ls")
		if strings.Contains(out, "● up") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ls never showed the host up:\n%s", out)
		}
		time.Sleep(50 * time.Millisecond)
	}
	_, out, _ := hosts("", "ls", "-json")
	var views []hostView
	if json.Unmarshal([]byte(out), &views); len(views) != 1 || views[0].Health == nil || views[0].Health.State != sshm.Up {
		t.Errorf("ls -json health: %s", out)
	}

	// doctor: not linked and no ferrybox hosts is fine; with hosts it warns.
	_, out, _ = runCLI("doctor", "-workspace", ws)
	if !strings.Contains(out, "ferrybox has no hosts yet") {
		t.Errorf("doctor:\n%s", out)
	}
	hosts("", "add", "fb", "-hostname", "fb.example")
	_, out, _ = runCLI("doctor", "-workspace", ws)
	if !strings.Contains(out, "does not Include ferrybox's hosts") || !strings.Contains(out, "ferrybox hosts link") {
		t.Errorf("doctor, unlinked:\n%s", out)
	}
	hosts("", "link", "-y")
	_, out, _ = runCLI("doctor", "-workspace", ws)
	if !strings.Contains(out, "config:1 Includes ferrybox's hosts") {
		t.Errorf("doctor, linked:\n%s", out)
	}
}
