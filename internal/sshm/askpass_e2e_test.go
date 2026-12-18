package sshm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
)

// buildFerrybox builds the ferrybox command, which is the askpass helper.
func buildFerrybox(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "ferrybox")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, "github.com/Phuzle/ferrybox/cmd/ferrybox").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// TestAskpassPasswordLoginEndToEnd: the system ssh, with the environment
// Askpass.Env gives the daemon's ssh runs, logs in to a password-only user
// on a real sshd. ssh runs the real ferrybox binary as SSH_ASKPASS; the
// question is held until answered (as `ferrybox prompts answer` does), then
// a saved password logs in without asking, and a wrong saved one is not
// retried: the question is held again, and a dismissal fails the ssh.
func TestAskpassPasswordLoginEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	pwb := make([]byte, 12)
	rand.Read(pwb)
	password := "pw-" + hex.EncodeToString(pwb)
	srv := sshdtest.StartWith(t, sshdtest.Options{User: "alice", Password: password})
	knownHosts := srv.KnownHosts(t)

	e := startAskpass(t, time.Hour)
	e.a.Executable = buildFerrybox(t)
	serveAskpass(t, e.a)

	home := t.TempDir() // ssh must not read the real ~/.ssh/config
	ssh := func() *exec.Cmd {
		cmd := exec.Command("ssh", "-F", "/dev/null", "-p", srv.Port,
			"-o", "UserKnownHostsFile="+knownHosts, "-o", "StrictHostKeyChecking=yes",
			"-o", "PubkeyAuthentication=no", "-o", "PreferredAuthentications=password", "-o", "IdentityAgent=none",
			"-o", "ConnectTimeout=20", "--", "alice@127.0.0.1", "echo ferrybox-askpass-ok")
		var env []string
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "SSH_AUTH_SOCK=") && !strings.HasPrefix(kv, "HOME=") && !strings.HasPrefix(kv, "DISPLAY=") {
				env = append(env, kv)
			}
		}
		cmd.Env = append(append(env, "HOME="+home), e.a.Env("e2e", "test")...)
		return cmd
	}
	type result struct {
		out string
		err error
	}
	start := func() chan result {
		done := make(chan result, 1)
		cmd := ssh()
		go func() {
			out, err := cmd.CombinedOutput()
			done <- result{string(out), err}
		}()
		return done
	}
	waitPrompt := func() PromptView {
		t.Helper()
		var p PromptView
		eventually(t, "the held password question", func() bool {
			ps := e.a.Prompts()
			if len(ps) == 1 {
				p = ps[0]
			}
			return len(ps) == 1
		})
		return p
	}

	// 1. Held, then answered.
	done := start()
	p := waitPrompt()
	if p.Kind != KindPassword || p.Host != "e2e" || !strings.Contains(p.Text, "alice@127.0.0.1") {
		t.Fatalf("prompt %+v", p)
	}
	if err := e.a.Answer(p.ID, []byte(password), false); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.err != nil || !strings.Contains(r.out, "ferrybox-askpass-ok") {
		t.Fatalf("answered login: %v\n%s", r.err, r.out)
	}

	// 2. A saved password: no question.
	if err := SavePassword(e.st, "e2e", []byte(password)); err != nil {
		t.Fatal(err)
	}
	if r := <-start(); r.err != nil || !strings.Contains(r.out, "ferrybox-askpass-ok") {
		t.Fatalf("saved login: %v\n%s", r.err, r.out)
	}
	if ps := e.a.Prompts(); len(ps) != 0 {
		t.Errorf("asked with a saved password: %+v", ps)
	}

	// 3. A wrong saved password is tried once, then the question is held;
	// dismissing it fails the ssh.
	SavePassword(e.st, "e2e", []byte("wrong-"+password))
	done = start()
	p = waitPrompt()
	if p.Note != "the saved password was refused" {
		t.Errorf("note %q", p.Note)
	}
	e.a.Dismiss(p.ID)
	select {
	case r := <-done:
		if r.err == nil || strings.Contains(r.out, "ferrybox-askpass-ok") {
			t.Errorf("dismissed login succeeded:\n%s", r.out)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("ssh still running after the dismissal")
	}
	if strings.Contains(strings.Join(e.n.all(), "\n"), password) {
		t.Error("the password is in a notification")
	}
}
