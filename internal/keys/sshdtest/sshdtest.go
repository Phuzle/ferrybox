// Package sshdtest runs a throwaway OpenSSH server in Docker for end-to-end
// tests. Tests that use it skip when Docker does not answer, in -short, or
// with FERRYBOX_NO_DOCKER=1. It never starts or restarts Docker itself.
//
// The server image is made on first use and kept (see image.go), so later runs
// need no network. After a change to its recipe, the old image can go:
// docker image ls ferrybox-test-sshd.
package sshdtest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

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
	// CapAdd adds capabilities, say SYS_PTRACE, which root has on a server.
	CapAdd []string
	// NoPenalties turns off sshd's PerSourcePenalties, for tests that make
	// refused logins on purpose: after three, sshd drops every connection
	// from here for a while.
	NoPenalties bool
}

// runTag names this test binary's containers and networks: the pid and a
// random part, so parallel test binaries (go test runs packages at once,
// and other clones run their own) never share or confuse names.
var runTag = func() string {
	b := make([]byte, 3)
	rand.Read(b)
	return fmt.Sprintf("%d-%s", os.Getpid(), hex.EncodeToString(b))
}()

var seq atomic.Int64

// newName is a docker object name unique to this test binary.
func newName(kind string) string {
	return fmt.Sprintf("ferrybox-test-%s%s-%d", kind, runTag, seq.Add(1))
}

// labels mark ferrybox's test objects and the test binary that made them.
func labels(t *testing.T) []string {
	return []string{"--label", "dev.phuzle.ferrybox.test=sshd", "--label", "dev.phuzle.ferrybox.test.run=" + runTag,
		"--label", "dev.phuzle.ferrybox.test.name=" + t.Name()}
}

// needDocker skips the test where docker cannot run it.
func needDocker(t *testing.T) {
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
}

// Network makes a docker network for the test and removes it at the end. Like
// Start, it skips the test where there is no docker.
func Network(t *testing.T) string {
	t.Helper()
	needDocker(t)
	name := newName("net-")
	args := append([]string{"network", "create"}, labels(t)...)
	if out, err := exec.Command("docker", append(args, name)...).CombinedOutput(); err != nil {
		t.Fatalf("docker network create %s: %v\n%s", name, err, out)
	}
	t.Cleanup(func() { exec.Command("docker", "network", "rm", name).Run() })
	return name
}

// startTries is how many times StartWith tries to bring sshd up: a
// container can die under load (many test binaries at once).
const startTries = 2

// StartWith is Start with Options.
func StartWith(t *testing.T, o Options) *SSHD {
	t.Helper()
	needDocker(t)
	needImage(t)
	var errs []string
	for try := 1; try <= startTries; try++ {
		s, err := start(t, o)
		if err == nil {
			if try > 1 {
				t.Logf("sshdtest: sshd started on try %d of %d", try, startTries)
			}
			return s
		}
		errs = append(errs, fmt.Sprintf("try %d of %d: %v", try, startTries, err))
		t.Logf("sshdtest: %s", errs[len(errs)-1])
	}
	t.Fatalf("sshdtest: sshd did not start (%d tries; details above):\n%s", startTries, strings.Join(errs, "\n"))
	return nil
}

