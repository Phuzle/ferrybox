//go:build unix

package sqlitecheck

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

// A daemon that was started with a low priority still checks databases.
func TestLowPriorityAlready(t *testing.T) {
	nice, err := exec.LookPath("nice")
	if err != nil {
		t.Skip(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	k := &Checker{Program: nice, Args: []string{"-n", "15", exe, Command}}
	r, err := k.Run(t.Context(), made(t, `CREATE TABLE a (b)`), time.Minute)
	if err != nil || r.Status != OK {
		t.Fatalf("%+v, %v", r, err)
	}
}
