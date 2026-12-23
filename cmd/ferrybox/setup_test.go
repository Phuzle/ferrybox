package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/setup"
)

// No test in this package may reach the real launchd or systemd: every
// service-manager command goes to a fake, and HOME is a temp folder so no
// service file lands in the real ~/Library/LaunchAgents or ~/.config.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "fbhome")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	os.Unsetenv("XDG_CONFIG_HOME")
	os.Unsetenv(daemon.WorkspaceEnv)
	serviceRunner = &fakeRunner{}
	serviceWait = 0
	almLookPath = func() (string, error) { return "", exec.ErrNotFound } // never the real alm
	almRunner = &fakeRunner{}
	checkBinary = func(string, bool) (setup.CheckResult, error) { return setup.CheckResult{}, nil } // test binaries live in temp folders
	setup.RetryDelay = 0
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// fakeRunner records commands; replies maps a command prefix to its output
// and error. Unmatched commands fail, as on a machine with no service.
type fakeRunner struct {
	calls   []string
	replies map[string]fakeReply
}

type fakeReply struct {
	out string
	err error
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, line)
	for prefix, r := range f.replies {
		if strings.HasPrefix(line, prefix) {
			return []byte(r.out), r.err
		}
	}
	if strings.Contains(line, " print ") || strings.Contains(line, " show ") {
		return nil, errors.New("not found")
	}
	return nil, nil
}

// useFake installs a fresh fake runner and OS for one test.
func useFake(t *testing.T, goos string, replies map[string]fakeReply) *fakeRunner {
	t.Helper()
	f := &fakeRunner{replies: replies}
	oldR, oldOS := serviceRunner, serviceOS
	serviceRunner, serviceOS = f, goos
	t.Cleanup(func() {
		serviceRunner, serviceOS = oldR, oldOS
		// A service file left in the shared temp HOME would make the next
		// test's setup refuse (one workspace per user).
		home, _ := os.UserHomeDir()
		os.Remove(filepath.Join(home, ".config", "systemd", "user", setup.SystemdUnit))
		os.Remove(filepath.Join(home, "Library", "LaunchAgents", setup.LaunchdLabel+".plist"))
	})
	return f
}

func TestSetupOneModeAtATime(t *testing.T) {
	for _, args := range [][]string{{"setup", "-service-only", "-uninstall-service"}, {"setup", "-link-fbx", "-uninstall-service"}} {
		code, _, errOut := runCLI(args...)
		if code != exitUsage || !strings.Contains(errOut, "pick one of") {
			t.Errorf("%v: code %d, %q", args, code, errOut)
		}
	}
}

// Bare setup installs the service, like --service-only: it is the only
// step there is so far.
func TestSetupBareInstallsService(t *testing.T) {
	ws := shortTempDir(t)
	var outs []string
	for _, args := range [][]string{{"setup"}, {"setup", "--service-only"}} {
		f := useFake(t, "darwin", nil)
		code, out, errOut := runCLI(append(args, "--dry-run", "-workspace", ws, "-binary", "/usr/local/bin/ferrybox")...)
		if code != exitOK || !strings.Contains(out, "<string>/usr/local/bin/ferrybox</string>") || len(f.calls) != 0 {
			t.Errorf("%v: code %d, calls %v, stderr %q\n%s", args, code, f.calls, errOut, out)
		}
		outs = append(outs, out)
	}
	if outs[0] != outs[1] {
		t.Errorf("setup and setup --service-only differ:\n%s\n---\n%s", outs[0], outs[1])
	}
	_, _, errOut := runCLI("setup", "-h")
	if !strings.Contains(errOut, "With no mode flag, setup installs and starts the background service") || !strings.Contains(errOut, "-allow-group-writable") {
		t.Errorf("help:\n%s", errOut)
	}
}

