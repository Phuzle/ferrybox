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
	// ReceiptMaxSignatures is how many signatures one receipt may carry (one
	// per daemon key during a rotation).
	ReceiptMaxSignatures = 8
	// ReceiptMaxBytes caps a receipt body, like any JSON body (section 7.3).
	ReceiptMaxBytes = 1 << 20
)

// A Receipt is the daemon's signed statement that a snapshot is committed:
// the manifest and every blob it names are stored and verified.
type Receipt struct {
	Type      string `json:"type"`
	Protocol  int    `json:"protocol"`
	Tenant    string `json:"tenant"`
	Job       string `json:"job"`
	Tag       string `json:"tag"`
	Manifest  string `json:"manifest"`
	Files     int64  `json:"files"`
	Bytes     int64  `json:"bytes"`
	Blobs     int64  `json:"blobs"`
	Committed string `json:"committed"`
}

// A Signature is one daemon key's signature of a receipt.
type Signature struct {
	Key       string `json:"key"`
	Signature string `json:"signature"`
}

// receiptFields are the receipt's required fields; receiptKeys every key a
// receipt body may use, for the case check.
var (
	receiptFields = []string{"type", "protocol", "tenant", "job", "tag", "manifest", "files", "bytes", "blobs", "committed"}
	receiptKeys   = append([]string{"receipt", "signatures", "key", "signature"}, receiptFields...)
)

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

func (r *Receipt) validate() error {
	switch {
	case r.Type != ReceiptType:
		return fmt.Errorf("type %q, want %q", r.Type, ReceiptType)
	case r.Protocol != Version:
		return fmt.Errorf("protocol %d, want %d", r.Protocol, Version)
	case !ValidName(r.Tenant) || !ValidName(r.Job):
		return errors.New("bad tenant or job")
	case !ValidTag(r.Tag) || r.Tag == "latest":
		return fmt.Errorf("bad tag %q", r.Tag)
	case !ValidDigest(r.Manifest):
		return fmt.Errorf("bad manifest %q", r.Manifest)
	case r.Files < 0 || r.Bytes < 0 || r.Blobs < 0:
		return errors.New("negative count")
	case !isCanonicalTime(r.Committed):
		return fmt.Errorf("committed %q is not a canonical UTC time", r.Committed)
	}
	return nil
}

// SignReceipt fills in the type and protocol, signs r with every key (the
// active key and any older ones still held), and returns the canonical
// response body.
func SignReceipt(r Receipt, keys ...ed25519.PrivateKey) ([]byte, error) {
	r.Type = ReceiptType
	r.Protocol = Version
	if err := r.validate(); err != nil {
		return nil, fmt.Errorf("receipt: %w", err)
	}
	if len(keys) == 0 || len(keys) > ReceiptMaxSignatures {
		return nil, fmt.Errorf("receipt: 1 to %d keys, got %d", ReceiptMaxSignatures, len(keys))
	}
	c, err := Marshal(r)
	if err != nil {
		return nil, err
	}
	msg := append([]byte(ReceiptPrefix), c...)
	sigs := make([]Signature, len(keys))
	for i, k := range keys {
		sigs[i] = Signature{
			Key:       KeyID(k.Public().(ed25519.PublicKey)),
			Signature: base64.RawURLEncoding.EncodeToString(ed25519.Sign(k, msg)),
		}
	}
	return Marshal(struct {
		Receipt    Receipt     `json:"receipt"`
		Signatures []Signature `json:"signatures"`
	}{r, sigs})
}

// Expect is what the client committed or asked for. Tenant and Job are
// required; Tag and Manifest are checked when set (a GET of "latest" knows
// neither).
type Expect struct {
	Tenant   string `json:"tenant"`
	Job      string `json:"job"`
	Tag      string `json:"tag,omitempty"`
	Manifest string `json:"manifest,omitempty"`
}

// VerifyReceipt checks a commit or snapshot response body against what the
// client expects and the keys it trusts, and returns the receipt
// (docs/protocol.md, section 8.2):
//   - the body must be canonical JSON, byte for byte;
//   - the receipt must have every field, valid, and match want;
//   - at least one signature must be by a trusted key, and every signature by
//     a trusted key must verify. Signatures by other keys are ignored.
func VerifyReceipt(body []byte, want Expect, trusted ...ed25519.PublicKey) (*Receipt, error) {
	fail := func(format string, a ...any) (*Receipt, error) {
		return nil, fmt.Errorf("receipt: "+format, a...)
	}
	if want.Tenant == "" || want.Job == "" {
		return fail("caller must say which tenant and job it expects")
	}
	if len(trusted) == 0 {
		return fail("no trusted keys")
	}
	if len(body) > ReceiptMaxBytes {
		return fail("%d bytes, over the %d limit", len(body), ReceiptMaxBytes)
	}
	if err := CheckCanonical(body); err != nil {
		return fail("%v", err)
	}
	g, _ := decode(body) // cannot fail after CheckCanonical
	if err := checkKeys(g, receiptKeys); err != nil {
		return fail("%v", err)
	}
	top, ok := g.(map[string]any)
	if !ok {
		return fail("body is not an object")
	}
	rg, ok := top["receipt"].(map[string]any)
	if !ok {
		return fail("no receipt object")
	}
	for _, f := range receiptFields {
		if _, ok := rg[f]; !ok {
			return fail("missing field %q", f)
		}
	}
	c, err := Canonical(rg)
	if err != nil {
		return fail("%v", err)
	}
	var r Receipt
	if err := json.Unmarshal(c, &r); err != nil {
		return fail("%v", err)
	}
	if err := r.validate(); err != nil {
		return fail("%v", err)
	}
	switch {
	case r.Tenant != want.Tenant:
		return fail("for tenant %q, want %q", r.Tenant, want.Tenant)
	case r.Job != want.Job:
		return fail("for job %q, want %q", r.Job, want.Job)
	case want.Tag != "" && r.Tag != want.Tag:
		return fail("for tag %q, want %q", r.Tag, want.Tag)
	case want.Manifest != "" && r.Manifest != want.Manifest:
		return fail("for manifest %s, want %s", r.Manifest, want.Manifest)
	}

	var sigs []Signature
	raw, _ := json.Marshal(top["signatures"])
	if err := json.Unmarshal(raw, &sigs); err != nil || len(sigs) == 0 || len(sigs) > ReceiptMaxSignatures {
		return fail("want 1 to %d signatures", ReceiptMaxSignatures)
	}
	msg := append([]byte(ReceiptPrefix), c...)
	seen := map[string]bool{}
	good := 0
	for _, s := range sigs {
		pub, err := ParseKeyID(s.Key)
		if err != nil {
			return fail("%v", err)
		}
		if seen[s.Key] {
			return fail("two signatures by %s", s.Key)
		}
		seen[s.Key] = true
		if !trustedKey(pub, trusted) {
			continue
		}
		sig, err := base64.RawURLEncoding.Strict().DecodeString(s.Signature)
		if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(pub, msg, sig) {
			return fail("bad signature by %s", s.Key)
		}
		good++
	}
	if good == 0 {
		return fail("no signature by a trusted key")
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
