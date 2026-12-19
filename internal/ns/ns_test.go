package ns

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestValid(t *testing.T) {
	for _, ok := range []string{"ferrybox", "ferrybox-dev", "ferrybox-a1", "ferrybox-a-b-c", "ferrybox-" + strings.Repeat("x", MaxLen-9)} {
		if err := Valid(ok); err != nil {
			t.Errorf("Valid(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", "ferry", "ferrybox-", "ferrybox--dev", "ferrybox-Dev", "ferrybox_dev", "ferryboxdev", "x-ferrybox", "ferrybox-dev/..", "ferrybox-a b", "ferrybox-" + strings.Repeat("x", MaxLen-8)} {
		if err := Valid(bad); err == nil {
			t.Errorf("Valid(%q) = nil", bad)
		} else if !strings.Contains(err.Error(), Env) {
			t.Errorf("Valid(%q) = %v, want it to name %s", bad, err, Env)
		}
	}
}

func TestName(t *testing.T) {
	if buildDefault != Dev {
		t.Fatalf("a test build's default is %q, want %q", buildDefault, Dev)
	}
	t.Setenv(Env, "")
	os.Unsetenv(Env)
	if Name() != Dev || Overridden() || DevAsRelease() || Warning() != "" || Check() != nil {
		t.Errorf("unset: Name %q Overridden %v DevAsRelease %v Check %v", Name(), Overridden(), DevAsRelease(), Check())
	}
	t.Setenv(Env, "ferrybox-x")
	if Name() != "ferrybox-x" || !Overridden() || DevAsRelease() || Check() != nil {
		t.Errorf("ferrybox-x: Name %q Overridden %v", Name(), Overridden())
	}
	t.Setenv(Env, Release)
	if Name() != Release || !Overridden() || !DevAsRelease() || !strings.Contains(Warning(), "WARNING") {
		t.Errorf("ferrybox in a dev build: Name %q DevAsRelease %v Warning %q", Name(), DevAsRelease(), Warning())
	}
	t.Setenv(Env, "Ferrybox")
	if Check() == nil || Name() != Dev {
		t.Errorf("invalid: Check %v Name %q", Check(), Name())
	}
	t.Setenv(Env, "")
	if Check() == nil {
		t.Error("an empty namespace passed Check")
	}

	old := buildDefault
	t.Cleanup(func() { buildDefault = old })
	buildDefault = Release
	os.Unsetenv(Env)
	if Name() != Release || DevAsRelease() || Warning() != "" {
		t.Errorf("release build: Name %q DevAsRelease %v", Name(), DevAsRelease())
	}
	t.Setenv(Env, Dev)
	if Name() != Dev || !Overridden() || DevAsRelease() {
		t.Errorf("release build as ferrybox-dev: Name %q", Name())
	}
}

func TestDerived(t *testing.T) {
	for _, c := range []struct {
		name, label, title, cookie string
		http, push                 int
	}{
		{Release, "dev.phuzle.ferrybox", "ferrybox", "ferrybox_session", 7319, 7320},
		{Dev, "dev.phuzle.ferrybox-dev", "ferrybox (dev)", "ferrybox-dev_session", 7419, 7420},
	} {
		h, p := PortsFor(c.name)
		if Label(c.name) != c.label || Title(c.name) != c.title || CookieName(c.name) != c.cookie || h != c.http || p != c.push {
			t.Errorf("%s: label %q title %q cookie %q ports %d %d", c.name, Label(c.name), Title(c.name), CookieName(c.name), h, p)
		}
	}
	if Title("ferrybox-a-b") != "ferrybox (a-b)" {
		t.Errorf("Title(ferrybox-a-b) = %q", Title("ferrybox-a-b"))
	}
	for _, n := range []string{"ferrybox-a", "ferrybox-b", "ferrybox-test", "ferrybox-x1"} {
		h, p := PortsFor(n)
		h2, _ := PortsFor(n)
		if h != h2 || p != h+1 || h < 7500 || p > 7999 || h%2 != 0 {
			t.Errorf("PortsFor(%s) = %d, %d", n, h, p)
		}
	}
}

// TestDevBuild checks that a plain go build, without the release ldflags,
// reports the ferrybox-dev namespace.
func TestDevBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	bin := filepath.Join(t.TempDir(), "ferrybox")
	build := exec.Command("go", "build", "-o", bin, "github.com/Phuzle/ferrybox/cmd/ferrybox")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, "version")
	cmd.Env = withoutNamespace(os.Environ())
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "namespace "+Dev) {
		t.Fatalf("ferrybox version: %v\n%s", err, out)
	}
}

func withoutNamespace(env []string) []string {
	var out []string
	for _, e := range env {
		if !strings.HasPrefix(e, Env+"=") {
			out = append(out, e)
		}
	}
	return out
}