func TestSetupServiceOnlyLaunchd(t *testing.T) {
	f := useFake(t, "darwin", nil)
	ws := shortTempDir(t)
	home, _ := os.UserHomeDir()
	code, out, errOut := runCLI("setup", "--service-only", "-workspace", ws, "-binary", "/usr/local/bin/ferrybox")
	if code != exitOK {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", setup.LaunchdLabel+".plist")
	data, err := os.ReadFile(plist)
	if err != nil {
		t.Fatalf("plist not written under the temp HOME: %v", err)
	}
	if !strings.Contains(string(data), "<string>/usr/local/bin/ferrybox</string>") || !strings.Contains(string(data), "<string>"+ws+"</string>") {
		t.Errorf("plist:\n%s", data)
	}
	if !strings.Contains(out, "Wrote "+plist) {
		t.Errorf("stdout %q", out)
	}
	// No daemon really starts (the runner is fake), so setup says so.
	if !strings.Contains(errOut, "not answering") {
		t.Errorf("stderr %q", errOut)
	}
	if got := strings.Join(f.calls, "\n"); !strings.Contains(got, "launchctl bootstrap gui/") {
		t.Errorf("calls:\n%s", got)
	}

	f.calls = nil
	code, out, _ = runCLI("setup", "--uninstall-service", "-workspace", ws, "-binary", "/usr/local/bin/ferrybox")
	if code != exitOK || !strings.Contains(out, "Stopped and removed") {
		t.Errorf("uninstall: %d %q", code, out)
	}
	if _, err := os.Stat(plist); !errors.Is(err, os.ErrNotExist) {
		t.Error("plist still there")
	}
	if _, err := os.Stat(ws); err != nil {
		t.Error("uninstall removed the workspace")
	}
}

func TestSetupDryRunChangesNothing(t *testing.T) {
	f := useFake(t, "linux", nil)
	home, _ := os.UserHomeDir()
	ws := shortTempDir(t)
	code, out, _ := runCLI("setup", "--service-only", "--dry-run", "-workspace", ws, "-binary", "/usr/local/bin/ferrybox")
	if code != exitOK {
		t.Fatalf("code %d", code)
	}
	unit := filepath.Join(home, ".config", "systemd", "user", setup.SystemdUnit)
	for _, want := range []string{"Would write " + unit, `ExecStart="/usr/local/bin/ferrybox" "serve" "-workspace" "` + ws + `"`, "systemctl --user enable " + setup.SystemdUnit} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run missing %q:\n%s", want, out)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("dry run ran %v", f.calls)
	}
	if _, err := os.Stat(unit); !errors.Is(err, os.ErrNotExist) {
		t.Error("dry run wrote the unit")
	}
}

func TestSetupRefusesGoRunBinary(t *testing.T) {
	useFake(t, "darwin", nil)
	code, _, errOut := runCLI("setup", "--service-only", "-workspace", shortTempDir(t), "-binary", "/tmp/go-build123/b001/exe/ferrybox")
	if code != exitError || !strings.Contains(errOut, "go run") {
		t.Errorf("code %d, %q", code, errOut)
	}
}

func TestSetupLingerHint(t *testing.T) {
	useFake(t, "linux", map[string]fakeReply{"loginctl show-user": {out: "Linger=no\n"}})
	_, out, _ := runCLI("setup", "--service-only", "-workspace", shortTempDir(t), "-binary", "/usr/local/bin/ferrybox")
	if !strings.Contains(out, "loginctl enable-linger") {
		t.Errorf("no linger hint:\n%s", out)
	}
}

func TestStatusShowsService(t *testing.T) {
	useFake(t, "darwin", map[string]fakeReply{"launchctl print": {out: "\tstate = running\n\tpid = 4242\n"}})
	dir := shortTempDir(t)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: dir}, HTTPAddr: "127.0.0.1:0", Version: version})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())

	_, out, _ := runCLI("status", "-workspace", dir)
	if !strings.Contains(out, "service    launchd "+setup.LaunchdLabel+": loaded but its file is gone") {
		t.Errorf("stdout:\n%s", out)
	}
	_, out, _ = runCLI("status", "-workspace", dir, "-json")
	var st struct {
		api.Status
		Service *setup.State `json:"service"`
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil || st.PID != os.Getpid() || st.Service == nil || !st.Service.Running || st.Service.PID != 4242 {
		t.Errorf("json %+v %v:\n%s", st, err, out)
	}
}

func TestStatusNotRunningButServiceLoaded(t *testing.T) {
	useFake(t, "darwin", map[string]fakeReply{"launchctl print": {out: "\tstate = not running\n"}})
	code, _, errOut := runCLI("status", "-workspace", shortTempDir(t))
	if code != exitError || !strings.Contains(errOut, "Its launchd service "+setup.LaunchdLabel+" is loaded") || !strings.Contains(errOut, "ferrybox doctor") {
		t.Errorf("code %d, %q", code, errOut)
	}
}

