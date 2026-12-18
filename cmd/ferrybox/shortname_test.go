package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestProgName(t *testing.T) {
	for in, want := range map[string]string{
		"/usr/local/bin/fbx":      "fbx",
		"fbx":                     "fbx",
		`C:\bin\fbx.exe`:          "fbx",
		"/usr/local/bin/ferrybox": "ferrybox",
		"./ferrybox-dev":          "ferrybox",
		"/tmp/go-build1/main":     "ferrybox",
		"":                        "ferrybox",
	} {
		if runtime.GOOS != "windows" && strings.Contains(in, `\`) {
			in = strings.ReplaceAll(in, `\`, "/")
		}
		if got := progName(in); got != want {
			t.Errorf("progName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestRunAsFbx builds ferrybox and runs it through a symlink named fbx: what
// it says uses fbx, and anything that runs ferrybox itself (the service
// file, a terminal window's command) names the real binary, never the link.
func TestRunAsFbx(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	if testing.Short() {
		t.Skip("builds the binary")
	}
	binDir, linkDir, home := t.TempDir(), t.TempDir(), t.TempDir()
	// Compare resolved paths: on macOS the temp folder is behind /var -> /private/var.
	binDir, _ = filepath.EvalSymlinks(binDir)
	bin := filepath.Join(binDir, "ferrybox")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	fbx := filepath.Join(linkDir, "fbx")
	if err := os.Symlink(bin, fbx); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(home, "ws")

	run := func(t *testing.T, args ...string) (string, string, int) {
		t.Helper()
		cmd := exec.CommandContext(ctx, fbx, args...)
		cmd.Env = []string{
			"HOME=" + home,
			"PATH=" + linkDir + string(os.PathListSeparator) + "/usr/bin:/bin",
			"USER=fbxtest",
			"FERRYBOX_SECRET_STORE=file",
		}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return stdout.String(), stderr.String(), code
	}

	t.Run("messages say fbx", func(t *testing.T) {
		for _, c := range []struct {
			args []string
			want string
		}{
			{[]string{"nope"}, "fbx: unknown command \"nope\""},
			{[]string{"nope"}, "Usage: fbx <command> [flags]"},
			{[]string{"keys", "nope"}, "fbx keys: unknown command"},
			{[]string{"hosts", "-h"}, "Usage: fbx hosts"},
			{[]string{"status", "extra"}, "fbx status: unexpected argument"},
			{[]string{"setup", "-no-such-flag"}, "Usage of fbx setup:"},
		} {
			stdout, stderr, _ := run(t, c.args...)
			if !strings.Contains(stdout+stderr, c.want) {
				t.Errorf("fbx %s: want %q in\n%s%s", strings.Join(c.args, " "), c.want, stdout, stderr)
			}
			if strings.Contains(stdout+stderr, "ferrybox "+c.args[0]+":") {
				t.Errorf("fbx %s still says ferrybox:\n%s", strings.Join(c.args, " "), stderr)
			}
		}
	})

	t.Run("service file runs the real binary", func(t *testing.T) {
		if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
			t.Skip("no service on this OS")
		}
		// The test binary lives in a temp folder, which setup refuses for a
		// service; the refusal names the path the service would run, so it
		// must be the real binary, not the fbx link.
		stdout, stderr, code := run(t, "setup", "--service-only", "--dry-run", "-workspace", ws)
		out := stdout + stderr
		if code == 0 && !strings.Contains(stdout, bin) {
			t.Errorf("service file does not run %s:\n%s", bin, out)
		}
		if code != 0 && !strings.Contains(stderr, bin+" is in a temporary folder") {
			t.Errorf("exit %d, want the temp-folder refusal for %s:\n%s", code, bin, out)
		}
		if strings.Contains(out, fbx) || strings.Contains(out, "/fbx") {
			t.Errorf("setup names the fbx link:\n%s", out)
		}
	})

	t.Run("terminal command runs the real binary", func(t *testing.T) {
		stdout, stderr, code := run(t, "ssh", "-in", "print", "-workspace", ws, "nas")
		if code != 0 {
			t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
		}
		if !strings.HasPrefix(strings.TrimSpace(stdout), bin+" ssh") && !strings.HasPrefix(strings.TrimSpace(stdout), "'"+bin+"' ssh") {
			t.Errorf("printed command = %q, want it to start with %s ssh", stdout, bin)
		}
	})

	t.Run("setup -link-fbx", func(t *testing.T) {
		// fbx is already on PATH and runs this ferrybox: nothing to do.
		stdout, stderr, code := run(t, "setup", "-link-fbx")
		if code != 0 || !strings.Contains(stdout, "already runs this ferrybox") {
			t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
		}
		if _, err := os.Lstat(filepath.Join(binDir, "fbx")); err == nil {
			t.Fatal("a second fbx was made next to the binary")
		}
		// Run as ferrybox with no fbx on PATH: the link goes next to the binary.
		cmd := exec.CommandContext(ctx, bin, "setup", "-link-fbx")
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got, _ := os.Readlink(filepath.Join(binDir, "fbx")); got != "ferrybox" {
			t.Fatalf("link = %q, want ferrybox\n%s", got, out)
		}
		// A file named fbx that is not ferrybox is left alone.
		other := filepath.Join(t.TempDir(), "ferrybox")
		if err := os.Link(bin, other); err != nil {
			if err := os.WriteFile(other, nil, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		taken := filepath.Join(filepath.Dir(other), "fbx")
		if err := os.WriteFile(taken, []byte("mine"), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd = exec.CommandContext(ctx, bin, "setup", "-link-fbx", "-binary", other)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		out, err = cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "Nothing was changed") {
			t.Fatalf("%v\n%s", err, out)
		}
		if b, _ := os.ReadFile(taken); string(b) != "mine" {
			t.Fatalf("fbx was overwritten: %q", b)
		}
	})
}
