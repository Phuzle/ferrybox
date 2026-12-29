//go:build !windows

package ops

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The host's side of a log, run by this computer's sh with a stand-in
// docker that writes one line and then stays quiet: ten times, the reader
// goes, and each docker logs ends within a few heartbeats (review 118,
// point 7). Nothing connects anywhere.
func TestLogScriptEndsWithTheReader(t *testing.T) {
	dir := t.TempDir()
	fake := "#!/bin/sh\necho $$ > \"$PIDFILE\"\necho '2026-12-29T10:00:00Z hello'\nexec sleep 300\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		pidFile := filepath.Join(dir, "pid"+strconv.Itoa(i))
		argv := logArgv(cid(1), 10, time.Time{})
		argv[len(argv)-1] = "0.2" // a quick heartbeat
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "PIDFILE="+pidFile)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		br := bufio.NewReader(out)
		line, err := br.ReadString('\n')
		for err == nil && line == "\n" { // heartbeats
			line, err = br.ReadString('\n')
		}
		if err != nil || !strings.Contains(line, "hello") {
			t.Fatalf("first line %q, %v", line, err)
		}
		b, _ := os.ReadFile(pidFile)
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if pid == 0 {
			t.Fatal("no pid")
		}
		out.Close() // the login goes
		ended := make(chan error, 1)
		go func() { ended <- cmd.Wait() }()
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("log %d: the script did not end after its reader went", i)
		}
		if syscall.Kill(pid, 0) == nil {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("log %d: docker logs is still running", i)
		}
	}
}
