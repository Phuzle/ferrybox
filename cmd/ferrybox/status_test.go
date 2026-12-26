package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

// shortTempDir keeps the socket path under the 104-byte limit (t.TempDir
// can be too long on macOS).
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "fb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestStatusNotRunning(t *testing.T) {
	dir := shortTempDir(t)
	code, out, errOut := runCLI("status", "-workspace", dir)
	if code != exitError || out != "" || !strings.Contains(errOut, "ferrybox is not running") || !strings.Contains(errOut, dir) {
		t.Errorf("code %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestStatusRunning(t *testing.T) {
	dir := shortTempDir(t)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: dir}, HTTPAddr: "127.0.0.1:0", Version: version})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())

	code, out, errOut := runCLI("status", "-workspace", dir)
	if code != exitOK {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	for _, want := range []string{"ferrybox " + version + " is running", "workspace  " + dir, "dashboard  http://" + d.HTTPAddr(), "database   ", "core 1"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q:\n%s", want, out)
		}
	}

	// The environment variable picks the workspace when there is no flag.
	t.Setenv(daemon.WorkspaceEnv, dir)
	code, out, _ = runCLI("status", "-json")
	var st api.Status
	if code != exitOK || json.Unmarshal([]byte(out), &st) != nil || st.Workspace != dir || st.PID != os.Getpid() {
		t.Errorf("-json: code %d, %q", code, out)
	}
}

func TestServeRejectsBadFlags(t *testing.T) {
	if code, _, _ := runCLI("serve", "extra"); code != exitUsage {
		t.Errorf("serve extra: code %d", code)
	}
	if code, _, errOut := runCLI("serve", "-workspace", shortTempDir(t), "-http", "0.0.0.0:0"); code != exitError || !strings.Contains(errOut, "loopback") {
		t.Errorf("non-loopback: code %d, %q", code, errOut)
	}
}

// When setup would only pass the binary check with --allow-group-writable,
// the hint of a daemon that is not running says so (as doctor does); when
// nothing gets past it, it says what to fix instead of a setup that fails.
func TestStatusNotRunningSetupHint(t *testing.T) {
	useSelf(t, "/x/bin/ferrybox")
	for _, tc := range []struct {
		name           string
		refuse, always bool
		want, dontWant []string
	}{
		{"fine", false, false, []string{"Start it with: " + prog + " setup --service-only (background service)"}, []string{"--allow-group-writable"}},
		{"group writable", true, false, []string{"can be written by the group staff", "Start it with: " + prog + " setup --service-only --allow-group-writable"}, nil},
		{"refused", true, true, []string{"belongs to sam", "Fix that, then run: " + prog + " setup --service-only"}, []string{"--allow-group-writable"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useCheck(t, tc.refuse, tc.always)
			dir := shortTempDir(t)
			code, _, errOut := runCLI("status", "-workspace", dir)
			if code != exitError {
				t.Fatalf("code %d, stderr %q", code, errOut)
			}
			for _, w := range tc.want {
				if !strings.Contains(errOut, w) {
					t.Errorf("stderr missing %q:\n%s", w, errOut)
				}
			}
			for _, w := range tc.dontWant {
				if strings.Contains(errOut, w) {
					t.Errorf("stderr has %q:\n%s", w, errOut)
				}
			}
		})
	}
}
