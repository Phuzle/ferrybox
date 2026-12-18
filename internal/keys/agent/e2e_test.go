package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys"
)

// sshdImage is the throwaway server: Alpine with OpenSSH installed at start.
const sshdImage = "alpine:3"

// startSSHD runs sshd in a throwaway container that lets root in with
// authorizedKeys, and returns the published port on 127.0.0.1. It skips the
// test when Docker does not answer.
func startSSHD(t *testing.T, authorizedKeys string) string {
	t.Helper()
	if testing.Short() {
		t.Skip("end-to-end ssh test: not in -short")
	}
	if os.Getenv("FERRYBOX_NO_DOCKER") == "1" {
		t.Skip("FERRYBOX_NO_DOCKER=1")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker: skipping the end-to-end ssh test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.ServerVersion}}").CombinedOutput(); err != nil {
		t.Skipf("docker does not answer, skipping the end-to-end ssh test: %v %s", err, bytes.TrimSpace(out))
	}

	suffix := make([]byte, 4)
	rand.Read(suffix)
	name := "ferrybox-agent-test-" + hex.EncodeToString(suffix)
	script := strings.Join([]string{
		"apk add --no-cache openssh-server >/dev/null",
		"ssh-keygen -A >/dev/null",
		// Alpine locks root ("!"), and sshd without PAM refuses locked
		// accounts even for keys: "*" means no password, not locked.
		`sed -i 's/^root:[^:]*:/root:*:/' /etc/shadow`,
		"mkdir -p /root/.ssh && chmod 700 /root/.ssh",
		`printf '%s\n' "$AUTHORIZED_KEYS" > /root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys`,
		"exec /usr/sbin/sshd -D -e -o PermitRootLogin=prohibit-password -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no",
	}, " && ")
	run := exec.Command("docker", "run", "-d", "--rm", "--name", name, "--label", "dev.phuzle.ferrybox.test=agent",
		"-p", "127.0.0.1::22", "-e", "AUTHORIZED_KEYS="+authorizedKeys, sshdImage, "sh", "-c", script)
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := exec.Command("docker", "logs", name).CombinedOutput()
			t.Logf("sshd logs:\n%s", out)
		}
		exec.Command("docker", "rm", "-f", name).Run()
	})
	out, err := exec.Command("docker", "port", name, "22/tcp").Output()
	if err != nil {
		t.Fatalf("docker port: %v", err)
	}
	addr := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0]) // 127.0.0.1:NNNNN
	_, port, ok := strings.Cut(addr, ":")
	if !ok {
		t.Fatalf("docker port said %q", out)
	}
	// Wait for sshd: apk add needs the network.
	deadline := time.Now().Add(120 * time.Second)
	for {
		logs, _ := exec.Command("docker", "logs", name).CombinedOutput()
		if bytes.Contains(logs, []byte("Server listening")) {
			return port
		}
		if time.Now().After(deadline) {
			t.Fatalf("sshd did not start in time:\n%s", logs)
		}
		time.Sleep(time.Second)
	}
}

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
	port := startSSHD(t, strings.Join(authorized, "\n"))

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
