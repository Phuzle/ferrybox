package setup

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/ns"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

func init() { RetryDelay = 0 }

// useNamespace makes the service files those of namespace name.
func useNamespace(name string) {
	namespace, LaunchdLabel, SystemdUnit = name, ns.Label(name), name+".service"
}

// The tests and golden files here are the installed ferrybox's service
// (TestDevNamespace checks a development build's). A test build runs as
// ferrybox-dev, so they say so on purpose.
func TestMain(m *testing.M) {
	useNamespace(ns.Release)
	os.Exit(m.Run())
}

func TestDevNamespace(t *testing.T) {
	useNamespace(ns.Dev)
	t.Cleanup(func() { useNamespace(ns.Release) })
	spec := Spec{Binary: "/b/ferrybox", Workspace: "/Users/sam/ferrybox-dev", Home: "/Users/sam", UID: 501, User: "sam"}
	for _, c := range []struct {
		goos, path, name, inFile string
	}{
		{"darwin", "/Users/sam/Library/LaunchAgents/dev.phuzle.ferrybox-dev.plist", "dev.phuzle.ferrybox-dev", "<string>dev.phuzle.ferrybox-dev</string>"},
		{"linux", "/Users/sam/.config/systemd/user/ferrybox-dev.service", "ferrybox-dev.service", "Description=ferrybox (dev): "},
	} {
		svc, err := New(c.goos, spec, &fakeRunner{})
		if err != nil {
			t.Fatal(err)
		}
		if svc.Path() != c.path || svc.Name() != c.name || !strings.Contains(string(svc.Render()), c.inFile) || strings.Contains(string(svc.Render()), ns.Env) {
			t.Errorf("%s: path %s, name %s:\n%s", c.goos, svc.Path(), svc.Name(), svc.Render())
		}
		steps := ""
		for _, s := range svc.InstallSteps() {
			steps += s.String() + "\n"
		}
		if !strings.Contains(steps, c.name) || strings.Contains(steps, "ferrybox.service") || strings.Contains(steps, "dev.phuzle.ferrybox ") || strings.Contains(steps, "dev.phuzle.ferrybox\n") {
			t.Errorf("%s: steps\n%s", c.goos, steps)
		}
	}

	// A namespace other than the binary's default goes into the file.
	spec.Namespace = "ferrybox-x"
	for goos, want := range map[string]string{
		"darwin": "\t<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>FERRYBOX_NAMESPACE</key>\n\t\t<string>ferrybox-x</string>\n\t</dict>\n",
		"linux":  "\nEnvironment=\"FERRYBOX_NAMESPACE=ferrybox-x\"\n",
	} {
		svc, _ := New(goos, spec, &fakeRunner{})
		if !strings.Contains(string(svc.Render()), want) {
			t.Errorf("%s with a namespace:\n%s", goos, svc.Render())
		}
	}
	spec.Namespace = "Ferrybox x"
	if err := spec.Validate(); err == nil {
		t.Error("an invalid namespace passed Validate")
	}
}

// fakeRunner answers commands from a script and records every call.
type fakeRunner struct {
	calls []string
	// replies maps a command line (or its prefix) to queued replies; the
	// last reply repeats. Unmatched commands succeed with no output.
	replies map[string][]reply
}

type reply struct {
	out string
	err error
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, line)
	for prefix, rs := range f.replies {
		if strings.HasPrefix(line, prefix) {
			r := rs[0]
			if len(rs) > 1 {
				f.replies[prefix] = rs[1:]
			}
			return []byte(r.out), r.err
		}
	}
	return nil, nil
}

func testSpec(home string) Spec {
	return Spec{
		Binary:    "/opt/homebrew/bin/ferrybox",
		Workspace: filepath.Join(home, "ferrybox"),
		Home:      home,
		UID:       501,
		User:      "sam",
	}
}

// goldenSpec has odd characters in every path, to check escaping.
var goldenSpec = Spec{
	Binary:    "/opt/my tools/ferrybox",
	Workspace: `/Users/sam/odd & "dir" 100%$HOME\x`,
	Home:      "/Users/sam",
	UID:       501,
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/setup -update to create it)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from the golden file (go test ./internal/setup -update to accept):\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