func TestDoctor(t *testing.T) {
	useFake(t, "darwin", nil)
	dir := shortTempDir(t)

	// Nothing running, nothing installed.
	t.Setenv(keys.SecretStoreEnv, "")
	code, out, _ := runCLI("doctor", "-workspace", dir)
	if code != exitError || !strings.Contains(out, "fail  daemon is not running") || !strings.Contains(out, "fail  launchd service "+setup.LaunchdLabel+": not installed") {
		t.Errorf("empty: code %d\n%s", code, out)
	}
	// HOME is a temp folder (TestMain), so on macOS the Keychain is refused.
	if store.KeychainBuilt() && !strings.Contains(out, "fail  secret store: HOME is not your home folder") {
		t.Errorf("temp HOME with the Keychain: doctor does not say so\n%s", out)
	}
	t.Setenv(keys.SecretStoreEnv, "file")

	// Running by hand, no service: works, with a warning.
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: dir}, HTTPAddr: "127.0.0.1:0", Version: version})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	code, out, _ = runCLI("doctor", "-workspace", dir)
	if code != exitOK || !strings.Contains(out, "ok    daemon "+version+" running") || !strings.Contains(out, "warn  launchd service") || !strings.Contains(out, "ok    config") {
		t.Errorf("by hand: code %d\n%s", code, out)
	}

	// A broken config is a failure, and doctor creates nothing.
	empty := shortTempDir(t)
	os.WriteFile(filepath.Join(empty, "config.json"), []byte(`{"http_addr": "0.0.0.0:1"}`), 0o600)
	code, out, _ = runCLI("doctor", "-workspace", empty)
	if code != exitError || !strings.Contains(out, "not a loopback") {
		t.Errorf("bad config: code %d\n%s", code, out)
	}
	// An open workspace is a warning, and doctor leaves the mode alone.
	os.Chmod(empty, 0o755)
	_, out, _ = runCLI("doctor", "-workspace", empty)
	if !strings.Contains(out, "warn  folder open to other users") || !strings.Contains(out, "can be used by other users") {
		t.Errorf("open workspace:\n%s", out)
	}
	if fi, _ := os.Stat(empty); fi.Mode().Perm() != 0o755 {
		t.Errorf("doctor changed the workspace mode to %o", fi.Mode().Perm())
	}
	missing := filepath.Join(empty, "nope")
	runCLI("doctor", "-workspace", missing)
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Error("doctor created the workspace")
	}
}

func TestSetupOneWorkspacePerUser(t *testing.T) {
	useFake(t, "darwin", nil)
	a, b := shortTempDir(t), shortTempDir(t)
	bin := []string{"-binary", "/usr/local/bin/ferrybox"}
	if code, _, errOut := runCLI(append([]string{"setup", "--service-only", "-workspace", a}, bin...)...); code != exitOK {
		t.Fatalf("install a: %d %s", code, errOut)
	}
	defer runCLI(append([]string{"setup", "--uninstall-service", "-workspace", a, "-replace"}, bin...)...)

	code, _, errOut := runCLI(append([]string{"setup", "--service-only", "-workspace", b}, bin...)...)
	if code != exitError || !strings.Contains(errOut, "runs the workspace "+a) || !strings.Contains(errOut, "-replace") {
		t.Errorf("install b over a: %d %q", code, errOut)
	}
	code, _, errOut = runCLI(append([]string{"setup", "--uninstall-service", "-workspace", b}, bin...)...)
	if code != exitError || !strings.Contains(errOut, "runs the workspace "+a) {
		t.Errorf("uninstall with b: %d %q", code, errOut)
	}
	if code, _, errOut := runCLI(append([]string{"setup", "--service-only", "-workspace", b, "-replace"}, bin...)...); code != exitOK {
		t.Errorf("install b -replace: %d %q", code, errOut)
	}
	// Same workspace again (an upgrade) needs no flag.
	if code, _, errOut := runCLI(append([]string{"setup", "--service-only", "-workspace", b}, bin...)...); code != exitOK {
		t.Errorf("reinstall b: %d %q", code, errOut)
	}
}

func TestSetupChecksBinary(t *testing.T) {
	useFake(t, "darwin", nil)
	old := checkBinary
	checkBinary = setup.CheckBinary
	t.Cleanup(func() { checkBinary = old })
	dir := shortTempDir(t)
	bin := filepath.Join(dir, "ferrybox")
	os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)
	code, _, errOut := runCLI("setup", "--service-only", "-workspace", dir, "-binary", bin)
	if code != exitError || !strings.Contains(errOut, "temporary folder") {
		t.Errorf("temp binary: %d %q", code, errOut)
	}
}
