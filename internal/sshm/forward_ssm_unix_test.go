//go:build unix

package sshm

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
)

// A daemon that crashed left a script-based aws running (Homebrew's aws is
// a Python script, so ps shows the interpreter first): the next start
// stops it all the same. The fake here is a #!/bin/sh script.
func TestReapScriptAWS(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "fb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	aws := filepath.Join(dir, "aws")
	// Not exec: the shell stays the process, as python stays for aws.
	os.WriteFile(aws, []byte("#!/bin/sh\nwhile :; do sleep 1; done\n"), 0o755)

	d, err := db.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	f, err := ParseSSMForward("acme-dev", "i-0123456789abcdef0", fmt.Sprintf("%d:db.internal:5432", freePort(t)))
	if err != nil {
		t.Fatal(err)
	}
	svc := &Forwards{AWS: func() string { return aws }}
	svc.defaults()
	orphan := svc.command(f, true) // what the supervisor starts
	setProcessGroup(orphan)
	if err := orphan.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { orphan.Wait(); close(exited) }()
	t.Cleanup(func() { syscall.Kill(-orphan.Process.Pid, syscall.SIGKILL) })
	recorded := strings.Join(orphan.Args, " ") // what runOnce records
	var ps string
	for range 50 { // until the shell runs the script
		if ps = commandOf(ctx, orphan.Process.Pid); strings.HasPrefix(ps, "/bin/sh ") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if ps == recorded || !sameCommand(ps, recorded) {
		t.Fatalf("ps shows %q for %q", ps, recorded)
	}
	NewForwardStore(d.DB).recordProc(ctx, orphan.Process.Pid, 1, recorded)
	d.Close()

	dm, err := daemon.Start(ctx, daemon.Options{Workspace: daemon.Workspace{Dir: dir}, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{&Forwards{AWS: func() string { return aws }}}})
	if err != nil {
		t.Fatal(err)
	}
	defer dm.Shutdown(ctx)
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("the orphaned script aws was not stopped")
	}
}
