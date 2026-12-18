package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
)

// sshLogin runs the system ssh against port with only the ferrybox agent:
// no config file, no key files, and the agent key chosen by its .pub.
func sshLogin(t *testing.T, sock, port, pubFile string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-F", "/dev/null",
		"-o", "IdentityAgent="+sock,
		"-o", "IdentitiesOnly=yes", "-i", pubFile,
		"-o", "BatchMode=yes", "-o", "PasswordAuthentication=no", "-o", "KbdInteractiveAuthentication=no",
		"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR",
		"-o", "ConnectTimeout=10", "-p", port, "root@127.0.0.1", "echo", "ferrybox-ok")
	cmd.Env = append(os.Environ(), "SSH_AUTH_SOCK="+sock)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestEndToEndSSH logs in to a real sshd with the system ssh client, signing
// through the ferrybox agent socket, for each key type; then checks that a
// denial from the Confirmer stops the login.
func TestEndToEndSSH(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh client")
	}
	fx := newFixture(t, true)
	var authorized []string
	for _, k := range []keys.Key{fx.ed, fx.ec, fx.rsa, fx.f} {
		authorized = append(authorized, k.PublicKey)
	}
	port := sshdtest.Start(t, strings.Join(authorized, "\n")).Port

	var allow atomic.Bool
	allow.Store(true)
	var signed atomic.Int32
	confirm := ConfirmFunc(func(_ context.Context, r Request) error {
		if !allow.Load() {
			return errors.New("denied by test")
		}
		signed.Add(1)
		return nil
	})
	_, srv := serve(t, New(fx.m, confirm, nil))

	pubDir := t.TempDir()
	for _, k := range []keys.Key{fx.ed, fx.ec, fx.rsa, fx.f} {
		pubFile := filepath.Join(pubDir, k.Name+".pub")
		if err := os.WriteFile(pubFile, []byte(k.PublicKey+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		before := signed.Load()
		out, err := sshLogin(t, srv.Path(), port, pubFile)
		if err != nil || !strings.Contains(out, "ferrybox-ok") {
			t.Fatalf("ssh with %s (%s) through the agent: %v\n%s", k.Name, k.Type, err, out)
		}
		if signed.Load() == before {
			t.Errorf("%s: login did not sign through the agent", k.Name)
		}
	}

	allow.Store(false)
	pubFile := filepath.Join(pubDir, fx.ed.Name+".pub")
	if out, err := sshLogin(t, srv.Path(), port, pubFile); err == nil {
		t.Errorf("login succeeded although the confirmer denied it:\n%s", out)
	}

	// A key ferrybox holds but the server does not trust fails cleanly.
	stranger, err := fx.m.New(context.Background(), keys.NewRequest{Name: "stranger"})
	if err != nil {
		t.Fatal(err)
	}
	allow.Store(true)
	strangerPub := filepath.Join(pubDir, "stranger.pub")
	os.WriteFile(strangerPub, []byte(stranger.PublicKey+"\n"), 0o644)
	if out, err := sshLogin(t, srv.Path(), port, strangerPub); err == nil {
		t.Errorf("login with an untrusted key succeeded:\n%s", out)
	}
}