func TestLaunchdPlistGolden(t *testing.T) {
	svc, _ := New("darwin", testSpec("/Users/sam"), &fakeRunner{})
	golden(t, "dev.phuzle.ferrybox.plist", svc.Render())
	odd, _ := New("darwin", goldenSpec, &fakeRunner{})
	golden(t, "escaped.plist", odd.Render())
}

func TestSystemdUnitGolden(t *testing.T) {
	svc, _ := New("linux", testSpec("/home/sam"), &fakeRunner{})
	golden(t, "ferrybox.service", svc.Render())
	odd, _ := New("linux", goldenSpec, &fakeRunner{})
	golden(t, "escaped.service", odd.Render())
}

// plutil (macOS) must accept both plists, and read back the exact paths.
func TestPlistLint(t *testing.T) {
	if _, err := exec.LookPath("plutil"); err != nil {
		t.Skip("plutil not found (macOS only)")
	}
	for _, spec := range []Spec{testSpec("/Users/sam"), goldenSpec} {
		svc, _ := New("darwin", spec, &fakeRunner{})
		path := filepath.Join(t.TempDir(), "x.plist")
		os.WriteFile(path, svc.Render(), 0o644)
		if out, err := exec.Command("plutil", "-lint", path).CombinedOutput(); err != nil {
			t.Fatalf("plutil -lint: %v\n%s", err, out)
		}
		out, err := exec.Command("plutil", "-extract", "WorkingDirectory", "raw", "-o", "-", path).Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSuffix(string(out), "\n"); got != spec.Workspace {
			t.Errorf("WorkingDirectory read back as %q, want %q", got, spec.Workspace)
		}
	}
}

// systemd-analyze (Linux) must accept the unit. It checks that the binary
// exists, so the test points the unit at the test binary.
func TestSystemdVerify(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd is Linux only")
	}
	if _, err := exec.LookPath("systemd-analyze"); err != nil {
		t.Skip("systemd-analyze not found")
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	spec := Spec{Binary: bin, Workspace: ws, Home: t.TempDir()}
	svc, _ := New("linux", spec, &fakeRunner{})
	path := filepath.Join(t.TempDir(), SystemdUnit)
	os.WriteFile(path, svc.Render(), 0o644)
	out, err := exec.Command("systemd-analyze", "verify", path).CombinedOutput()
	if err != nil {
		t.Fatalf("systemd-analyze verify: %v\n%s\n--- unit\n%s", err, out, svc.Render())
	}
	if len(bytes.TrimSpace(out)) > 0 {
		t.Logf("systemd-analyze verify said:\n%s", out)
	}
}

func TestLaunchdInstallUninstall(t *testing.T) {
	home := t.TempDir()
	r := &fakeRunner{replies: map[string][]reply{
		// right after bootout, launchd refuses twice, then loads it
		"launchctl bootstrap": {{err: errors.New("Bootstrap failed: 5: Input/output error")}, {err: errors.New("again")}, {}},
	}}
	svc, _ := New("darwin", testSpec(home), r)
	if err := svc.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", "dev.phuzle.ferrybox.plist")
	if svc.Path() != plist {
		t.Errorf("Path = %s", svc.Path())
	}
	got, err := os.ReadFile(plist)
	if err != nil || !bytes.Equal(got, svc.Render()) {
		t.Fatalf("plist not written: %v", err)
	}
	if fi, _ := os.Stat(plist); fi.Mode().Perm() != 0o644 {
		t.Errorf("plist mode %o", fi.Mode().Perm())
	}
	if fi, err := os.Stat(filepath.Join(home, "ferrybox", "logs")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("logs folder: %v", err)
	}
	want := []string{
		"launchctl bootout gui/501/dev.phuzle.ferrybox",
		"launchctl enable gui/501/dev.phuzle.ferrybox",
		"launchctl bootstrap gui/501 " + plist,
		"launchctl bootstrap gui/501 " + plist,
		"launchctl bootstrap gui/501 " + plist,
	}
	if strings.Join(r.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(r.calls, "\n"), strings.Join(want, "\n"))
	}

	r.calls = nil
	r.replies = map[string][]reply{"launchctl bootout": {{err: errors.New("Boot-out failed: 3: No such process")}}}
	if err := svc.Uninstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(plist); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("plist still there: %v", err)
	}
	if strings.Join(r.calls, "\n") != "launchctl bootout gui/501/dev.phuzle.ferrybox" {
		t.Errorf("uninstall calls: %v", r.calls)
	}
	// Uninstalling again is fine.
	if err := svc.Uninstall(context.Background()); err != nil {
		t.Errorf("second uninstall: %v", err)
	}
}

