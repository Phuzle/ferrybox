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
	for _, want := range []string{"ferrybox " + version + " is running", "workspace  " + dir, "dashboard  http://" + d.HTTPAddr(), "database   core 1"} {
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
