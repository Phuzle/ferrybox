package probe

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// InboxFile is where ferrybox leaves a sealed Config: written under another
// name in Inbox, then renamed (unit.PutConfig does it).
const InboxFile = Inbox + "/config"

// MaxSealed is the largest sealed Config that a probe takes.
const MaxSealed = 512 << 10

// A sealed Config is sealedMagic and then HPKE's encapsulated key and
// ciphertext: X25519, HKDF-SHA256, ChaCha20-Poly1305, base mode.
const (
	sealedMagic = "FBXPROBE1\n"
	sealedInfo  = "ferrybox-probe config 1"
)

// ErrSealed is the answer to everything that does not open: another key, a
// cut file, or no sealed Config at all.
var ErrSealed = errors.New("this is not sealed for this probe")

// NewKey makes a probe's private key, in base64.
func NewKey() (string, error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k.Bytes()), nil
}

func privateKey(private string) (*ecdh.PrivateKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(private))
	if err != nil {
		return nil, errors.New("this is no private key of a probe")
	}
	k, err := ecdh.X25519().NewPrivateKey(b)
	if err != nil {
		return nil, errors.New("this is no private key of a probe")
	}
	return k, nil
}

// PublicKey is Head.Key for a private key.
func PublicKey(private string) (string, error) {
	k, err := privateKey(private)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k.PublicKey().Bytes()), nil
}

// Seal encrypts c for the probe with this Head.Key. Only that probe can open
// it, not even who sealed it.
func Seal(key string, c Config) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		return nil, errors.New("the probe's key is not one")
	}
	pub, err := ecdh.X25519().NewPublicKey(b)
	if err != nil {
		return nil, errors.New("the probe's key is not one")
	}
	to, err := hpke.NewDHKEMPublicKey(pub)
	if err != nil {
		return nil, err
	}
	text, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	sealed, err := hpke.Seal(to, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), []byte(sealedInfo), text)
	if err != nil {
		return nil, err
	}
	if len(sealedMagic)+len(sealed) > MaxSealed {
		return nil, fmt.Errorf("the settings for the probe are too large (%d KB)", len(sealed)>>10)
	}
	return append([]byte(sealedMagic), sealed...), nil
}

// Open is Seal's other way, with the probe's private key.
func Open(private string, sealed []byte) (Config, error) {
	k, err := privateKey(private)
	if err != nil {
		return Config{}, err
	}
	from, err := hpke.NewDHKEMPrivateKey(k)
	if err != nil {
		return Config{}, err
	}
	rest, ok := bytes.CutPrefix(sealed, []byte(sealedMagic))
	if !ok || len(sealed) > MaxSealed {
		return Config{}, ErrSealed
	}
	text, err := hpke.Open(from, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), []byte(sealedInfo), rest)
	if err != nil {
		return Config{}, ErrSealed
	}
	var c Config
	// The error is not passed on: it could quote what is inside.
	if json.Unmarshal(text, &c) != nil {
		return Config{}, errors.New("what is sealed cannot be read")
	}
	return c, nil
}
