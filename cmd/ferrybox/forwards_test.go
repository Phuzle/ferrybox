package main

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// TestForwardsOffline runs the CLI with no daemon: it edits the database.
func TestForwardsOffline(t *testing.T) {
	ws := shortTempDir(t)
	cli := func(args ...string) (int, string, string) {
		return runCLI(append([]string{"forwards", "-workspace", ws}, args...)...)
	}
	if code, out, errOut := cli("ls"); code != exitOK || !strings.Contains(out, "No saved forwards") {
		t.Fatalf("empty ls: %d %q %q", code, out, errOut)
	}
	code, out, errOut := cli("add", "web", "-L", "18080:localhost:80")
	if code != exitOK || !strings.Contains(out, "Saved forward 1: web -L 18080:localhost:80") || !strings.Contains(out, "not running") {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	if code, _, errOut := cli("add", "db", "-D", "0.0.0.0:18090"); code != exitError || !strings.Contains(errOut, "-public") {
		t.Errorf("an exposed bind without -public: %d %q", code, errOut)
	}
	if code, out, errOut := cli("add", "db", "-D", "0.0.0.0:18090", "-public", "-off"); code != exitOK || !strings.Contains(out, "Saved forward") {
		t.Fatalf("with -public: %d %q %q", code, out, errOut)
	}
	if _, out, _ := cli("ls"); !strings.Contains(out, "-D 0.0.0.0:18090 (public)") {
		t.Errorf("ls does not show public: %q", out)
	}
	if code, _, _ := cli("rm", "2"); code != exitOK {
		t.Fatal("rm the public one")
	}
	if code, _, errOut := cli("add", "-D", "18080", "db"); code != exitError || !strings.Contains(errOut, "saved forward") {
		t.Errorf("conflicting add: %d %q", code, errOut)
	}
	if code, out, _ := cli("add", "-R", "9000:localhost:3000", "-off", "db"); code != exitOK || !strings.Contains(out, "Saved forward 2") {
		t.Errorf("add with the host last: %d %q", code, out)
	}
	code, out, _ = cli("ls", "-json")
	var list []sshm.ForwardStatus
	if err := json.Unmarshal([]byte(out), &list); code != exitOK || err != nil || len(list) != 2 ||
		list[0].State != sshm.StateNotRunning || list[1].State != sshm.StateOff {
		t.Fatalf("ls -json: %q %v", out, err)
	}
	if code, out, _ := cli("off", "1"); code != exitOK || !strings.Contains(out, "is off") {
		t.Errorf("off: %d %q", code, out)
	}
	// The log is read from the database; nothing has run yet.
	if code, out, errOut := cli("log", "1", "-f"); code != exitOK || !strings.Contains(out, "nothing in its log yet") || !strings.Contains(errOut, "not running") {
		t.Errorf("offline log: %d %q %q", code, out, errOut)
	}
	if code, _, errOut := cli("log", "7"); code != exitError || !strings.Contains(errOut, "no such forward") {
		t.Errorf("offline log 7: %d %q", code, errOut)
	}
	if code, out, _ := cli("rm", "2"); code != exitOK || !strings.Contains(out, "Deleted forward 2") {
		t.Errorf("rm: %d %q", code, out)
	}
	if code, _, errOut := cli("rm", "2"); code != exitError || !strings.Contains(errOut, "no such forward") {
		t.Errorf("rm again: %d %q", code, errOut)
	}
	for _, args := range [][]string{{}, {"frob"}, {"add", "web"}, {"add", "web", "-L", "1:a:1", "-D", "2"}, {"add", "-L", "1:a:1"},
		{"rm"}, {"rm", "x"}, {"on", "1", "2"}, {"ls", "x"}} {
		if code, _, _ := cli(args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
	if code, _, errOut := cli("add", "web", "-L", "nope"); code != exitError || !strings.Contains(errOut, "takes") {
		t.Errorf("bad spec: %d %q", code, errOut)
	}
}

// TestForwardsOnline runs the CLI against a daemon whose "ssh" always fails.
func TestForwardsOnline(t *testing.T) {
	falseBin, err := exec.LookPath("false")
	if err != nil {
		t.Skip("no false")
	}
	ws := shortTempDir(t)
	svc := &sshm.Forwards{SSH: falseBin, MinBackoff: 20 * time.Millisecond, MaxBackoff: 50 * time.Millisecond}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{svc}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	cli := func(args ...string) (int, string, string) {
		return runCLI(append([]string{"forwards", "-workspace", ws}, args...)...)
	}
	code, out, errOut := cli("add", "web", "-D", "127.0.0.1:18181")
	if code != exitOK || !strings.Contains(out, "Saved forward 1: web -D 127.0.0.1:18181") || strings.Contains(out, "not running") {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, out, _ = cli("ls")
		if strings.Contains(out, "retrying") && strings.Contains(out, "exit status 1") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ls never showed the failure: %q", out)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(out, "ID") || !strings.Contains(out, "LAST ERROR") {
		t.Errorf("ls header: %q", out)
	}
	if code, out, _ := cli("off", "1"); code != exitOK || !strings.Contains(out, "is off: off") {
		t.Errorf("off: %d %q", code, out)
	}
	if code, _, errOut := cli("add", "db", "-D", "18181"); code != exitError || !strings.Contains(errOut, "saved forward") {
		t.Errorf("conflict through the daemon: %d %q", code, errOut)
	}
	if code, _, errOut := cli("on", "9"); code != exitError || !strings.Contains(errOut, "no such forward") {
		t.Errorf("on 9: %d %q", code, errOut)
	}
	// Its log: ferrybox's lines and ssh's failures, oldest first. The
	// stopped runner writes its last line just after `off` answers.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		code, out, errOut = cli("log", "1")
		if strings.Contains(out, "Stopped: switched off") || time.Now().After(deadline) {
			break
		}
	}
	if code != exitOK || !strings.Contains(out, "ferrybox  Starting -D 127.0.0.1:18181 through web") ||
		!strings.Contains(out, "ferrybox  Could not connect: exit status 1") || !strings.Contains(out, "Stopped: switched off from the CLI") {
		t.Errorf("log: %d %q %q", code, out, errOut)
	}
	if code, out, _ := cli("log", "-n", "1", "-json", "1"); code != exitOK || strings.Count(out, "\n") != 1 || !strings.Contains(out, `"stream":"ferrybox"`) {
		t.Errorf("log -n 1 -json: %d %q", code, out)
	}
	// -f prints what comes after: here, the forward switched on again, and
	// ends by itself once it is switched off again (T-78), well before
	// the follow's own timeout.
	oldPoll, oldCtx := logPoll, logFollowContext
	logPoll = 20 * time.Millisecond
	logFollowContext = func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 20*time.Second)
	}
	defer func() { logPoll, logFollowContext = oldPoll, oldCtx }()
	sock := api.NewSocketClient(daemon.Workspace{Dir: ws}.SocketPath())
	go func() {
		time.Sleep(200 * time.Millisecond)
		sock.Do(context.Background(), "POST", "/v1/forwards/1/on", nil, nil)
		time.Sleep(300 * time.Millisecond)
		sock.Do(context.Background(), "POST", "/v1/forwards/1/off", nil, nil)
	}()
	start := time.Now()
	code, out, errOut = cli("log", "1", "-f", "-n", "1")
	if code != exitOK || strings.Count(out, "Stopped: switched off") != 2 || !strings.Contains(out, "Starting -D 127.0.0.1:18181") ||
		!strings.HasSuffix(out, "tunnel closed\n") || !strings.Contains(errOut, "Forward 1 is off: waiting") {
		t.Errorf("log -f: %d %q %q", code, out, errOut)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("log -f did not end when the forward was switched off (%s)", took)
	}
	// The log route says whether the forward is on.
	var lr sshm.LogResponse
	if err := sock.Do(context.Background(), "GET", "/v1/forwards/1/log?limit=1", nil, &lr); err != nil || lr.Enabled == nil || *lr.Enabled {
		t.Errorf("log route enabled: %+v %v", lr, err)
	}
	for _, args := range [][]string{{"log"}, {"log", "x"}, {"log", "1", "2"}, {"log", "-n", "0", "1"}, {"log", "1", "-n", "9999"}} {
		if code, _, _ := cli(args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
	if code, _, errOut := cli("log", "9"); code != exitError || !strings.Contains(errOut, "no such forward") {
		t.Errorf("log 9: %d %q", code, errOut)
	}
	if code, out, _ := cli("rm", "1"); code != exitOK || !strings.Contains(out, "Deleted") {
		t.Errorf("rm: %d %q", code, out)
	}
}
