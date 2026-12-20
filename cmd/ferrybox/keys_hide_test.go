package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/keys"
)

func TestKeysHide(t *testing.T) {
	home, _ := keysEnv(t)
	mustRun(t, "keys", "new", "laptop")
	mustRun(t, "keys", "new", "work")
	// An org-managed key: only its .pub sits in ~/.ssh.
	g, err := keys.Generate(nil, keys.Ed25519, 0, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	if err := os.WriteFile(filepath.Join(home, ".ssh", "org_managed.pub"), []byte(keys.AuthorizedLine(g.Pub, "it@org")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	agentFP := "SHA256:AbCdEfGhIjKlMnOpQrStUvWxYz0123456789+/AbCdE"

	if out := mustRun(t, "keys", "hide", "laptop", "org_managed.pub", agentFP); strings.Count(out, "Hid ") != 3 || !strings.Contains(out, "still works") {
		t.Errorf("hide output:\n%s", out)
	}
	// ls leaves them out and says so; -all lists them, marked.
	out := mustRun(t, "keys", "ls")
	if strings.Contains(out, "laptop") || strings.Contains(out, "org_managed") || !strings.Contains(out, "work") ||
		!strings.Contains(out, "2 keys hidden") || !strings.Contains(out, "ls -all") {
		t.Errorf("ls:\n%s", out)
	}
	out = mustRun(t, "keys", "ls", "-all")
	for _, want := range []string{"laptop (hidden)", "work", "org_managed.pub (public only) (hidden)", agentFP} {
		if !strings.Contains(out, want) {
			t.Errorf("ls -all lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(mustRun(t, "keys", "ls", "--all"), "laptop (hidden)") == false {
		t.Error("--all is not -all")
	}
	var listed struct {
		Keys   []keys.Key       `json:"keys"`
		SSHDir []keys.FoundKey  `json:"ssh_dir"`
		Hidden []keys.HiddenKey `json:"hidden"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "keys", "ls", "-json")), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Keys) != 1 || listed.Keys[0].Name != "work" || len(listed.SSHDir) != 0 || listed.Hidden != nil {
		t.Errorf("ls -json: %+v", listed)
	}
	if err := json.Unmarshal([]byte(mustRun(t, "keys", "ls", "-json", "-all")), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Keys) != 2 || len(listed.SSHDir) != 1 || !listed.SSHDir[0].Hidden || len(listed.Hidden) != 3 {
		t.Errorf("ls -json -all: %+v", listed)
	}
	if out := mustRun(t, "keys", "show", "laptop"); !strings.Contains(out, "Hidden:") || !strings.Contains(out, "unhide laptop") {
		t.Errorf("show hidden:\n%s", out)
	}
	// Still usable: pub works on a hidden key.
	mustRun(t, "keys", "pub", "laptop")

	// unhide; again is an error; unknown is an error; no argument is usage.
	if out := mustRun(t, "keys", "unhide", "laptop", agentFP); strings.Count(out, "Showing ") != 2 {
		t.Errorf("unhide output:\n%s", out)
	}
	if code, _, errOut := runCLI("keys", "unhide", "laptop"); code != exitError || !strings.Contains(errOut, "not hidden") {
		t.Errorf("unhide twice: %d %s", code, errOut)
	}
	if code, _, _ := runCLI("keys", "hide", "nope"); code != exitError {
		t.Errorf("hide unknown: %d", code)
	}
	if code, _, _ := runCLI("keys", "hide"); code != exitUsage {
		t.Errorf("hide with no key: %d", code)
	}
	if out := mustRun(t, "keys", "ls"); !strings.Contains(out, "laptop") || !strings.Contains(out, "1 key hidden") {
		t.Errorf("ls after unhide:\n%s", out)
	}
}
