package protocol

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Receipt constants (docs/protocol.md, section 8).
const (
	ReceiptType = "ferrybox.receipt.v1"
	// ReceiptPrefix comes before the receipt's canonical JSON in the signed
	// message, so a receipt signature can never pass for another message.
	ReceiptPrefix = "ferrybox-receipt-v1\n"
)

// A Receipt is the daemon's signed promise that a snapshot is committed: the
// manifest and every blob it names are stored and verified.
type Receipt struct {
	Type      string `json:"type"`
	Protocol  int    `json:"protocol"`
	Key       string `json:"key"`
	Tenant    string `json:"tenant"`
	Job       string `json:"job"`
	Tag       string `json:"tag"`
	Manifest  string `json:"manifest"`
	Files     int64  `json:"files"`
	Bytes     int64  `json:"bytes"`
	Blobs     int64  `json:"blobs"`
	Committed string `json:"committed"`
}

// A SignedReceipt is what the daemon returns when it commits a snapshot.
type SignedReceipt struct {
	Receipt   Receipt `json:"receipt"`
	Signature string  `json:"signature"`
}

// KeyID names an Ed25519 public key: "ed25519:" and the raw 32-byte key in
// unpadded base64url.
func KeyID(pub ed25519.PublicKey) string {
	return "ed25519:" + base64.RawURLEncoding.EncodeToString(pub)
}

// ParseKeyID returns the public key a KeyID names.
func ParseKeyID(s string) (ed25519.PublicKey, error) {
	rest, ok := strings.CutPrefix(s, "ed25519:")
	if !ok {
		return nil, fmt.Errorf("receipt key %q: want ed25519:<base64url>", s)
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(rest)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("receipt key %q: want 32 bytes of unpadded base64url", s)
	}
	return ed25519.PublicKey(b), nil
}

// SignReceipt fills in the type, protocol and key, and signs r.
func SignReceipt(priv ed25519.PrivateKey, r Receipt) (SignedReceipt, error) {
	r.Type = ReceiptType
	r.Protocol = Version
	r.Key = KeyID(priv.Public().(ed25519.PublicKey))
	if !ValidName(r.Tenant) || !ValidName(r.Job) || !ValidTag(r.Tag) || !ValidDigest(r.Manifest) ||
		!isCanonicalTime(r.Committed) {
		return SignedReceipt{}, errors.New("receipt: bad tenant, job, tag, manifest or committed time")
	}
	c, err := Marshal(r)
	if err != nil {
		return SignedReceipt{}, err
	}
	sig := ed25519.Sign(priv, append([]byte(ReceiptPrefix), c...))
	return SignedReceipt{Receipt: r, Signature: base64.RawURLEncoding.EncodeToString(sig)}, nil
}

// VerifyReceipt checks a commit response body ({"receipt": {...},
// "signature": "..."}) against the trusted keys, and returns the receipt.
//
// The signature covers the canonical JSON of the receipt object as received,
// fields this version does not know included.
func VerifyReceipt(body []byte, trusted ...ed25519.PublicKey) (*Receipt, error) {
	var raw struct {
		Receipt   json.RawMessage `json:"receipt"`
		Signature string          `json:"signature"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("receipt: %w", err)
	}
	g, err := decode(raw.Receipt)
	if err != nil {
		return nil, fmt.Errorf("receipt: %w", err)
	}
	c, err := Canonical(g)
	if err != nil {
		return nil, fmt.Errorf("receipt: %w", err)
	}
	var r Receipt
	if err := json.Unmarshal(c, &r); err != nil {
		return nil, fmt.Errorf("receipt: %w", err)
	}
	if r.Type != ReceiptType {
		return nil, fmt.Errorf("receipt: type %q, want %q", r.Type, ReceiptType)
	}
	pub, err := ParseKeyID(r.Key)
	if err != nil {
		return nil, err
	}
	if !trustedKey(pub, trusted) {
		return nil, fmt.Errorf("receipt: signed by %s, which is not trusted", r.Key)
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(raw.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, errors.New("receipt: signature must be 64 bytes of unpadded base64url")
	}
	if !ed25519.Verify(pub, append([]byte(ReceiptPrefix), c...), sig) {
		return nil, errors.New("receipt: bad signature")
	}
	return &r, nil
}

func trustedKey(pub ed25519.PublicKey, trusted []ed25519.PublicKey) bool {
	for _, t := range trusted {
		if pub.Equal(t) {
			return true
		}
	}
	return false
}
