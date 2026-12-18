package keys

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
)

// sshArgs reaches the test server with exactly one identity file, a strict
// known_hosts and no user config or agent.
func sshArgs(port, knownHosts, identity string) []string {
	return []string{"-F", "/dev/null", "-p", port,
		"-o", "UserKnownHostsFile=" + knownHosts, "-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "BatchMode=yes", "-o", "IdentityAgent=none", "-o", "IdentitiesOnly=yes", "-i", identity,
		"-o", "ConnectTimeout=10"}
}

// keyFile writes k's private key to a 0600 file for ssh -i.
func keyFile(t *testing.T, m *Manager, k Key) string {
	t.Helper()
	pemBytes, err := m.Export(k, true)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), k.Name)
	writeFile(t, p, pemBytes, 0o600)
	return p
}

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

// TestInstallEndToEnd installs and removes a key on a real sshd over the
// system ssh, checking the server's authorized_keys after each step.
func TestInstallEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh client")
	}
	ctx := context.Background()
	m, _ := newTestManager(t, NewMemRepo())
	boot, err := m.New(ctx, NewRequest{Name: "bootstrap", Comment: "existing@admin"})
	if err != nil {
		t.Fatal(err)
	}
	k, err := m.New(ctx, NewRequest{Name: "laptop", Comment: "me@laptop"})
	if err != nil {
		t.Fatal(err)
	}
	srv := sshdtest.Start(t, boot.PublicKey)
	kh := srv.KnownHosts(t)
	bootFile, kFile := keyFile(t, m, boot), keyFile(t, m, k)
	asBoot := Remote{Args: sshArgs(srv.Port, kh, bootFile)}
	const host = "root@127.0.0.1"

	// Install, twice: one line, host recorded.
	if res, err := m.Install(ctx, k, host, asBoot); err != nil || res != Added {
		t.Fatalf("install: %v %v", res, err)
	}
	k, _ = m.Resolve("laptop")
	if !slices.Equal(k.Hosts, []string{host}) {
		t.Errorf("hosts = %v", k.Hosts)
	}
	if res, err := m.Install(ctx, k, host, asBoot); err != nil || res != Present {
		t.Fatalf("second install: %v %v", res, err)
	}
	if got := lines(srv.AuthorizedKeys(t)); !slices.Equal(got, []string{boot.PublicKey, k.PublicKey}) {
		t.Fatalf("authorized_keys after install:\n%s", strings.Join(got, "\n"))
	}

	// The installed key logs in.
	out, err := exec.Command("ssh", append(sshArgs(srv.Port, kh, kFile), "--", host, "echo", "in-with-laptop")...).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "in-with-laptop") {
		t.Fatalf("login with the installed key: %v %s", err, out)
	}

	// Uninstall removes exactly that line.
	if res, err := m.Uninstall(ctx, k, host, false, asBoot); err != nil || res != Removed {
		t.Fatalf("uninstall: %v %v", res, err)
	}
	if got := lines(srv.AuthorizedKeys(t)); !slices.Equal(got, []string{boot.PublicKey}) {
		t.Fatalf("authorized_keys after uninstall:\n%s", strings.Join(got, "\n"))
	}
	k, _ = m.Resolve("laptop")
	if len(k.Hosts) != 0 {
		t.Errorf("hosts after uninstall = %v", k.Hosts)
	}
	if res, err := m.Uninstall(ctx, k, host, false, asBoot); err != nil || res != Absent {
		t.Errorf("uninstall again: %v %v", res, err)
	}

	// The last key is refused without force, even when it is the one used.
	if _, err := m.Uninstall(ctx, boot, host, false, asBoot); !errors.Is(err, ErrLastKey) {
		t.Fatalf("removing the last key: %v", err)
	}
	if got := lines(srv.AuthorizedKeys(t)); !slices.Equal(got, []string{boot.PublicKey}) {
		t.Fatalf("authorized_keys changed by a refused uninstall:\n%s", strings.Join(got, "\n"))
	}
	if res, err := m.Uninstall(ctx, boot, host, true, asBoot); err != nil || res != Removed {
		t.Fatalf("forced uninstall: %v %v", res, err)
	}
	if got := lines(srv.AuthorizedKeys(t)); len(got) != 0 {
		t.Fatalf("authorized_keys after forced uninstall:\n%s", strings.Join(got, "\n"))
	}
}

// TestInstallHostKeyChecks: a changed host key stops install with both
// fingerprints; an unknown host is not accepted silently.
func TestInstallHostKeyChecks(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh client")
	}
	ctx := context.Background()
	m, _ := newTestManager(t, NewMemRepo())
	boot, _ := m.New(ctx, NewRequest{Name: "bootstrap"})
	k, _ := m.New(ctx, NewRequest{Name: "laptop"})
	srv := sshdtest.Start(t, boot.PublicKey)
	real := srv.KnownHosts(t)
	bootFile := keyFile(t, m, boot)
	const host = "root@127.0.0.1"

	// known_hosts holds another ed25519 key for this host and port.
	fake, _ := Generate(nil, Ed25519, 0, "", nil)
	spoofed := filepath.Join(t.TempDir(), "known_hosts")
	writeFile(t, spoofed, []byte("[127.0.0.1]:"+srv.Port+" "+AuthorizedLine(fake.Pub, "")+"\n"), 0o600)
	_, err := m.Install(ctx, k, host, Remote{Args: sshArgs(srv.Port, spoofed, bootFile)})
	var hk *HostKeyChangedError
	if !errors.As(err, &hk) {
		t.Fatalf("changed host key: err = %v, want HostKeyChangedError", err)
	}
	realFPs, _ := exec.Command("ssh-keygen", "-l", "-f", real).Output()
	if !slices.Equal(hk.Known, []string{Fingerprint(fake.Pub)}) || hk.Now == "" || !strings.Contains(string(realFPs), hk.Now) {
		t.Errorf("fingerprints: known %v (want %s), now %q (want one of\n%s)", hk.Known, Fingerprint(fake.Pub), hk.Now, realFPs)
	}
	if hk.Name != "[127.0.0.1]:"+srv.Port || !strings.Contains(hk.Error(), "ssh-keygen -R") {
		t.Errorf("error: %v (name %q)", hk, hk.Name)
	}
	if got := lines(srv.AuthorizedKeys(t)); !slices.Equal(got, []string{boot.PublicKey}) {
		t.Errorf("server changed despite the host key warning:\n%s", strings.Join(got, "\n"))
	}
	if k2, _ := m.Resolve("laptop"); len(k2.Hosts) != 0 {
		t.Errorf("host recorded after a failed install: %v", k2.Hosts)
	}

	// An unknown host with no terminal to ask on is refused, not accepted.
	empty := filepath.Join(t.TempDir(), "known_hosts")
	writeFile(t, empty, nil, 0o600)
	if _, err := m.Install(ctx, k, host, Remote{Args: sshArgs(srv.Port, empty, bootFile)}); err == nil {
		t.Error("install on an unknown host succeeded without asking")
	}
	if data, _ := os.ReadFile(empty); len(data) != 0 {
		t.Errorf("known_hosts was written: %q", data)
	}
}
