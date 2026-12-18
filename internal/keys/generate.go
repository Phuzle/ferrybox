package keys

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"fmt"
	"io"

	"golang.org/x/crypto/ssh"
)

// DefaultBits returns the size ferrybox picks for t when none is given.
func DefaultBits(t Type) int {
	switch t {
	case RSA:
		return 3072
	case ECDSA:
		return 256
	}
	return 256
}

// CheckBits reports whether ferrybox generates keys of type t with bits.
// bits 0 means the default.
func CheckBits(t Type, bits int) (int, error) {
	if bits == 0 {
		bits = DefaultBits(t)
	}
	ok := false
	switch t {
	case Ed25519, Ed25519SK, ECDSASK:
		ok = bits == 256
	case RSA:
		ok = bits == 3072 || bits == 4096
	case ECDSA:
		ok = bits == 256 || bits == 384 || bits == 521
	default:
		return 0, fmt.Errorf("%w: type %q (want ed25519, rsa, ecdsa, ed25519-sk or ecdsa-sk)", ErrUnsupported, t)
	}
	if !ok {
		return 0, fmt.Errorf("%w: %s keys of %d bits (%s)", ErrUnsupported, t, bits, allowedBits(t))
	}
	return bits, nil
}

func allowedBits(t Type) string {
	switch t {
	case RSA:
		return "rsa: 3072 or 4096"
	case ECDSA:
		return "ecdsa: 256, 384 or 521"
	}
	return string(t) + ": 256 only"
}

// Generated is a new key pair. PEM is the private key in OpenSSH format,
// encrypted when a passphrase was given.
type Generated struct {
	Private crypto.Signer
	Pub     ssh.PublicKey
	PEM     []byte
}

// Generate makes a software key pair of type t (Ed25519, RSA or ECDSA) and
// returns it with its private key marshalled in OpenSSH format with comment,
// encrypted with passphrase unless that is empty. rnd defaults to
// crypto/rand. Security keys are made by GenerateSecurityKey instead.
func Generate(rnd io.Reader, t Type, bits int, comment string, passphrase []byte) (*Generated, error) {
	if t == "" {
		t = Ed25519
	}
	if t.SecurityKey() {
		return nil, fmt.Errorf("%w: %s keys are made on the security key (GenerateSecurityKey)", ErrUnsupported, t)
	}
	bits, err := CheckBits(t, bits)
	if err != nil {
		return nil, err
	}
	if rnd == nil {
		rnd = rand.Reader
	}
	var priv crypto.Signer
	switch t {
	case Ed25519:
		_, k, err := ed25519.GenerateKey(rnd)
		if err != nil {
			return nil, err
		}
		priv = k
	case RSA:
		k, err := rsa.GenerateKey(rnd, bits)
		if err != nil {
			return nil, err
		}
		priv = k
	case ECDSA:
		k, err := ecdsa.GenerateKey(curve(bits), rnd)
		if err != nil {
			return nil, err
		}
		priv = k
	}
	pemBytes, err := MarshalPrivate(priv, comment, passphrase)
	if err != nil {
		return nil, err
	}
	pub, err := ssh.NewPublicKey(priv.Public())
	if err != nil {
		return nil, err
	}
	return &Generated{Private: priv, Pub: pub, PEM: pemBytes}, nil
}

// MarshalPrivate writes priv as an OpenSSH private key, encrypted with
// passphrase (bcrypt KDF, aes256-ctr, as ssh-keygen does) unless it is empty.
func MarshalPrivate(priv crypto.Signer, comment string, passphrase []byte) ([]byte, error) {
	var (
		block *pem.Block
		err   error
	)
	if len(passphrase) > 0 {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, oneLine(comment), passphrase)
	} else {
		block, err = ssh.MarshalPrivateKey(priv, oneLine(comment))
	}
	if err != nil {
		return nil, fmt.Errorf("keys: marshal private key: %w", err)
	}
	return pem.EncodeToMemory(block), nil
}

func curve(bits int) elliptic.Curve {
	switch bits {
	case 384:
		return elliptic.P384()
	case 521:
		return elliptic.P521()
	}
	return elliptic.P256()
}
