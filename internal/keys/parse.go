package keys

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

// PublicInfo is what can be said about a key from its public half alone.
type PublicInfo struct {
	ID          string
	Type        Type
	Bits        int
	Fingerprint string
	// AuthorizedKey is the authorized_keys line without a comment.
	AuthorizedKey string
}

// Describe returns the type, size, fingerprint and ID of pub.
func Describe(pub ssh.PublicKey) (PublicInfo, error) {
	typ, bits, err := typeAndBits(pub)
	if err != nil {
		return PublicInfo{}, err
	}
	sum := sha256.Sum256(pub.Marshal())
	return PublicInfo{
		ID:            hex.EncodeToString(sum[:6]),
		Type:          typ,
		Bits:          bits,
		Fingerprint:   ssh.FingerprintSHA256(pub),
		AuthorizedKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))),
	}, nil
}

// Fingerprint returns pub's SHA256 fingerprint as ssh-keygen -l prints it.
func Fingerprint(pub ssh.PublicKey) string { return ssh.FingerprintSHA256(pub) }

// AuthorizedLine returns pub as one authorized_keys line ending in comment
// (left off when empty), without a trailing newline.
func AuthorizedLine(pub ssh.PublicKey, comment string) string {
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	if c := oneLine(comment); c != "" {
		line += " " + c
	}
	return line
}

func typeAndBits(pub ssh.PublicKey) (Type, int, error) {
	switch pub.Type() {
	case ssh.KeyAlgoED25519:
		return Ed25519, 256, nil
	case ssh.KeyAlgoSKED25519:
		return Ed25519SK, 256, nil
	case ssh.KeyAlgoSKECDSA256:
		return ECDSASK, 256, nil
	}
	cpk, ok := pub.(ssh.CryptoPublicKey)
	if !ok {
		return "", 0, fmt.Errorf("%w: %s", ErrUnsupported, pub.Type())
	}
	switch k := cpk.CryptoPublicKey().(type) {
	case *rsa.PublicKey:
		return RSA, k.N.BitLen(), nil
	case *ecdsa.PublicKey:
		return ECDSA, k.Curve.Params().BitSize, nil
	}
	return "", 0, fmt.Errorf("%w: %s", ErrUnsupported, pub.Type())
}

// ParsePublic parses an OpenSSH public key: the contents of a .pub file or one
// authorized_keys line. It returns the key and its comment.
func ParsePublic(data []byte) (ssh.PublicKey, string, error) {
	pub, comment, _, _, err := ssh.ParseAuthorizedKey(data)
	if err != nil {
		return nil, "", fmt.Errorf("keys: not an OpenSSH public key: %w", err)
	}
	return pub, comment, nil
}

// Private is a parsed private key.
type Private struct {
	// Key is a crypto.Signer: *ed25519.PrivateKey, *rsa.PrivateKey or
	// *ecdsa.PrivateKey. Nil for security keys, whose private half never
	// leaves the device.
	Key crypto.Signer
	Pub ssh.PublicKey
}

// ParsePrivate parses a PEM private key in OpenSSH, PKCS#1, PKCS#8 or SEC 1
// form, decrypting it with passphrase when it is encrypted. With an empty
// passphrase an encrypted key returns ErrPassphraseNeeded; a wrong one returns
// ErrWrongPassphrase.
func ParsePrivate(data, passphrase []byte) (*Private, error) {
	var (
		raw any
		err error
	)
	if len(passphrase) == 0 {
		raw, err = ssh.ParseRawPrivateKey(data)
	} else {
		raw, err = ssh.ParseRawPrivateKeyWithPassphrase(data, passphrase)
		// x/crypto says "not an encrypted key" for PEM keys and "key is not
		// password protected" for OpenSSH ones.
		if err != nil && (strings.Contains(err.Error(), "not an encrypted key") || strings.Contains(err.Error(), "not password protected")) {
			// A passphrase given for a plain key is not an error.
			raw, err = ssh.ParseRawPrivateKey(data)
		}
	}
	if err != nil {
		return nil, privateKeyError(err)
	}
	var signer crypto.Signer
	switch k := raw.(type) {
	case *ed25519.PrivateKey:
		signer = *k
	case ed25519.PrivateKey:
		signer = k
	case *rsa.PrivateKey:
		signer = k
	case *ecdsa.PrivateKey:
		signer = k
	default:
		return nil, fmt.Errorf("%w: private key of type %T", ErrUnsupported, raw)
	}
	pub, err := ssh.NewPublicKey(signer.Public())
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	return &Private{Key: signer, Pub: pub}, nil
}

