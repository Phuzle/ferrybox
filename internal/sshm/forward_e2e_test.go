package sshm

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
)

// TestForwardsEndToEnd runs the system ssh against a throwaway sshd in
// Docker: an -L to the container's own sshd, a -D through it, an -R back to
// a server on this machine, and a reconnect after the server drops the
// session. It skips without Docker (see sshdtest).
func TestForwardsEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	dir := t.TempDir()
	key := filepath.Join(dir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "ferrybox-forward-test", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	pub, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	s := sshdtest.Start(t, strings.TrimSpace(string(pub)))
	// Alpine ships "AllowTcpForwarding no"; turn it on and reload sshd.
	s.Exec(t, "sh", "-c", `sed -i 's/^#*AllowTcpForwarding.*/AllowTcpForwarding yes/' /etc/ssh/sshd_config && `+
		`grep -q '^AllowTcpForwarding yes' /etc/ssh/sshd_config || echo 'AllowTcpForwarding yes' >> /etc/ssh/sshd_config; `+
		`kill -HUP 1`) // sshd is the container's first process (exec in sshdtest)
	waitSSHD(t, s.Port)
	cfg := filepath.Join(dir, "config")
	os.WriteFile(cfg, []byte(fmt.Sprintf(`Host fbtest
  HostName 127.0.0.1
  Port %s
  User root
  IdentityFile %s
  IdentitiesOnly yes
  IdentityAgent none
  UserKnownHostsFile %s
  StrictHostKeyChecking yes
`, s.Port, key, s.KnownHosts(t))), 0o600)

	svc := &Forwards{Args: []string{"-F", cfg}, MinBackoff: 200 * time.Millisecond, MaxBackoff: time.Second}
	c := forwardsDaemon(t, svc)
	ctx := context.Background()
	add := func(kind, spec string) int64 {
		t.Helper()
		var resp AddForwardResponse
		if err := c.Do(ctx, http.MethodPost, "/v1/forwards", AddForwardRequest{Host: "fbtest", Kind: kind, Spec: spec}, &resp); err != nil {
			t.Fatal(err)
		}
		return resp.Forward.ID
	}

	// -L: a port here to the container's own sshd.
	lport := freePort(t)
	lid := add("L", fmt.Sprintf("%d:127.0.0.1:22", lport))
	// -D: a SOCKS proxy here.
	dport := freePort(t)
	did := add("D", fmt.Sprint(dport))
	// -R: port 9000 in the container to a server here.
	srv, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go func() {
		for {
			conn, err := srv.Accept()
			if err != nil {
				return
			}
			fmt.Fprintln(conn, "hello from this machine")
			conn.Close()
		}
	}()
	rid := add("R", fmt.Sprintf("9000:127.0.0.1:%d", srv.Addr().(*net.TCPAddr).Port))

	for _, id := range []int64{lid, did, rid} {
		waitFor(t, svc, id, "connected", func(f ForwardStatus) bool { return f.State == StateConnected })
	}
	if got := retry(t, func() string { return dialRead(t, lport) }); !strings.HasPrefix(got, "SSH-2.0-") {
		t.Errorf("through -L: %q", got)
	}
	if got := retry(t, func() string { return socks(t, dport, "127.0.0.1", 22) }); !strings.HasPrefix(got, "SSH-2.0-") {
		t.Errorf("through -D: %q", got)
	}
	if got := retry(t, func() string {
		out, _ := exec.Command("docker", "exec", s.Name, "sh", "-c", "nc -w 3 127.0.0.1 9000 </dev/null").Output()
		return strings.TrimSpace(string(out))
	}); got != "hello from this machine" {
		t.Errorf("through -R: %q", got)
	}

	// The server drops every session: each forward comes back by itself.
	// Session processes are "sshd-session: root" (OpenSSH 9.8+) or "sshd: root@notty".
	// ([s] keeps the pattern from matching the sh running pkill.)
	s.Exec(t, "sh", "-c", `pkill -f '[s]shd-session: root' || pkill -f '[r]oot@notty' || true`)
	for _, id := range []int64{lid, did, rid} {
		st := waitFor(t, svc, id, "a reconnect", func(f ForwardStatus) bool { return f.Retries >= 1 && f.State == StateConnected })
		if st.LastError == "" {
			t.Errorf("forward %d: no last error after the drop", id)
		}
	}
	if got := retry(t, func() string { return dialRead(t, lport) }); !strings.HasPrefix(got, "SSH-2.0-") {
		t.Errorf("through -L after the reconnect: %q", got)
	}
}

// retry calls f until it returns something, for up to 10 s: a forward is
// listed as connected a moment before ssh has bound its port.
func retry(t *testing.T, f func() string) string {
	t.Helper()
	var got string
	for range 50 {
		if got = f(); got != "" {
			return got
		}
		time.Sleep(200 * time.Millisecond)
	}
	return got
}

// socks connects through a SOCKS5 proxy on 127.0.0.1:port to host:dport and
// returns the first line the far end sends, or "" on failure.
func socks(t *testing.T, port int, host string, dport uint16) string {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		return ""
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	conn.Write([]byte{5, 1, 0})
	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil || reply[1] != 0 {
		return ""
	}
	req := append([]byte{5, 1, 0, 1}, net.ParseIP(host).To4()...)
	req = binary.BigEndian.AppendUint16(req, dport)
	conn.Write(req)
	resp := make([]byte, 10)
	if _, err := io.ReadFull(conn, resp); err != nil || resp[1] != 0 {
		return ""
	}
	line, _ := bufio.NewReader(conn).ReadString('\n')
	return strings.TrimSpace(line)
}

// waitSSHD waits until sshd answers again after a reload.
func waitSSHD(t *testing.T, port string) {
	t.Helper()
	time.Sleep(500 * time.Millisecond)
	for range 50 {
		if c, err := net.DialTimeout("tcp", "127.0.0.1:"+port, time.Second); err == nil {
			c.SetDeadline(time.Now().Add(2 * time.Second))
			line, _ := bufio.NewReader(c).ReadString('\n')
			c.Close()
			if strings.HasPrefix(line, "SSH-2.0-") {
				return
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("sshd did not come back after the reload")
}