// start runs one container and waits for sshd. On failure it removes the
// container and returns an error with the container's state and logs (the
// container runs without --rm so they can still be read).
func start(t *testing.T, o Options) (*SSHD, error) {
	t.Helper()
	name := newName("")
	script := strings.Join([]string{
		"ssh-keygen -A >/dev/null",
		// Alpine locks root ("!"), and sshd without PAM refuses locked
		// accounts even for keys: "*" means no password, not locked.
		`sed -i 's/^root:[^:]*:/root:*:/' /etc/shadow`,
		"mkdir -p /run/sshd /root/.ssh && chmod 700 /root/.ssh", // Debian's sshd wants /run/sshd
		`printf '%s\n' "$AUTHORIZED_KEYS" > /root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys`,
		`if [ -n "$PW_USER" ]; then adduser -D "$PW_USER" && printf '%s:%s\n' "$PW_USER" "$PW_PASS" | chpasswd >/dev/null; fi`,
		`exec /usr/sbin/sshd -D -e -o PermitRootLogin=prohibit-password -o KbdInteractiveAuthentication=no -o PasswordAuthentication=$PW_AUTH $FWD`,
	}, " && ")
	fwd := "" // sshd_config decides (tests may edit it)
	if o.AllowForwarding {
		fwd = "-o AllowTcpForwarding=yes"
	}
	if o.NoPenalties {
		fwd += " -o PerSourcePenalties=no"
	}
	pwAuth := "no"
	if o.User != "" {
		pwAuth = "yes"
	}
	args := append([]string{"run", "-d", "--pull", "never", "--name", name}, labels(t)...)
	if !o.NoPublish {
		args = append(args, "-p", "127.0.0.1::22")
	}
	if o.Network != "" {
		args = append(args, "--network", o.Network)
	}
	for _, c := range o.CapAdd {
		args = append(args, "--cap-add", c)
	}
	args = append(args, "-e", "AUTHORIZED_KEYS="+o.AuthorizedKeys, "-e", "PW_USER="+o.User, "-e", "PW_PASS", "-e", "PW_AUTH="+pwAuth, "-e", "FWD="+fwd,
		Image, "sh", "-c", script)
	run := exec.Command("docker", args...)
	// The password goes to docker through its environment, not argv.
	run.Env = append(os.Environ(), "PW_PASS="+o.Password)
	if out, err := run.CombinedOutput(); err != nil {
		exec.Command("docker", "rm", "-f", name).Run()
		return nil, fmt.Errorf("docker run %s: %v\n%s", name, err, bytes.TrimSpace(out))
	}
	fail := func(format string, a ...any) (*SSHD, error) {
		why := fmt.Sprintf(format, a...)
		err := fmt.Errorf("container %s: %s\n%s", name, why, describe(name))
		exec.Command("docker", "rm", "-f", name).Run()
		return nil, err
	}
	s := &SSHD{Name: name}
	// Wait for sshd; stop early if the container died.
	deadline := time.Now().Add(60 * time.Second)
	for {
		logs, _ := exec.Command("docker", "logs", name).CombinedOutput()
		if bytes.Contains(logs, []byte("Server listening")) {
			break
		}
		if st := state(name); st != "running" && st != "created" {
			return fail("exited before sshd listened (state %q)", st)
		}
		if time.Now().After(deadline) {
			return fail("sshd did not listen within a minute")
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !o.NoPublish {
		out, err := exec.Command("docker", "port", name, "22/tcp").CombinedOutput()
		if err != nil {
			return fail("docker port: %v: %s", err, bytes.TrimSpace(out))
		}
		addr := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0]) // 127.0.0.1:NNNNN
		_, port, ok := strings.Cut(addr, ":")
		if !ok {
			return fail("docker port said %q", out)
		}
		s.Port = port
		// Docker in a VM (Colima, Docker Desktop) may forward the port to
		// this computer a moment after sshd listens in the container.
		for {
			err := greets(net.JoinHostPort("127.0.0.1", port))
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				return fail("sshd listens, but 127.0.0.1:%s did not answer: %v", port, err)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("sshdtest: %s at the end of the failed test:\n%s", name, describe(name))
		}
		exec.Command("docker", "rm", "-f", name).Run()
	})
	return s, nil
}

// greets checks that an SSH server answers at addr.
func greets(addr string) error {
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	b := make([]byte, 4)
	if _, err := io.ReadFull(conn, b); err != nil {
		return err
	}
	if string(b) != "SSH-" {
		return fmt.Errorf("not an SSH greeting: %q", b)
	}
	return nil
}

// state is the container's status (running, exited, ...), or "gone".
func state(name string) string {
	out, err := exec.Command("docker", "inspect", "-f", "{{.State.Status}}", name).Output()
	if err != nil {
		return "gone"
	}
	return strings.TrimSpace(string(out))
}

// describe is the container's state and logs, for failure messages.
func describe(name string) string {
	st, err := exec.Command("docker", "inspect", "-f",
		"state {{.State.Status}}, exit code {{.State.ExitCode}}, OOM-killed {{.State.OOMKilled}}, error {{printf \"%q\" .State.Error}}, started {{.State.StartedAt}}, finished {{.State.FinishedAt}}",
		name).CombinedOutput()
	if err != nil {
		return fmt.Sprintf("(docker inspect: %v: %s)", err, bytes.TrimSpace(st))
	}
	logs, _ := exec.Command("docker", "logs", "--tail", "40", name).CombinedOutput()
	return fmt.Sprintf("%s\nlogs (last 40 lines):\n%s", bytes.TrimSpace(st), bytes.TrimSpace(logs))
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
