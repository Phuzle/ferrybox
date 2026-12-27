//go:build unix

package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// What ferrybox starts to stop Colima goes on when ferrybox ends.
func TestDetached(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	ctx, cancel := context.WithCancel(context.Background())
	pid := 0
	err := runDetached(ctx, detached{name: "/bin/sh", args: []string{"-c", "echo $A; sleep 0.3; echo end"}, env: []string{"A=begin", "PATH=/bin:/usr/bin"}, log: log,
		started: func(p int) { pid = p; cancel() }})
	if !errors.Is(err, errStillRuns) {
		t.Fatal(err)
	}
	if group, err := syscall.Getpgid(pid); err != nil || group != pid {
		t.Errorf("it is in the group %d, %v: what ends ferrybox ends it too", group, err)
	}
	until(t, "its end", func() bool { b, _ := os.ReadFile(log); return strings.TrimSpace(string(b)) == "begin\nend" })
	err = runDetached(short(t), detached{name: "/bin/sh", args: []string{"-c", "exit 3"}, log: log})
	if err == nil || errors.Is(err, errStillRuns) {
		t.Errorf("err = %v", err)
	}
}