func privateKeyError(err error) error {
	var missing *ssh.PassphraseMissingError
	switch {
	case errors.As(err, &missing):
		return ErrPassphraseNeeded
	case errors.Is(err, x509.IncorrectPasswordError):
		return ErrWrongPassphrase
	}
	// x/crypto reports a wrong passphrase on OpenSSH keys as a decryption
	// check failure rather than IncorrectPasswordError.
	if strings.Contains(err.Error(), "decryption failed") || strings.Contains(err.Error(), "incorrect passphrase") {
		return ErrWrongPassphrase
	}
	return fmt.Errorf("%w: cannot read the private key: %w", ErrNotAKey, err)
}

// PublicFromPrivate returns the public key embedded in an OpenSSH private key
// without decrypting it (OpenSSH keeps it in the clear). It returns nil for
// other formats or when the file does not carry one.
func PublicFromPrivate(data []byte) ssh.PublicKey {
	_, err := ssh.ParseRawPrivateKey(data)
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) && missing.PublicKey != nil {
		return missing.PublicKey
	}
	if err == nil {
		if p, err := ParsePrivate(data, nil); err == nil {
			return p.Pub
		}
	}
	return openSSHPublic(data)
}

// openSSHPublic reads the clear public key from an "openssh-key-v1" block,
// which works for key types x/crypto cannot parse (security keys).
func openSSHPublic(data []byte) ssh.PublicKey {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "OPENSSH PRIVATE KEY" {
		return nil
	}
	const magic = "openssh-key-v1\x00"
	b := block.Bytes
	if !bytes.HasPrefix(b, []byte(magic)) {
		return nil
	}
	b = b[len(magic):]
	// ciphername, kdfname, kdfoptions, then a uint32 key count and the first
	// public key, each string as a uint32 length and the bytes.
	for range 3 {
		var ok bool
		if _, b, ok = sshString(b); !ok {
			return nil
		}
	}
	if len(b) < 4 {
		return nil
	}
	b = b[4:]
	blob, _, ok := sshString(b)
	if !ok {
		return nil
	}
	pub, err := ssh.ParsePublicKey(blob)
	if err != nil {
		return nil
	}
	return pub
}

func sshString(b []byte) (s, rest []byte, ok bool) {
	if len(b) < 4 {
		return nil, nil, false
	}
	n := int(b[0])<<24 | int(b[1])<<16 | int(b[2])<<8 | int(b[3])
	if n < 0 || len(b)-4 < n {
		return nil, nil, false
	}
	return b[4 : 4+n], b[4+n:], true
}

// LooksPrivate reports whether data starts like a PEM private key.
func LooksPrivate(data []byte) bool {
	block, _ := pem.Decode(data)
	return block != nil && strings.HasSuffix(block.Type, "PRIVATE KEY")
}

// isEncrypted reports whether a PEM private key is passphrase protected: an
// OpenSSH key whose cipher is not "none", or a legacy PEM key with
// Proc-Type ENCRYPTED.
func isEncrypted(data []byte) bool {
	block, _ := pem.Decode(data)
	if block == nil {
		return false
	}
	if block.Type != "OPENSSH PRIVATE KEY" {
		return strings.Contains(block.Headers["Proc-Type"], "ENCRYPTED")
	}
	b, ok := bytes.CutPrefix(block.Bytes, []byte("openssh-key-v1\x00"))
	if !ok {
		return false
	}
	cipher, _, ok := sshString(b)
	return ok && string(cipher) != "none"
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