func TestLaunchdBootstrapGivesUp(t *testing.T) {
	r := &fakeRunner{replies: map[string][]reply{"launchctl bootstrap": {{err: errors.New("nope")}}}}
	svc, _ := New("darwin", testSpec(t.TempDir()), r)
	err := svc.Install(context.Background())
	if err == nil || !strings.Contains(err.Error(), "launchctl bootstrap gui/501") {
		t.Fatalf("err = %v", err)
	}
	if n := strings.Count(strings.Join(r.calls, "\n"), "bootstrap"); n != 6 {
		t.Errorf("bootstrap tried %d times, want 6", n)
	}
}

const launchctlPrintRunning = `gui/501/dev.phuzle.ferrybox = {
	active count = 1
	path = /Users/sam/Library/LaunchAgents/dev.phuzle.ferrybox.plist
	type = LaunchAgent
	state = running

	program = /opt/homebrew/bin/ferrybox
	pid = 4242
	last exit code = (never exited)
}
`

const launchctlPrintStopped = `gui/501/dev.phuzle.ferrybox = {
	state = not running
	last exit code = 1
}
`

func TestLaunchdStatus(t *testing.T) {
	home := t.TempDir()
	r := &fakeRunner{replies: map[string][]reply{"launchctl print": {{err: errors.New("Could not find service")}}}}
	svc, _ := New("darwin", testSpec(home), r)
	st, err := svc.Status(context.Background())
	if err != nil || st.Installed || st.Loaded || st.Running || st.Manager != "launchd" || st.Name != LaunchdLabel {
		t.Errorf("not installed: %+v %v", st, err)
	}
	if !strings.HasPrefix(st.Summary(), "not installed") {
		t.Errorf("Summary = %q", st.Summary())
	}

	svc.Install(context.Background())
	r.replies = map[string][]reply{"launchctl print": {{out: launchctlPrintRunning}}}
	st, _ = svc.Status(context.Background())
	if !st.Installed || !st.UpToDate || !st.Loaded || !st.Running || st.PID != 4242 {
		t.Errorf("running: %+v", st)
	}
	if st.Summary() != "loaded, running (pid 4242)" {
		t.Errorf("Summary = %q", st.Summary())
	}

	r.replies = map[string][]reply{"launchctl print": {{out: launchctlPrintStopped}}}
	st, _ = svc.Status(context.Background())
	if !st.Loaded || st.Running || st.PID != 0 || st.Detail != "not running" {
		t.Errorf("stopped: %+v", st)
	}

	// A file written for another binary is out of date.
	moved := testSpec(home)
	moved.Binary = "/usr/local/bin/ferrybox"
	other, _ := New("darwin", moved, r)
	st, _ = other.Status(context.Background())
	if st.UpToDate || !strings.Contains(st.Summary(), "out of date") {
		t.Errorf("moved binary: %+v %q", st, st.Summary())
	}
}

