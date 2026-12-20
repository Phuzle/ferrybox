package main

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

func TestAWSSSODeleteAndRevert(t *testing.T) {
	cfg, _ := awsFiles(t, testAWSConfig+"\n[profile keep]\nregion = eu-west-1\n", "")
	original, _ := os.ReadFile(cfg)
	oldIn := keysStdin
	t.Cleanup(func() { keysStdin = oldIn })

	// Not running: say so.
	ws := shortTempDir(t)
	if code, _, errOut := runCLI("aws", "sso", "delete", "-workspace", ws, "corp"); code != exitError || !strings.Contains(errOut, "not running") {
		t.Errorf("no daemon: %d %q", code, errOut)
	}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{&aws.Watcher{}}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())

	// ferry-ops gets its credentials from dev, a corp profile: blocked.
	code, _, errOut := runCLI("aws", "sso", "delete", "-workspace", ws, "corp")
	if code != exitError || !strings.Contains(errOut, "cannot be deleted now") || !strings.Contains(errOut, "ferry-ops (source_profile = dev)") {
		t.Fatalf("blocked: %d %q", code, errOut)
	}
	without := strings.Replace(string(original), "source_profile = dev", "source_profile = keep", 1)
	os.WriteFile(cfg, []byte(without), 0o600)

	// Asked, answered no: nothing changes.
	keysStdin = strings.NewReader("n\n")
	code, _, errOut = runCLI("aws", "sso", "delete", "-workspace", ws, "corp")
	if code != exitOK || !strings.Contains(errOut, "removed from") || !strings.Contains(errOut, "Nothing deleted") {
		t.Fatalf("declined: %d %q", code, errOut)
	}
	if got, _ := os.ReadFile(cfg); string(got) != without {
		t.Fatal("declined delete wrote the file")
	}
	code, out, errOut := runCLI("aws", "sso", "delete", "-workspace", ws, "-y", "corp")
	if code != exitOK || !strings.Contains(out, "Deleted SSO session corp and its profiles dev") || !strings.Contains(out, "aws revert ") {
		t.Fatalf("delete: %d %q %q", code, out, errOut)
	}
	got, _ := os.ReadFile(cfg)
	if strings.Contains(string(got), "corp") || strings.Contains(string(got), "[profile dev]") || !strings.Contains(string(got), "[profile keep]") {
		t.Errorf("config after delete:\n%s", got)
	}
	id := out[strings.Index(out, "aws revert ")+len("aws revert "):]
	id = strings.TrimSpace(id)

	code, out, _ = runCLI("aws", "history")
	if code != exitOK || !strings.Contains(out, id) || !strings.Contains(out, "sso.delete") || !strings.Contains(out, "Deleted SSO session corp: removed 1 profile") {
		t.Errorf("history: %d %q", code, out)
	}
	keysStdin = strings.NewReader("y\n")
	code, out, errOut = runCLI("aws", "revert", "-workspace", ws, id)
	if code != exitOK || !strings.Contains(errOut, "Restored SSO session corp") || !strings.Contains(errOut, "Restored profile dev") || !strings.Contains(out, "Reverted: Deleted SSO session corp") {
		t.Fatalf("revert: %d %q %q", code, out, errOut)
	}
	if got, _ := os.ReadFile(cfg); string(got) != without {
		t.Errorf("config after revert:\n%s", got)
	}
	if code, _, errOut := runCLI("aws", "revert", "-workspace", ws, "nope"); code != exitUsage || !strings.Contains(errOut, "not a history entry id") {
		t.Errorf("bad id: %d %q", code, errOut)
	}
}
