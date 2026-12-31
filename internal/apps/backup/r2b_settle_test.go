//go:build !windows

package backup

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The swap and settle scripts with stand-in docker and flock (T-122 group b:
// must 6, should 15, 16, the owner file).
func TestR2BSettleScript(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	w := func(n, s string) {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w("docker", "#!/bin/sh\necho \"$*\" >>"+log+"\n[ ! -f "+dir+"/psfails ] || [ \"$1\" != ps ] || exit 1\ncase $1 in ps) echo 'id1 shop_production_v3'; echo 'id2 shop_production_data' ;; esac\n")
	w("flock", "#!/bin/sh\nexit 0\n")
	lock := filepath.Join(dir, "lock")
	env := append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
	run := func(script string, args ...string) (string, error) {
		c := exec.Command("sh", append([]string{"-c", script, "sh"}, args...)...)
		c.Env = env
		out, err := c.CombinedOutput()
		return string(out), err
	}
	read := func(n string) string { b, _ := os.ReadFile(filepath.Join(dir, n)); return string(b) }

	// Killed in the swap: the stopped list stays, its pid is dead.
	out, err := run(quietScript(lock, "", "abc12345"), "shop", "production", "--", "sh", "-c", "kill -9 $PPID; sleep 1")
	time.Sleep(100 * time.Millisecond)
	if !strings.Contains(read(".swap-abc12345.stopped"), "id1") || strings.Contains(read(".swap-abc12345.stopped"), "id2") {
		t.Fatalf("%v %q: stopped list %q", err, out, read(".swap-abc12345.stopped"))
	}
	out, err = run(settleScript(lock, "", "abc12345"))
	if err != nil || !strings.Contains(out, "ferrybox:started") || !strings.Contains(out, "ferrybox:known") || !strings.Contains(read("log"), "start id1") {
		t.Fatalf("settle: %v %q\n%s", err, out, read("log"))
	}
	if _, err := os.Stat(filepath.Join(dir, ".swap-abc12345.stopped")); err == nil {
		t.Error("the stopped list stays")
	}

	// A swap that waits for the lock: pending.
	w(".swap-abc12345", strconv.Itoa(os.Getpid())+"\n") // alive, and ours
	if out, _ := run(settleScript(lock, "", "abc12345")); !strings.Contains(out, "ferrybox:pending") {
		t.Errorf("waiting swap: %q", out)
	}
	os.Remove(filepath.Join(dir, ".swap-abc12345"))

	// docker ps fails: nothing stopped, nothing run.
	w("psfails", "")
	os.Remove(log)
	if out, err := run(quietScript(lock, "", "abc12345"), "shop", "production", "--", "sh", "-c", "echo swapped"); err == nil || strings.Contains(out, "swapped") || strings.Contains(read("log"), "stop") {
		t.Errorf("docker ps failed: %v %q\n%s", err, out, read("log"))
	}
	os.Remove(filepath.Join(dir, "psfails"))

	// Another ferrybox's host (this computer has no owner file of ours).
	if out, _ := run(quietScript(lock, "owner-1", "abc12345"), "shop", "production", "--", "sh", "-c", "echo swapped"); strings.TrimSpace(out) != "ferrybox:owner" {
		t.Errorf("owner: %q", out)
	}
	if out, _ := run(settleScript(lock, "owner-1", "abc12345")); strings.TrimSpace(out) != "ferrybox:owner" {
		t.Errorf("settle owner: %q", out)
	}
}