func TestSystemdInstallUninstall(t *testing.T) {
	home := t.TempDir()
	r := &fakeRunner{}
	svc, _ := New("linux", testSpec(home), r)
	if err := svc.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	unit := filepath.Join(home, ".config", "systemd", "user", "ferrybox.service")
	if svc.Path() != unit {
		t.Errorf("Path = %s", svc.Path())
	}
	if got, err := os.ReadFile(unit); err != nil || !bytes.Equal(got, svc.Render()) {
		t.Fatalf("unit not written: %v", err)
	}
	want := "systemctl --user daemon-reload\nsystemctl --user enable ferrybox.service\nsystemctl --user restart ferrybox.service"
	if got := strings.Join(r.calls, "\n"); got != want {
		t.Errorf("install calls:\n%s", got)
	}

	r.calls = nil
	if err := svc.Uninstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unit); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unit still there")
	}
	want = "systemctl --user disable --now ferrybox.service\nsystemctl --user daemon-reload"
	if got := strings.Join(r.calls, "\n"); got != want {
		t.Errorf("uninstall calls:\n%s", got)
	}

	// XDG_CONFIG_HOME moves the unit.
	spec := testSpec(home)
	spec.ConfigHome = filepath.Join(home, "xdg")
	svc, _ = New("linux", spec, r)
	if svc.Path() != filepath.Join(home, "xdg", "systemd", "user", "ferrybox.service") {
		t.Errorf("XDG Path = %s", svc.Path())
	}
}

func TestSystemdInstallFails(t *testing.T) {
	r := &fakeRunner{replies: map[string][]reply{"systemctl --user restart": {{err: errors.New("Failed to connect to bus")}}}}
	svc, _ := New("linux", testSpec(t.TempDir()), r)
	if err := svc.Install(context.Background()); err == nil || !strings.Contains(err.Error(), "restart ferrybox.service") {
		t.Fatalf("err = %v", err)
	}
}

func TestSystemdStatus(t *testing.T) {
	r := &fakeRunner{replies: map[string][]reply{"systemctl --user show": {{out: "LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=777\n"}}}}
	svc, _ := New("linux", testSpec(t.TempDir()), r)
	svc.Install(context.Background())
	st, err := svc.Status(context.Background())
	if err != nil || !st.Installed || !st.UpToDate || !st.Loaded || !st.Running || st.PID != 777 {
		t.Errorf("running: %+v %v", st, err)
	}
	r.replies = map[string][]reply{"systemctl --user show": {{out: "LoadState=loaded\nActiveState=failed\nSubState=failed\nMainPID=0\n"}}}
	st, _ = svc.Status(context.Background())
	if st.Running || st.Summary() != "loaded, not running (failed (failed))" {
		t.Errorf("failed: %+v %q", st, st.Summary())
	}
	r.replies = map[string][]reply{"systemctl --user show": {{out: "LoadState=not-found\nActiveState=inactive\nSubState=dead\nMainPID=0\n"}}}
	st, _ = svc.Status(context.Background())
	if st.Loaded || !strings.HasPrefix(st.Summary(), "installed, not loaded") {
		t.Errorf("not loaded: %+v %q", st, st.Summary())
	}
}

func TestLinger(t *testing.T) {
	r := &fakeRunner{replies: map[string][]reply{"loginctl show-user sam": {{out: "Linger=no\n"}}}}
	if on, err := Linger(context.Background(), r, "sam"); err != nil || on {
		t.Errorf("Linger = %v, %v", on, err)
	}
	r.replies["loginctl show-user sam"] = []reply{{out: "Linger=yes\n"}}
	if on, _ := Linger(context.Background(), r, "sam"); !on {
		t.Error("Linger=yes not read")
	}
}

