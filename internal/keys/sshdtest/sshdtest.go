// Package sshdtest runs a throwaway OpenSSH server in Docker for end-to-end
// tests. Tests that use it skip when Docker does not answer, in -short, or
// with FERRYBOX_NO_DOCKER=1. It never starts or restarts Docker itself.
package sshdtest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Image is the server: Alpine with OpenSSH installed at start.
const Image = "alpine:3"

// SSHD is a running server that lets root in with the keys given to Start.
type SSHD struct {
	Name string // container name
	Port string // published on 127.0.0.1
}

// HostKeyLines are the server's host keys as known_hosts lines for name.
func (s *SSHD) HostKeyLines(t *testing.T, name string) string {
	t.Helper()
	var b strings.Builder
	for _, f := range strings.Fields(s.Exec(t, "sh", "-c", "ls /etc/ssh/ssh_host_*_key.pub")) {
		b.WriteString(name + " " + strings.TrimSpace(s.Exec(t, "cat", f)) + "\n")
	}
	return b.String()
}

// Start runs sshd in a container whose /root/.ssh/authorized_keys holds
// authorizedKeys, and removes the container when the test ends.
func Start(t *testing.T, authorizedKeys string) *SSHD {
	t.Helper()
	return StartWith(t, Options{AuthorizedKeys: authorizedKeys})
}

// Options are what StartWith sets up.
type Options struct {
	// AuthorizedKeys go in root's authorized_keys (root logs in with keys
	// only).
	AuthorizedKeys string
	// User and Password, when set, add a user that logs in with that
	// password (PasswordAuthentication is on for it). Tests make the
	// password at runtime.
	User, Password string
	// Network, when set, is a docker network to join (others there reach
	// the server by its Name). Publish false keeps port 22 off the host
	// (Port is then empty).
	Network   string
	NoPublish bool
	// AllowForwarding lets clients forward TCP through the server (a
	// ProxyJump host); Alpine's sshd_config turns it off.
	AllowForwarding bool
}

// Network makes a docker network for the test and removes it at the end.
func Network(t *testing.T) string {
	t.Helper()
	suffix := make([]byte, 4)
	rand.Read(suffix)
	name := "ferrybox-test-net-" + hex.EncodeToString(suffix)
	if out, err := exec.Command("docker", "network", "create", "--label", "dev.phuzle.ferrybox.test=sshd", name).CombinedOutput(); err != nil {
		t.Fatalf("docker network create: %v\n%s", err, out)
	}
	t.Cleanup(func() { exec.Command("docker", "network", "rm", name).Run() })
	return name
}

// StartWith is Start with Options.
func StartWith(t *testing.T, o Options) *SSHD {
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
	name := "ferrybox-test-" + hex.EncodeToString(suffix)
	script := strings.Join([]string{
		"apk add --no-cache openssh-server >/dev/null",
		"ssh-keygen -A >/dev/null",
		// Alpine locks root ("!"), and sshd without PAM refuses locked
		// accounts even for keys: "*" means no password, not locked.
		`sed -i 's/^root:[^:]*:/root:*:/' /etc/shadow`,
		"mkdir -p /root/.ssh && chmod 700 /root/.ssh",
		`printf '%s\n' "$AUTHORIZED_KEYS" > /root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys`,
		`if [ -n "$PW_USER" ]; then adduser -D "$PW_USER" && printf '%s:%s\n' "$PW_USER" "$PW_PASS" | chpasswd >/dev/null; fi`,
		`exec /usr/sbin/sshd -D -e -o PermitRootLogin=prohibit-password -o KbdInteractiveAuthentication=no -o PasswordAuthentication=$PW_AUTH $FWD`,
	}, " && ")
	fwd := "" // sshd_config decides (tests may edit it)
	if o.AllowForwarding {
		fwd = "-o AllowTcpForwarding=yes"
	}
	pwAuth := "no"
	if o.User != "" {
		pwAuth = "yes"
	}
	args := []string{"run", "-d", "--rm", "--name", name, "--label", "dev.phuzle.ferrybox.test=sshd"}
	if !o.NoPublish {
		args = append(args, "-p", "127.0.0.1::22")
	}
	if o.Network != "" {
		args = append(args, "--network", o.Network)
	}
	args = append(args, "-e", "AUTHORIZED_KEYS="+o.AuthorizedKeys, "-e", "PW_USER="+o.User, "-e", "PW_PASS", "-e", "PW_AUTH="+pwAuth, "-e", "FWD="+fwd,
		Image, "sh", "-c", script)
	run := exec.Command("docker", args...)
	// The password goes to docker through its environment, not argv.
	run.Env = append(os.Environ(), "PW_PASS="+o.Password)
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	s := &SSHD{Name: name}
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := exec.Command("docker", "logs", name).CombinedOutput()
			t.Logf("sshd logs:\n%s", out)
		}
		exec.Command("docker", "rm", "-f", name).Run()
	})
	if !o.NoPublish {
		out, err := exec.Command("docker", "port", name, "22/tcp").Output()
		if err != nil {
			t.Fatalf("docker port: %v", err)
		}
		addr := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0]) // 127.0.0.1:NNNNN
		_, port, ok := strings.Cut(addr, ":")
		if !ok {
			t.Fatalf("docker port said %q", out)
		}
		s.Port = port
	}
	// Wait for sshd: apk add needs the network.
	deadline := time.Now().Add(120 * time.Second)
	for {
		logs, _ := exec.Command("docker", "logs", name).CombinedOutput()
		if bytes.Contains(logs, []byte("Server listening")) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("sshd did not start in time:\n%s", logs)
		}
		time.Sleep(time.Second)
	}
}

// Exec runs a command in the container and returns its stdout.
func (s *SSHD) Exec(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", append([]string{"exec", s.Name}, args...)...).Output()
	if err != nil {
		t.Fatalf("docker exec %v: %v", args, err)
	}
	return string(out)
}

// AuthorizedKeys returns root's authorized_keys.
func (s *SSHD) AuthorizedKeys(t *testing.T) string {
	t.Helper()
	return s.Exec(t, "cat", "/root/.ssh/authorized_keys")
}

// KnownHosts writes the server's host keys (ssh-keyscan) to a known_hosts
// file in a temp folder and returns its path, so tests check host keys
// strictly instead of turning the check off.
func (s *SSHD) KnownHosts(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("ssh-keyscan", "-p", s.Port, "127.0.0.1").Output()
	if err != nil || len(bytes.TrimSpace(out)) == 0 {
		t.Fatalf("ssh-keyscan: %v", err)
	}
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
