package keys

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"testing"

	"golang.org/x/crypto/ssh"
)

// TestParsePEMFormats covers the PEM forms other tools write: PKCS#1 RSA,
// SEC 1 EC, PKCS#8, and legacy encrypted PEM.
func TestParsePEMFormats(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048) // import accepts any size
	if err != nil {
		t.Fatal(err)
	}
	ecKey, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	_, edKey, _ := ed25519.GenerateKey(rand.Reader)

	pkcs8 := func(k any) []byte {
		der, err := x509.MarshalPKCS8PrivateKey(k)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	}
	ecDER, _ := x509.MarshalECPrivateKey(ecKey)
	//lint:ignore SA1019 legacy encrypted PEM is what old tools wrote; import must read it
	encBlock, err := x509.EncryptPEMBlock(rand.Reader, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(rsaKey), testPassphrase, x509.PEMCipherAES256) //nolint:staticcheck
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		data []byte
		pass []byte
		want ssh.PublicKey
		bits int
		typ  Type
	}{
		{"pkcs1 rsa", pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)}), nil, mustPub(t, &rsaKey.PublicKey), 2048, RSA},
		{"sec1 ec", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: ecDER}), nil, mustPub(t, &ecKey.PublicKey), 384, ECDSA},
		{"pkcs8 ed25519", pkcs8(edKey), nil, mustPub(t, edKey.Public()), 256, Ed25519},
		{"pkcs8 ecdsa", pkcs8(ecKey), nil, mustPub(t, &ecKey.PublicKey), 384, ECDSA},
		{"encrypted pem", pem.EncodeToMemory(encBlock), testPassphrase, mustPub(t, &rsaKey.PublicKey), 2048, RSA},
		{"passphrase for a plain key", pkcs8(edKey), testPassphrase, mustPub(t, edKey.Public()), 256, Ed25519},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, err := ParsePrivate(c.data, c.pass)
			if err != nil {
				t.Fatal(err)
			}
			if string(p.Pub.Marshal()) != string(c.want.Marshal()) {
				t.Error("wrong public key")
			}
			info, err := Describe(p.Pub)
			if err != nil {
				t.Fatal(err)
			}
			if info.Bits != c.bits || info.Type != c.typ {
				t.Errorf("got %s %d, want %s %d", info.Type, info.Bits, c.typ, c.bits)
			}
		})
	}

	enc := pem.EncodeToMemory(encBlock)
	if _, err := ParsePrivate(enc, nil); !errors.Is(err, ErrPassphraseNeeded) {
		t.Errorf("encrypted pem without passphrase: %v", err)
	}
	if _, err := ParsePrivate(enc, []byte("nope")); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("encrypted pem with wrong passphrase: %v", err)
	}
	if PublicFromPrivate(enc) != nil {
		t.Error("an encrypted PEM key has no clear public key")
	}
}

func TestParseRejectsJunk(t *testing.T) {
	for _, data := range [][]byte{nil, []byte("hello"), []byte("-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n")} {
		if _, err := ParsePrivate(data, nil); err == nil {
			t.Errorf("ParsePrivate(%q) = nil error", data)
		}
		if _, _, err := ParsePublic(data); err == nil {
			t.Errorf("ParsePublic(%q) = nil error", data)
		}
	}
}

func TestAuthorizedLine(t *testing.T) {
	g, err := Generate(nil, Ed25519, 0, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	line := AuthorizedLine(g.Pub, "  two\nlines ")
	pub, comment, err := ParsePublic([]byte(line))
	if err != nil || comment != "two lines" || string(pub.Marshal()) != string(g.Pub.Marshal()) {
		t.Errorf("line %q: comment %q err %v", line, comment, err)
	}
	if bare := AuthorizedLine(g.Pub, ""); bare[len(bare)-1] == ' ' {
		t.Errorf("trailing space in %q", bare)
	}
}

func mustPub(t *testing.T, k any) ssh.PublicKey {
	t.Helper()
	pub, err := ssh.NewPublicKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return pub
}
