package keys

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// Fixes from the T-03/T-04 review (T-10).

func TestImportRefusesWeakRSA(t *testing.T) {
	ctx := context.Background()
	m, st := newTestManager(t, NewMemRepo())
	dir := t.TempDir()
	for _, bits := range []int{1024, 2047} {
		k, err := rsa.GenerateKey(rand.Reader, bits)
		if err != nil {
			t.Fatal(err)
		}
		priv := filepath.Join(dir, "weak")
		writeFile(t, priv, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}), 0o600)
		if _, err := m.Import(ctx, ImportRequest{Path: priv}); !errors.Is(err, ErrWeakKey) {
			t.Errorf("RSA %d private: %v", bits, err)
		}
		pub := filepath.Join(dir, "weak.pub")
		writeFile(t, pub, []byte(AuthorizedLine(mustPub(t, &k.PublicKey), "")+"\n"), 0o644)
		if _, err := m.Import(ctx, ImportRequest{Path: pub}); !errors.Is(err, ErrWeakKey) {
			t.Errorf("RSA %d .pub: %v", bits, err)
		}
		os.Remove(priv)
		os.Remove(pub)
	}
	if ids, _ := st.List(); len(ids) != 0 {
		t.Errorf("weak keys reached the store: %v", ids)
	}
	// 2048 is still accepted (the CLI warns).
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	priv := filepath.Join(dir, "ok2048")
	writeFile(t, priv, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}), 0o600)
	if got, err := m.Import(ctx, ImportRequest{Path: priv}); err != nil || got.Bits != 2048 {
		t.Errorf("RSA 2048: %+v %v", got, err)
	}
}

func TestImportReadsOnlySmallRegularFiles(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestManager(t, NewMemRepo())
	dir := t.TempDir()
	if _, err := m.Import(ctx, ImportRequest{Path: dir}); err == nil {
		t.Error("imported a directory")
	}
	big := filepath.Join(dir, "big")
	writeFile(t, big, make([]byte, store.MaxSecretSize+1), 0o600)
	if _, err := m.Import(ctx, ImportRequest{Path: big}); err == nil {
		t.Error("imported a file over MaxSecretSize")
	}
}

func TestFileKeyNeverReplacesPub(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestManager(t, NewMemRepo())
	if err := os.MkdirAll(m.FileDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pub := filepath.Join(m.FileDir, "taken.pub")
	writeFile(t, pub, []byte("someone else's\n"), 0o644)
	if _, err := m.New(ctx, NewRequest{Name: "taken", File: true}); err == nil {
		t.Fatal("New replaced an existing .pub")
	}
	if data, _ := os.ReadFile(pub); string(data) != "someone else's\n" {
		t.Errorf(".pub changed: %q", data)
	}
	if _, err := os.Stat(filepath.Join(m.FileDir, "taken")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("private key file left behind: %v", err)
	}
}

// flakyStore fails the first Delete, as a locked Keychain might.
type flakyStore struct {
	store.Store
	failed bool
}

func (s *flakyStore) Delete(id string) error {
	if !s.failed {
		s.failed = true
		return store.ErrUnavailable
	}
	return s.Store.Delete(id)
}

func TestRemoveCanBeRetried(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemory()
	fs := &flakyStore{Store: mem}
	m := NewManager(fs, NewMemRepo(), t.TempDir())
	k, err := m.New(ctx, NewRequest{Name: "k", Passphrase: testPassphrase})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(k); err == nil {
		t.Fatal("Remove ignored a store failure")
	}
	if _, err := m.Resolve("k"); err != nil {
		t.Errorf("key no longer listed after a failed Remove: %v", err)
	}
	if err := m.Remove(k); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if ids, _ := mem.List(); len(ids) != 0 {
		t.Errorf("secrets left: %v", ids)
	}
	if _, err := m.Resolve("k"); !errors.Is(err, ErrNotFound) {
		t.Errorf("still listed: %v", err)
	}
}