func TestNewUnsupported(t *testing.T) {
	if _, err := New("windows", Spec{}, &fakeRunner{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("err = %v", err)
	}
}

func TestStableBinary(t *testing.T) {
	exists := func(p string) bool { return p == "/opt/homebrew/bin/ferrybox" }
	for in, want := range map[string]string{
		"/opt/homebrew/Cellar/ferrybox/0.1.0/bin/ferrybox":              "/opt/homebrew/bin/ferrybox",
		"/home/linuxbrew/.linuxbrew/Cellar/ferrybox/0.1.0/bin/ferrybox": "/home/linuxbrew/.linuxbrew/Cellar/ferrybox/0.1.0/bin/ferrybox", // no link: keep
		"/usr/local/bin/ferrybox":                                       "/usr/local/bin/ferrybox",
	} {
		if got, err := StableBinary(in, exists); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"ferrybox", "/var/folders/x/T/go-build123/b001/exe/ferrybox"} {
		if _, err := StableBinary(bad, exists); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
}

func TestStepString(t *testing.T) {
	s := Step{Name: "launchctl", Args: []string{"bootstrap", "gui/501", "/Users/sam/My Agents/x.plist"}}
	if got := s.String(); got != `launchctl bootstrap gui/501 "/Users/sam/My Agents/x.plist"` {
		t.Errorf("String = %s", got)
	}
}

func TestSpecRefusesControlCharacters(t *testing.T) {
	for _, mutate := range []func(*Spec){
		func(s *Spec) { s.Binary = "/usr/bin/ferrybox\nExecStartPre=/bin/sh -c evil" },
		func(s *Spec) { s.Workspace = "/home/sam/ws\r\nUser=root" },
		func(s *Spec) { s.Home = "/home/sam\x00" },
		func(s *Spec) { s.User = "sam\tx" },
		func(s *Spec) { s.ConfigHome = "/x\x7f" },
		func(s *Spec) { s.Workspace = "relative/ws" },
	} {
		spec := testSpec("/home/sam")
		mutate(&spec)
		for _, goos := range []string{"darwin", "linux"} {
			if _, err := New(goos, spec, &fakeRunner{}); err == nil {
				t.Errorf("%s accepted %+v", goos, spec)
			}
		}
	}
}

func TestRelativeXDGConfigHomeIgnored(t *testing.T) {
	spec := testSpec("/home/sam")
	spec.ConfigHome = "relative/config"
	svc, _ := New("linux", spec, &fakeRunner{})
	if svc.Path() != "/home/sam/.config/systemd/user/ferrybox.service" {
		t.Errorf("Path = %s", svc.Path())
	}
}

func TestInstalledWorkspace(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		home := t.TempDir()
		spec := testSpec(home)
		spec.Workspace = filepath.Join(home, `odd & "ws" 100%`)
		svc, _ := New(goos, spec, &fakeRunner{})
		if ws, err := svc.InstalledWorkspace(); err != nil || ws != "" {
			t.Errorf("%s before install: %q %v", goos, ws, err)
		}
		if err := svc.Install(context.Background()); err != nil {
			t.Fatal(err)
		}
		if ws, err := svc.InstalledWorkspace(); err != nil || ws != spec.Workspace {
			t.Errorf("%s: InstalledWorkspace = %q %v, want %q", goos, ws, err, spec.Workspace)
		}
	}
}

func TestCheckBinary(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "ferrybox")
	os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)

	// In a temp folder: refused.
	if err := CheckBinary(bin); err == nil || !strings.Contains(err.Error(), "temporary folder") {
		t.Fatalf("temp binary: %v", err)
	}

	old := TempDirs
	TempDirs = nil
	t.Cleanup(func() { TempDirs = old })
	os.Chmod(dir, 0o755)
	if err := CheckBinary(bin); err != nil {
		t.Errorf("good binary: %v", err)
	}
	// A symlink to it (like Homebrew's bin/ link) is checked through.
	linkDir := filepath.Join(t.TempDir(), "bin")
	os.Mkdir(linkDir, 0o755)
	link := filepath.Join(linkDir, "ferrybox")
	os.Symlink(bin, link)
	if err := CheckBinary(link); err != nil {
		t.Errorf("symlinked binary: %v", err)
	}
	os.Chmod(linkDir, 0o777)
	if err := CheckBinary(link); err == nil || !strings.Contains(err.Error(), "written by other users") {
		t.Errorf("world-writable link folder: %v", err)
	}
	os.Chmod(linkDir, 0o755)
	os.Chmod(bin, 0o775)
	if err := CheckBinary(bin); err == nil {
		t.Error("group-writable binary accepted")
	}
	os.Chmod(bin, 0o755)
	os.Chmod(dir, 0o775)
	if err := CheckBinary(bin); err == nil {
		t.Error("group-writable folder accepted")
	}
	os.Chmod(dir, 0o755)
	os.Chmod(bin, 0o644)
	if err := CheckBinary(bin); err == nil || !strings.Contains(err.Error(), "not an executable") {
		t.Errorf("non-executable: %v", err)
	}
	if err := CheckBinary(filepath.Join(dir, "missing")); err == nil {
		t.Error("missing binary accepted")
	}
}
