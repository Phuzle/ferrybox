package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/setup"
)

// useBrewPaths makes path resolution see a Homebrew install of ferrybox
// 0.1.0 under /opt/homebrew, without touching the real one.
func useBrewPaths(t *testing.T) {
	t.Helper()
	keg := "/opt/homebrew/Cellar/ferrybox/0.1.0/bin/ferrybox"
	links := map[string]string{
		"/opt/homebrew/bin/ferrybox":              keg,
		"/opt/homebrew/bin/fbx":                   keg,
		"/opt/homebrew/opt/ferrybox/bin/ferrybox": keg,
		keg: keg,
	}
	old := binaryPaths
	binaryPaths = setup.Paths{
		Eval: func(p string) (string, error) {
			if r, ok := links[p]; ok {
				return r, nil
			}
			return "", errors.New("no such file")
		},
		Exists: func(p string) bool { _, ok := links[p]; return ok },
	}
	t.Cleanup(func() { binaryPaths = old })
}

// useSelf makes this ferrybox look installed at path (a test binary is in
// the build cache, which setup refuses).
func useSelf(t *testing.T, path string) {
	t.Helper()
	old := selfBinary
	selfBinary = func() (string, error) { return path, nil }
	t.Cleanup(func() { selfBinary = old })
}

// useCheck replaces the binary check: refuse fails it without
// --allow-group-writable, refuseAlways fails it either way.
func useCheck(t *testing.T, refuse, refuseAlways bool, notes ...string) *[]bool {
	t.Helper()
	var allows []bool
	old := checkBinary
	checkBinary = func(path string, allow bool) (setup.CheckResult, error) {
		allows = append(allows, allow)
		switch {
		case refuseAlways:
			return setup.CheckResult{}, errors.New("setup: /x/Cellar belongs to sam (uid 4242), not to you or root")
		case refuse && !allow:
			return setup.CheckResult{}, errors.New("setup: /x/Cellar can be written by the group staff (mode 775); pass --allow-group-writable to accept it")
		case refuse:
			return setup.CheckResult{Warnings: []string{"Warning: /x/Cellar can be written by the group staff"}}, nil
		}
		return setup.CheckResult{Notes: notes}, nil
	}
	t.Cleanup(func() { checkBinary = old })
	return &allows
}

// The report's case: brew install, then setup with no flags. The plist runs
// Homebrew's opt path, which survives brew upgrade and cleanup.
func TestSetupDryRunHomebrewGolden(t *testing.T) {
	useFake(t, "darwin", nil)
	useBrewPaths(t)
	useCheck(t, false, false, "Note: /opt/homebrew/opt and /opt/homebrew/Cellar can be written by the admin group (Homebrew's layout); accepted because you own them and admins can use sudo anyway.")
	ws := shortTempDir(t)
	home, _ := os.UserHomeDir()
	for _, bin := range []string{"/opt/homebrew/bin/ferrybox", "/opt/homebrew/bin/fbx", "/opt/homebrew/Cellar/ferrybox/0.1.0/bin/ferrybox", "/opt/homebrew/opt/ferrybox/bin/ferrybox"} {
		code, out, errOut := runCLI("setup", "--dry-run", "-workspace", ws, "-binary", bin)
		if code != exitOK {
			t.Fatalf("%s: code %d, %q", bin, code, errOut)
		}
		out = strings.NewReplacer(ws, "$WS", home, "$HOME", "gui/"+strconv.Itoa(os.Getuid()), "gui/$UID").Replace(out)
		if bin == "/opt/homebrew/opt/ferrybox/bin/ferrybox" {
			if strings.Contains(out, "Using ") {
				t.Errorf("opt path given: says Using\n%s", out)
			}
			continue
		}
		golden := filepath.Join("testdata", "setup-dry-run-homebrew.txt")
		if os.Getenv("UPDATE_GOLDEN") != "" {
			os.MkdirAll("testdata", 0o755)
			os.WriteFile(golden, []byte(out), 0o644)
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("%v (UPDATE_GOLDEN=1 go test ./cmd/ferrybox -run Golden writes it)", err)
		}
		if out != string(want) {
			t.Errorf("%s: dry run differs from %s:\n--- got\n%s\n--- want\n%s", bin, golden, out, want)
		}
	}
}

