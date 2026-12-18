//go:build unix

package sshm

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
)

// After a daemon crash, the next start stops the ssh it left running, and
// only a process whose command line is the recorded one.
func TestReapOrphans(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "fb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ws := daemon.Workspace{Dir: dir}
	d, err := db.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Forwards{SSH: os.Args[0]}
	f := mustParse(t, "web", "L", fmt.Sprintf("%d:localhost:80", freePort(t)))
	orphan := exec.Command(os.Args[0], svc.sshArgs(f)...)
	orphan.Env = append(os.Environ(), "FB_FAKE_SSH=1", "FB_FAKE_SSH_MODE=ok")
	setProcessGroup(orphan)
	if err := orphan.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { orphan.Wait(); close(exited) }()
	t.Cleanup(func() { syscall.Kill(-orphan.Process.Pid, syscall.SIGKILL) })
	st := NewForwardStore(d.DB)
	st.recordProc(ctx, orphan.Process.Pid, 1, strings.Join(orphan.Args, " "))
	// A recorded pid now running something else (here: this test) is left alone.
	st.recordProc(ctx, os.Getpid(), 2, "ssh -N -- elsewhere")
	d.Close()

	dm, err := daemon.Start(ctx, daemon.Options{Workspace: ws, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{svc}})
	if err != nil {
		t.Fatal(err)
	}
	defer dm.Shutdown(ctx)
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("the orphaned ssh was not stopped")
	}
	if procs, _ := svc.store.procs(ctx); len(procs) != 0 {
		t.Errorf("records left: %+v", procs)
	}
}

// A running forward's ssh is recorded, and forgotten when it stops; an ssh
// that ignores SIGTERM is killed.
func TestStopStubbornSSH(t *testing.T) {
	t.Setenv("FB_FAKE_SSH", "1")
	t.Setenv("FB_FAKE_SSH_MODE", "stubborn")
	svc := &Forwards{SSH: os.Args[0], MinBackoff: 50 * time.Millisecond}
	c := forwardsDaemon(t, svc)
	ctx := context.Background()
	port := freePort(t)
	var resp AddForwardResponse
	if err := c.Do(ctx, http.MethodPost, "/v1/forwards", AddForwardRequest{Host: "web", Kind: "L", Spec: fmt.Sprintf("%d:localhost:80", port)}, &resp); err != nil {
		t.Fatal(err)
	}
	waitFor(t, svc, resp.Forward.ID, "connected", func(f ForwardStatus) bool { return f.State == StateConnected })
	procs, _ := svc.store.procs(ctx)
	if len(procs) != 1 || !strings.Contains(procs[0].command, "-- web") {
		t.Fatalf("recorded %+v", procs)
	}
	start := time.Now()
	if err := c.Do(ctx, http.MethodPost, fmt.Sprintf("/v1/forwards/%d/off", resp.Forward.ID), nil, nil); err != nil {
		t.Fatal(err)
	}
	for groupAlive(procs[0].pid) {
		if time.Since(start) > 8*time.Second {
			t.Fatal("a stubborn ssh survived")
		}
		time.Sleep(50 * time.Millisecond)
	}
	waitPortFree(t, port)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if p, _ := svc.store.procs(ctx); len(p) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the record was not dropped")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// With askpass, a forward whose ssh waits on a held question shows
// waiting-for-you, not connected, and gives its login slot to the next
// one; the answer logs it in. The fake ssh runs the real helper, so the
// daemon's check that the asker is its own ssh runs too.
func TestForwardWaitsForAskpass(t *testing.T) {
	e := startAskpass(t, time.Hour)
	serveAskpass(t, e.a)
	e.a.Executable = os.Args[0]
	t.Setenv("FB_FAKE_SSH", "1")
	t.Setenv("FB_FAKE_SSH_MODE", "askpass")
	old := askPoll
	askPoll = 20 * time.Millisecond
	t.Cleanup(func() { askPoll = old })
	// The daemon answers only a helper whose parent is a program named ssh.
	sshBin := filepath.Join(t.TempDir(), "ssh")
	if err := os.Symlink(os.Args[0], sshBin); err != nil {
		t.Fatal(err)
	}
	svc := &Forwards{SSH: sshBin, Askpass: e.a, MaxStarting: 1, ConnectGrace: time.Hour, MinBackoff: time.Hour}
	c := forwardsDaemon(t, svc)
	ctx := context.Background()
	var ids []int64
	for _, h := range []string{"web", "db"} {
		var resp AddForwardResponse
		if err := c.Do(ctx, http.MethodPost, "/v1/forwards", AddForwardRequest{Host: h, Kind: "R", Spec: "9000:localhost:80"}, &resp); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, resp.Forward.ID)
	}
	// Both wait: with one login slot, the second could not have started
	// had the first kept it.
	for _, id := range ids {
		waitFor(t, svc, id, "waiting", func(f ForwardStatus) bool { return f.State == StateWaiting })
	}
	if n := len(e.a.Prompts()); n != 2 {
		t.Fatalf("%d prompts, want 2", n)
	}
	for _, p := range e.a.Prompts() {
		if p.Host == "web" {
			if err := e.a.Answer(p.ID, []byte("pw"), false); err != nil {
				t.Fatal(err)
			}
		}
	}
	waitFor(t, svc, ids[0], "connected", func(f ForwardStatus) bool { return f.State == StateConnected })
	waitFor(t, svc, ids[1], "still waiting", func(f ForwardStatus) bool { return f.State == StateWaiting })
}
