package store

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// MaxRetiredKeys is how many retired receipt keys the daemon keeps besides
// the active one (protocol.md, section 8.4): one receipt has at most 8
// signatures.
const MaxRetiredKeys = protocol.ReceiptMaxSignatures - 1

// receiptSecretPrefix names receipt keys in the secret store:
// sync.receipt.<first 8 bytes of the public key, hex>.
const receiptSecretPrefix = "sync.receipt."

// A ReceiptKey is one key the daemon signs receipts with.
type ReceiptKey struct {
	// Key is the public key, "ed25519:<base64url>".
	Key string `json:"key"`
	// Status is "active" or "retired".
	Status string `json:"status"`
	// Created is when it was made (RFC 3339).
	Created string `json:"created"`
	secret  string
}

// ReceiptKeys lists the receipt keys: the active one first, then the retired
// ones, newest first. That is the order receipts carry their signatures in.
func (s *Store) ReceiptKeys(ctx context.Context) ([]ReceiptKey, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT key, status, created_at, secret FROM sync_receipt_keys
		ORDER BY status = 'active' DESC, created_at DESC, key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReceiptKey
	for rows.Next() {
		var k ReceiptKey
		if err := rows.Scan(&k.Key, &k.Status, &k.Created, &k.secret); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// EnsureReceiptKey makes an active receipt key if there is none, and returns
// the keys.
func (s *Store) EnsureReceiptKey(ctx context.Context) ([]ReceiptKey, error) {
	s.keysMu.Lock()
	defer s.keysMu.Unlock()
	keys, err := s.ReceiptKeys(ctx)
	if err != nil || (len(keys) > 0 && keys[0].Status == "active") {
		return keys, err
	}
	if _, err := s.newReceiptKey(ctx, false); err != nil {
		return nil, err
	}
	return s.ReceiptKeys(ctx)
}

// RotateReceiptKey makes a new active receipt key; the active one becomes
// retired and keeps signing until it is deleted. It refuses when
// MaxRetiredKeys are already retired: delete one first.
func (s *Store) RotateReceiptKey(ctx context.Context) (ReceiptKey, error) {
	s.keysMu.Lock()
	defer s.keysMu.Unlock()
	keys, err := s.ReceiptKeys(ctx)
	if err != nil {
		return ReceiptKey{}, err
	}
	retired := 0
	for _, k := range keys {
		if k.Status == "retired" {
			retired++
		}
	}
	if len(keys) > 0 && keys[0].Status == "active" && retired >= MaxRetiredKeys {
		return ReceiptKey{}, fmt.Errorf("there are already %d retired receipt keys; delete one before rotating", retired)
	}
	return s.newReceiptKey(ctx, true)
}

// newReceiptKey stores a new key in the secret store, then records it as
// active (retiring the active one when retire is set). Called with keysMu.
func (s *Store) newReceiptKey(ctx context.Context, retire bool) (ReceiptKey, error) {
	if s.secrets == nil {
		return ReceiptKey{}, errors.New("receipt keys: no secret store")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return ReceiptKey{}, err
	}
	seed := priv.Seed()
	defer clear(seed)
	defer clear(priv)
	k := ReceiptKey{Key: protocol.KeyID(pub), Status: "active", Created: nowText(s.now()),
		secret: receiptSecretPrefix + hex.EncodeToString(pub[:8])}
	if err := s.secrets.Put(k.secret, seed); err != nil {
		return ReceiptKey{}, fmt.Errorf("receipt key: %w", err)
	}
	err = s.withTx(ctx, func(tx *dbTx) error {
		if retire {
			if _, err := tx.ExecContext(ctx, `UPDATE sync_receipt_keys SET status = 'retired' WHERE status = 'active'`); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO sync_receipt_keys (key, secret, status, created_at) VALUES (?, ?, 'active', ?)`,
			k.Key, k.secret, k.Created)
		return err
	})
	if err != nil {
		s.secrets.Delete(k.secret)
		return ReceiptKey{}, fmt.Errorf("receipt key: %w", err)
	}
	return k, nil
}

// DeleteReceiptKey deletes a retired receipt key: from then on no receipt
// carries its signature (protocol.md, section 8.4). The active key cannot be
// deleted; rotate first.
func (s *Store) DeleteReceiptKey(ctx context.Context, key string) error {
	s.keysMu.Lock()
	defer s.keysMu.Unlock()
	keys, err := s.ReceiptKeys(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(keys, func(k ReceiptKey) bool { return k.Key == key })
	if i < 0 {
		return fmt.Errorf("no receipt key %s", key)
	}
	if keys[i].Status == "active" {
		return errors.New("the active receipt key cannot be deleted; rotate first")
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sync_receipt_keys WHERE key = ?`, key); err != nil {
		return err
	}
	if err := s.secrets.Delete(keys[i].secret); err != nil {
		s.log.Warn("sync: deleted a receipt key but not its secret", "key", key, "err", err)
	}
	return nil
}

// signingKeys returns the private keys of every receipt key, in the order of
// ReceiptKeys, making the first key if there is none. Keys are read from the
// secret store once and kept; the list is read from the database each time,
// so a rotation by the CLI takes effect at the next receipt.
func (s *Store) signingKeys(ctx context.Context) ([]ed25519.PrivateKey, error) {
	if s.secrets == nil {
		return nil, errors.New("receipt keys: no secret store")
	}
	keys, err := s.EnsureReceiptKey(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(keys))
	for i, k := range keys {
		ids[i] = k.Key
	}
	s.keysMu.Lock()
	defer s.keysMu.Unlock()
	if slices.Equal(ids, s.keyIDs) {
		return s.keys, nil
	}
	have := map[string]ed25519.PrivateKey{}
	for i, id := range s.keyIDs {
		have[id] = s.keys[i]
	}
	out := make([]ed25519.PrivateKey, len(keys))
	for i, k := range keys {
		if p := have[k.Key]; p != nil {
			out[i] = p
			continue
		}
		seed, err := s.secrets.Get(k.secret)
		if err != nil {
			return nil, fmt.Errorf("receipt key %s: %w", k.Key, err)
		}
		if len(seed) != ed25519.SeedSize {
			clear(seed)
			return nil, fmt.Errorf("receipt key %s: the secret store holds %d bytes, want %d", k.Key, len(seed), ed25519.SeedSize)
		}
		p := ed25519.NewKeyFromSeed(seed)
		clear(seed)
		if protocol.KeyID(p.Public().(ed25519.PublicKey)) != k.Key {
			return nil, fmt.Errorf("receipt key %s: the secret store holds another key under %s", k.Key, k.secret)
		}
		out[i] = p
	}
	s.keyIDs, s.keys = ids, out
	return out, nil
}

// sign returns the response body for r, signed now with every receipt key.
func (s *Store) sign(ctx context.Context, r protocol.Receipt) ([]byte, error) {
	keys, err := s.signingKeys(ctx)
	if err != nil {
		return nil, err
	}
	return protocol.SignReceipt(r, keys...)
}