func TestSetupAllowGroupWritable(t *testing.T) {
	useFake(t, "darwin", nil)
	allows := useCheck(t, true, false)
	ws := shortTempDir(t)
	code, _, errOut := runCLI("setup", "--dry-run", "-workspace", ws, "-binary", "/usr/local/bin/ferrybox")
	if code != exitError || !strings.Contains(errOut, "/x/Cellar can be written by the group staff") || !strings.Contains(errOut, "--allow-group-writable") {
		t.Errorf("no flag: %d %q", code, errOut)
	}
	code, out, errOut := runCLI("setup", "--dry-run", "--allow-group-writable", "-workspace", ws, "-binary", "/usr/local/bin/ferrybox")
	if code != exitOK || !strings.Contains(errOut, "Warning: /x/Cellar") || !strings.Contains(out, "Would write") {
		t.Errorf("flag: %d %q\n%s", code, errOut, out)
	}
	if len(*allows) != 2 || (*allows)[0] || !(*allows)[1] {
		t.Errorf("check called with %v", *allows)
	}
}

func TestDoctorSetupAdvice(t *testing.T) {
	for _, c := range []struct {
		name                 string
		refuse, refuseAlways bool
		line, fix            string
	}{
		{"accepted", false, false, "", "→ ferrybox setup --service-only\n"},
		{"group-writable", true, false, "warn  service binary: /x/Cellar can be written by the group staff", "→ ferrybox setup --service-only --allow-group-writable\n"},
		{"another user's", false, true, "fail  service binary: /x/Cellar belongs to sam", "→ fix the service binary's folders (above), then ferrybox setup --service-only\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			useFake(t, "darwin", nil)
			useSelf(t, "/usr/local/bin/ferrybox")
			useCheck(t, c.refuse, c.refuseAlways)
			missing := filepath.Join(shortTempDir(t), "nope")
			_, out, _ := runCLI("doctor", "-workspace", missing)
			for _, what := range []string{"workspace " + missing + " does not exist", "daemon is not running", "launchd service " + setup.LaunchdLabel + ": not installed"} {
				i := strings.Index(out, what)
				if i < 0 || !strings.HasPrefix(out[i+len(what):], "\n      "+c.fix) {
					t.Errorf("%q not followed by %q:\n%s", what, c.fix, out)
				}
			}
			if c.line != "" && !strings.Contains(out, c.line) {
				t.Errorf("no %q:\n%s", c.line, out)
			}
			if c.line == "" && strings.Contains(out, "service binary") {
				t.Errorf("binary line for an accepted binary:\n%s", out)
			}
		})
	}
}

// doctor flags a service whose file runs a binary that is gone, or a
// Homebrew path other than the opt path.
func TestDoctorStaleServiceBinary(t *testing.T) {
	useBrewPaths(t)
	useSelf(t, "/opt/homebrew/opt/ferrybox/bin/ferrybox")
	for _, c := range []struct {
		binary, want string
	}{
		{"/opt/homebrew/Cellar/ferrybox/0.0.9/bin/ferrybox", "fail  launchd service " + setup.LaunchdLabel + " runs /opt/homebrew/Cellar/ferrybox/0.0.9/bin/ferrybox, which no longer exists"},
		{"/opt/homebrew/bin/ferrybox", "warn  launchd service " + setup.LaunchdLabel + " runs /opt/homebrew/bin/ferrybox, not Homebrew's opt path /opt/homebrew/opt/ferrybox/bin/ferrybox, so brew upgrade or brew cleanup can break it"},
		{"/opt/homebrew/opt/ferrybox/bin/ferrybox", ""},
	} {
		useFake(t, "darwin", nil)
		ws := shortTempDir(t)
		// Write the service file as an older setup would have (the runner
		// is fake: nothing is loaded).
		home, _ := os.UserHomeDir()
		svc, err := setup.New("darwin", setup.Spec{Binary: c.binary, Workspace: ws, Home: home, UID: os.Getuid(), User: "sam", Namespace: serviceNamespace()}, serviceRunner)
		if err != nil {
			t.Fatal(err)
		}
		os.MkdirAll(filepath.Dir(svc.Path()), 0o755)
		if err := os.WriteFile(svc.Path(), svc.Render(), 0o644); err != nil {
			t.Fatal(err)
		}
		_, out, _ := runCLI("doctor", "-workspace", ws)
		switch {
		case c.want == "" && strings.Contains(out, " runs /"):
			t.Errorf("%s: flagged:\n%s", c.binary, out)
		case c.want != "" && !strings.Contains(out, c.want+"\n      → ferrybox setup --service-only\n"):
			t.Errorf("%s: no %q:\n%s", c.binary, c.want, out)
		}
		if c.want != "" && strings.Contains(out, "runs a different binary or workspace") {
			t.Errorf("%s: said twice:\n%s", c.binary, out)
		}
		os.Remove(svc.Path())
	}
}
