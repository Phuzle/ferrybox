package sshm

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func newHostSigner(t *testing.T, ecdsaKey bool) ssh.Signer {
	t.Helper()
	var priv any
	if ecdsaKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		priv = k
	} else {
		_, k, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		priv = k
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func khLine(hosts []string, pub ssh.PublicKey) string { return knownhosts.Line(hosts, pub) }

func TestReadKnownHostsAndNames(t *testing.T) {
	dir := t.TempDir()
	a, b := newHostSigner(t, false).PublicKey(), newHostSigner(t, true).PublicKey()
	file := filepath.Join(dir, "known_hosts")
	content := strings.Join([]string{
		"# a comment",
		khLine([]string{"web", "10.0.0.1"}, a),
		"",
		khLine([]string{"[db]:2222"}, b) + "\r",
		knownhosts.HashHostname("secret") + " " + string(ssh.MarshalAuthorizedKey(a))[:len(ssh.MarshalAuthorizedKey(a))-1],
		"@cert-authority *.example.com " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(b))),
		"@revoked web " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(b))),
		"garbage line here",
	}, "\n") + "\n"
	os.WriteFile(file, []byte(content), 0o600)
	got, err := ReadKnownHosts(file, filepath.Join(dir, "missing"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("entries: %+v", got)
	}
	if got[0].Line != 2 || got[0].Type != "ssh-ed25519" || got[0].Fingerprint != ssh.FingerprintSHA256(a) || got[0].Hashed {
		t.Errorf("first: %+v", got[0])
	}
	if !got[2].Hashed || got[2].Line != 5 || got[3].Marker != "@cert-authority" || got[4].Marker != "@revoked" {
		t.Errorf("hashed/markers: %+v", got[2:])
	}
	for _, c := range []struct {
		i    int
		host string
		port int
		want bool
	}{
		{0, "web", 22, true}, {0, "10.0.0.1", 22, true}, {0, "web", 2222, false}, {0, "WEB", 22, false}, {0, "we", 22, false},
		{1, "db", 2222, true}, {1, "db", 22, false},
		{2, "secret", 22, true}, {2, "secret", 2222, false}, {2, "other", 22, false},
	} {
		if got[c.i].Names(c.host, c.port) != c.want {
			t.Errorf("entry %d Names(%s, %d) != %v", c.i, c.host, c.port, c.want)
		}
	}
	// Wildcards are not "naming" a host: rm never removes them.
	wild := KnownHost{Hosts: []string{"*.example.com"}}
	if wild.Names("a.example.com", 22) {
		t.Error("wildcard taken as a name")
	}
}

func TestRemoveKnownHost(t *testing.T) {
	dir := t.TempDir()
	a, b := newHostSigner(t, false).PublicKey(), newHostSigner(t, true).PublicKey()
	real := filepath.Join(dir, "real_known_hosts")
	keep := strings.Join([]string{
		"# keep me",
		khLine([]string{"db"}, a),
		"@revoked web " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(b))),
		"@cert-authority web " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(b))),
		khLine([]string{"[web]:2222"}, a),
	}, "\n") + "\n"
	all := khLine([]string{"web", "10.0.0.1"}, a) + "\n" + keep[:len("# keep me\n")] +
		knownhosts.HashHostname("web") + " " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(b))) + "\n" +
		keep[len("# keep me\n"):]
	os.WriteFile(real, []byte(all), 0o600)
	os.Chmod(real, 0o644) // whatever the umask is
	link := filepath.Join(dir, "known_hosts")
	os.Symlink(real, link)
	backups := filepath.Join(dir, "backups")

	n, backup, err := RemoveKnownHost(link, "web", 22, backups, time.Now())
	if err != nil || n != 2 {
		t.Fatalf("removed %d: %v", n, err)
	}
	if data, _ := os.ReadFile(real); string(data) != keep {
		t.Errorf("file:\n%s\nwant:\n%s", data, keep)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the symlink was replaced")
	}
	if fi, _ := os.Stat(real); fi.Mode().Perm() != 0o644 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	if data, _ := os.ReadFile(backup); string(data) != all || filepath.Dir(backup) != backups {
		t.Errorf("backup %s: %q", backup, data)
	}
	if n, _, err := RemoveKnownHost(link, "web", 22, backups, time.Now()); n != 0 || err != nil {
		t.Errorf("second rm: %d %v", n, err)
	}
	if n, _, err := RemoveKnownHost(filepath.Join(dir, "missing"), "web", 22, backups, time.Now()); n != 0 || err != nil {
		t.Errorf("missing file: %d %v", n, err)
	}
	if n, _, _ := RemoveKnownHost(link, "web", 2222, backups, time.Now()); n != 1 {
		t.Errorf("[web]:2222: %d", n)
	}
}

// startKeyServer is an ssh server that shows its host keys and lets no one
// in; it returns its address.
func startKeyServer(t *testing.T, keys ...ssh.Signer) string {
	t.Helper()
	cfg := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
		t.Error("the check tried to log in")
		return nil, os.ErrPermission
	}}
	for _, k := range keys {
		cfg.AddHostKey(k)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				ssh.NewServerConn(c, cfg)
			}()
		}
	}()
	return l.Addr().String()
}

func TestCheckHostKey(t *testing.T) {
	ed, ec, other := newHostSigner(t, false), newHostSigner(t, true), newHostSigner(t, false)
	addr := startKeyServer(t, ed, ec)
	_, portS, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(portS)
	name := "127.0.0.1"
	known := "[" + name + "]:" + portS
	dir := t.TempDir()
	file := filepath.Join(dir, "known_hosts")
	check := func(content string) HostKeyCheck {
		t.Helper()
		os.WriteFile(file, []byte(content), 0o600)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		res, err := CheckHostKey(ctx, addr, name, port, []string{file, filepath.Join(dir, "global_missing")})
		if err != nil {
			t.Fatal(err)
		}
		if res.Address != known {
			t.Errorf("address %s", res.Address)
		}
		return res
	}

	if r := check(""); r.Status != "unknown" || r.Now == "" {
		t.Errorf("empty: %+v", r)
	}
	if r := check(khLine([]string{known}, ed.PublicKey()) + "\n"); r.Status != "known" || r.Now != ssh.FingerprintSHA256(ed.PublicKey()) {
		t.Errorf("ed25519 known: %+v", r)
	}
	// Only the ECDSA key is known: ask for that type, as ssh does, so the
	// ed25519 key is not reported as a change.
	if r := check(khLine([]string{known}, ec.PublicKey()) + "\n"); r.Status != "known" || r.NowType != ec.PublicKey().Type() {
		t.Errorf("ecdsa known: %+v", r)
	}
	r := check(khLine([]string{known}, other.PublicKey()) + "\n")
	if r.Status != "changed" || r.Now != ssh.FingerprintSHA256(ed.PublicKey()) || len(r.Known) != 1 || r.Known[0] != ssh.FingerprintSHA256(other.PublicKey()) {
		t.Errorf("changed: %+v", r)
	}
	revoked := khLine([]string{known}, ed.PublicKey()) + "\n@revoked " + known + " " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(ed.PublicKey()))) + "\n"
	if r := check(revoked); r.Status != "revoked" {
		t.Errorf("revoked: %+v", r)
	}
	// Hashed entries count.
	if r := check(knownhosts.HashHostname(known) + " " + string(ssh.MarshalAuthorizedKey(ed.PublicKey()))); r.Status != "known" {
		t.Errorf("hashed: %+v", r)
	}
}
