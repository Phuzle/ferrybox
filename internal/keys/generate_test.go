package keys

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// testPassphrase is built at runtime so no secret-looking literal is
// committed.
var testPassphrase = []byte(strings.Join([]string{"correct", "horse", "test"}, "-"))

func TestGenerateTypes(t *testing.T) {
	cases := []struct {
		typ      Type
		bits     int
		wantBits int
		algo     string
		slow     bool
	}{
		{"", 0, 256, ssh.KeyAlgoED25519, false},
		{Ed25519, 0, 256, ssh.KeyAlgoED25519, false},
		{ECDSA, 0, 256, ssh.KeyAlgoECDSA256, false},
		{ECDSA, 384, 384, ssh.KeyAlgoECDSA384, false},
		{ECDSA, 521, 521, ssh.KeyAlgoECDSA521, false},
		{RSA, 0, 3072, ssh.KeyAlgoRSA, false},
		{RSA, 4096, 4096, ssh.KeyAlgoRSA, true},
	}
	for _, c := range cases {
		t.Run(string(c.typ)+"-"+itoa(c.wantBits), func(t *testing.T) {
			if c.slow && testing.Short() {
				t.Skip("RSA 4096 is slow")
			}
			t.Parallel()
			g, err := Generate(nil, c.typ, c.bits, "me@test", nil)
			if err != nil {
				t.Fatal(err)
			}
			if g.Pub.Type() != c.algo {
				t.Errorf("algo = %s, want %s", g.Pub.Type(), c.algo)
			}
			info, err := Describe(g.Pub)
			if err != nil {
				t.Fatal(err)
			}
			if info.Bits != c.wantBits {
				t.Errorf("bits = %d, want %d", info.Bits, c.wantBits)
			}
			if !strings.HasPrefix(info.Fingerprint, "SHA256:") || len(info.Fingerprint) != len("SHA256:")+43 {
				t.Errorf("fingerprint %q is not an unpadded SHA256 fingerprint", info.Fingerprint)
			}
			if len(info.ID) != 12 {
				t.Errorf("id %q, want 12 hex digits", info.ID)
			}
			if !strings.Contains(string(g.PEM), "BEGIN OPENSSH PRIVATE KEY") {
				t.Errorf("private key is not in OpenSSH format")
			}
			p, err := ParsePrivate(g.PEM, nil)
			if err != nil {
				t.Fatal(err)
			}
			if string(p.Pub.Marshal()) != string(g.Pub.Marshal()) {
				t.Error("parsed private key does not match the public key")
			}
		})
	}
}

func TestGenerateRejects(t *testing.T) {
	for _, c := range []struct {
		typ  Type
		bits int
	}{
		{RSA, 1024}, {RSA, 2048}, {ECDSA, 255}, {Ed25519, 512}, {"dsa", 0}, {Ed25519SK, 0},
	} {
		if _, err := Generate(nil, c.typ, c.bits, "", nil); !errors.Is(err, ErrUnsupported) {
			t.Errorf("Generate(%s, %d) error = %v, want ErrUnsupported", c.typ, c.bits, err)
		}
	}
}

func TestGeneratePassphrase(t *testing.T) {
	g, err := Generate(nil, Ed25519, 0, "c", testPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	if !isEncrypted(g.PEM) {
		t.Error("key with a passphrase is not encrypted")
	}
	if _, err := ParsePrivate(g.PEM, nil); !errors.Is(err, ErrPassphraseNeeded) {
		t.Errorf("no passphrase: err = %v, want ErrPassphraseNeeded", err)
	}
	if _, err := ParsePrivate(g.PEM, []byte("wrong")); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("wrong passphrase: err = %v, want ErrWrongPassphrase", err)
	}
	p, err := ParsePrivate(g.PEM, testPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	if string(p.Pub.Marshal()) != string(g.Pub.Marshal()) {
		t.Error("decrypted key does not match")
	}
	if pub := PublicFromPrivate(g.PEM); pub == nil || string(pub.Marshal()) != string(g.Pub.Marshal()) {
		t.Error("PublicFromPrivate cannot read the clear public key of an encrypted key")
	}
}

// TestSSHKeygenInterop checks ferrybox's keys and fingerprints against the
// system ssh-keygen, both ways.
func TestSSHKeygenInterop(t *testing.T) {
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("no ssh-keygen")
	}
	dir := t.TempDir()
	for _, typ := range []Type{Ed25519, ECDSA, RSA} {
		g, err := Generate(nil, typ, 0, "interop@test", testPassphrase)
		if err != nil {
			t.Fatal(err)
		}
		priv := filepath.Join(dir, "ours_"+string(typ))
		writeFile(t, priv, g.PEM, 0o600)
		// ssh-keygen -y reads our encrypted private key with the passphrase.
		out, err := exec.Command(keygen, "-y", "-P", string(testPassphrase), "-f", priv).Output()
		if err != nil {
			t.Fatalf("%s: ssh-keygen -y: %v", typ, err)
		}
		pub, _, err := ParsePublic(out)
		if err != nil || string(pub.Marshal()) != string(g.Pub.Marshal()) {
			t.Fatalf("%s: ssh-keygen derived another public key (%v)", typ, err)
		}
		// ssh-keygen -l prints the same fingerprint.
		pubPath := priv + ".pub"
		writeFile(t, pubPath, []byte(AuthorizedLine(g.Pub, "interop@test")+"\n"), 0o644)
		out, err = exec.Command(keygen, "-l", "-E", "sha256", "-f", pubPath).Output()
		if err != nil {
			t.Fatalf("%s: ssh-keygen -l: %v", typ, err)
		}
		if !strings.Contains(string(out), Fingerprint(g.Pub)) {
			t.Errorf("%s: ssh-keygen says %q, we say %s", typ, out, Fingerprint(g.Pub))
		}
	}
	// And we read a key ssh-keygen made, encrypted, with its comment from .pub.
	theirs := filepath.Join(dir, "theirs")
	if out, err := exec.Command(keygen, "-q", "-t", "ed25519", "-C", "from-keygen", "-N", string(testPassphrase), "-f", theirs).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	data, _ := os.ReadFile(theirs)
	if _, err := ParsePrivate(data, nil); !errors.Is(err, ErrPassphraseNeeded) {
		t.Errorf("ssh-keygen key without passphrase: %v", err)
	}
	p, err := ParsePrivate(data, testPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	pubData, _ := os.ReadFile(theirs + ".pub")
	pub, comment, err := ParsePublic(pubData)
	if err != nil || comment != "from-keygen" || string(pub.Marshal()) != string(p.Pub.Marshal()) {
		t.Errorf("ssh-keygen .pub: comment %q, err %v", comment, err)
	}
}

func writeFile(t *testing.T, path string, data []byte, perm os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, data, perm); err != nil {
		t.Fatal(err)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for ; n > 0; n /= 10 {
		s = string(rune('0'+n%10)) + s
	}
	return s
}
