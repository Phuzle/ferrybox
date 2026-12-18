package keys

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// repos runs f against each Repo: in memory and in a fresh SQLite file.
func repos(t *testing.T, f func(t *testing.T, r Repo)) {
	t.Run("mem", func(t *testing.T) { f(t, NewMemRepo()) })
	t.Run("sql", func(t *testing.T) { f(t, newSQLRepo(t)) })
}

func newSQLRepo(t *testing.T) *SQLRepo {
	t.Helper()
	r := db.NewRegistry()
	RegisterMigrations(r)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "ferrybox.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return NewSQLRepo(d.DB)
}

func newTestManager(t *testing.T, r Repo) (*Manager, store.Store) {
	t.Helper()
	home := t.TempDir()
	st := store.NewMemory()
	m := NewManager(st, r, home)
	m.Now = func() time.Time { return time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC) }
	return m, st
}

func secretIDs(t *testing.T, st store.Store) []string {
	t.Helper()
	ids, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func TestManagerNew(t *testing.T) {
	repos(t, func(t *testing.T, r Repo) {
		ctx := context.Background()
		m, st := newTestManager(t, r)

		k, err := m.New(ctx, NewRequest{Comment: "me@test"})
		if err != nil {
			t.Fatal(err)
		}
		if k.Name != "id_ed25519" || k.Type != Ed25519 || k.Bits != 256 || k.Location != InStore || k.Encrypted {
			t.Errorf("default key: %+v", k)
		}
		if !strings.HasSuffix(k.PublicKey, " me@test") || !k.Created.Equal(m.Now()) {
			t.Errorf("public key %q, created %v", k.PublicKey, k.Created)
		}
		if got := secretIDs(t, st); !slices.Equal(got, []string{"key:" + k.ID}) {
			t.Errorf("store ids = %v", got)
		}

		// A second default name is made unique; an explicit taken name fails.
		k2, err := m.New(ctx, NewRequest{})
		if err != nil || k2.Name != "id_ed25519-2" {
			t.Fatalf("second key: %q, %v", k2.Name, err)
		}
		if _, err := m.New(ctx, NewRequest{Name: "id_ed25519"}); !errors.Is(err, ErrNameTaken) {
			t.Errorf("taken name: %v", err)
		}
		if _, err := m.New(ctx, NewRequest{Name: "bad name"}); err == nil {
			t.Error("a name with a space was accepted")
		}

		// Passphrase: encrypted in the store, passphrase kept beside it.
		kp, err := m.New(ctx, NewRequest{Name: "deploy", Type: ECDSA, Bits: 384, Passphrase: testPassphrase})
		if err != nil {
			t.Fatal(err)
		}
		if !kp.Encrypted || kp.Bits != 384 {
			t.Errorf("encrypted key: %+v", kp)
		}
		pemBytes, pass, err := m.PrivatePEM(kp)
		if err != nil {
			t.Fatal(err)
		}
		if !isEncrypted(pemBytes) || !bytes.Equal(pass, testPassphrase) {
			t.Error("stored key is not encrypted with the kept passphrase")
		}
		signWith(t, m, kp)

		// File keys: 0600 file plus .pub in FileDir, nothing in the store.
		kf, err := m.New(ctx, NewRequest{Name: "for-git", File: true})
		if err != nil {
			t.Fatal(err)
		}
		if kf.Location != InFile || kf.Path != filepath.Join(m.FileDir, "for-git") {
			t.Errorf("file key: %+v", kf)
		}
		st0, err := os.Stat(kf.Path)
		if err != nil || st0.Mode().Perm() != 0o600 {
			t.Errorf("key file: %v %v", st0, err)
		}
		pubData, err := os.ReadFile(kf.Path + ".pub")
		if err != nil || strings.TrimSpace(string(pubData)) != kf.PublicKey {
			t.Errorf(".pub file %q: %v", pubData, err)
		}
		if slices.Contains(secretIDs(t, st), "key:"+kf.ID) {
			t.Error("file key also in the store")
		}
		signWith(t, m, kf)
		// The same name again would overwrite the file: refused.
		if err := r.Delete(kf.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := m.New(ctx, NewRequest{Name: "for-git", File: true}); err == nil {
			t.Error("New replaced an existing key file")
		}
	})
}

func signWith(t *testing.T, m *Manager, k Key) {
	t.Helper()
	s, err := m.Signer(k)
	if err != nil {
		t.Fatalf("signer for %s: %v", k.Name, err)
	}
	data := []byte("ferrybox signs this")
	sig, err := s.Sign(rand.Reader, data)
	if err != nil {
		t.Fatal(err)
	}
	pub, _, err := ParsePublic([]byte(k.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	if err := pub.Verify(data, sig); err != nil {
		t.Errorf("signature by %s does not verify: %v", k.Name, err)
	}
}

func TestManagerImport(t *testing.T) {
	repos(t, func(t *testing.T, r Repo) {
		ctx := context.Background()
		m, st := newTestManager(t, r)
		src := t.TempDir()

		plain, _ := Generate(nil, Ed25519, 0, "", nil)
		writeFile(t, filepath.Join(src, "id_work"), plain.PEM, 0o600)
		writeFile(t, filepath.Join(src, "id_work.pub"), []byte(AuthorizedLine(plain.Pub, "work@laptop")+"\n"), 0o644)

		k, err := m.Import(ctx, ImportRequest{Path: filepath.Join(src, "id_work")})
		if err != nil {
			t.Fatal(err)
		}
		if k.Name != "id_work" || k.Comment != "work@laptop" || k.Location != InStore || k.Encrypted || k.Path != filepath.Join(src, "id_work") {
			t.Errorf("imported: %+v", k)
		}
		if _, err := os.Stat(filepath.Join(src, "id_work")); err != nil {
			t.Error("import moved the original file")
		}
		signWith(t, m, k)
		// Importing the same key again, by any file, is caught.
		if _, err := m.Import(ctx, ImportRequest{Path: filepath.Join(src, "id_work.pub")}); !errors.Is(err, ErrExists) {
			t.Errorf("second import: %v", err)
		}

		// Encrypted: needs the passphrase, checks it, keeps it.
		enc, _ := Generate(nil, RSA, 0, "", testPassphrase)
		encPath := filepath.Join(src, "id_rsa")
		writeFile(t, encPath, enc.PEM, 0o600)
		if _, err := m.Import(ctx, ImportRequest{Path: encPath}); !errors.Is(err, ErrPassphraseNeeded) {
			t.Errorf("no passphrase: %v", err)
		}
		if _, err := m.Import(ctx, ImportRequest{Path: encPath, Passphrase: []byte("wrong")}); !errors.Is(err, ErrWrongPassphrase) {
			t.Errorf("wrong passphrase: %v", err)
		}
		ke, err := m.Import(ctx, ImportRequest{Path: encPath, Passphrase: testPassphrase, Name: "old-rsa", Comment: "given"})
		if err != nil {
			t.Fatal(err)
		}
		if !ke.Encrypted || ke.Bits != 3072 || ke.Name != "old-rsa" || ke.Comment != "given" {
			t.Errorf("encrypted import: %+v", ke)
		}
		stored, err := st.Get("key:" + ke.ID)
		if err != nil || !bytes.Equal(stored, enc.PEM) {
			t.Error("the store does not hold the original encrypted file")
		}
		signWith(t, m, ke)

		// A .pub alone: public only, no secret.
		lone, _ := Generate(nil, ECDSA, 521, "", nil)
		lonePath := filepath.Join(src, "ci.pub")
		writeFile(t, lonePath, []byte(AuthorizedLine(lone.Pub, "ci@server")+"\n"), 0o644)
		kp, err := m.Import(ctx, ImportRequest{Path: lonePath})
		if err != nil {
			t.Fatal(err)
		}
		if kp.Name != "ci" || kp.Location != PublicOnly || kp.Comment != "ci@server" || kp.Bits != 521 {
			t.Errorf("pub import: %+v", kp)
		}
		if _, _, err := m.PrivatePEM(kp); !errors.Is(err, ErrNoPrivateKey) {
			t.Errorf("private of a public-only key: %v", err)
		}
		if slices.Contains(secretIDs(t, st), "key:"+kp.ID) {
			t.Error("public-only key put in the store")
		}

		// Junk.
		junk := filepath.Join(src, "junk")
		writeFile(t, junk, []byte("not a key"), 0o600)
		if _, err := m.Import(ctx, ImportRequest{Path: junk}); err == nil {
			t.Error("junk imported")
		}
		if _, err := m.Import(ctx, ImportRequest{Path: filepath.Join(src, "missing")}); err == nil {
			t.Error("missing file imported")
		}
	})
}

func TestManagerResolveExportRemove(t *testing.T) {
	repos(t, func(t *testing.T, r Repo) {
		ctx := context.Background()
		m, st := newTestManager(t, r)
		a, _ := m.New(ctx, NewRequest{Name: "alpha", Passphrase: testPassphrase, Comment: "a@test"})
		b, _ := m.New(ctx, NewRequest{Name: "beta", File: true})

		for _, ref := range []string{"alpha", a.ID, a.ID[:4], a.Fingerprint, strings.TrimPrefix(a.Fingerprint, "SHA256:")} {
			if k, err := m.Resolve(ref); err != nil || k.ID != a.ID {
				t.Errorf("Resolve(%q) = %v, %v", ref, k.Name, err)
			}
		}
		if _, err := m.Resolve("gamma"); !errors.Is(err, ErrNotFound) {
			t.Errorf("unknown: %v", err)
		}
		if _, err := m.Resolve(a.ID[:3]); !errors.Is(err, ErrNotFound) {
			t.Errorf("3-char prefix: %v", err)
		}

		// Export as held: still encrypted. Decrypted: plain, same key.
		held, err := m.Export(a, false)
		if err != nil || !isEncrypted(held) {
			t.Fatalf("export as held: %v", err)
		}
		plainPEM, err := m.Export(a, true)
		if err != nil || isEncrypted(plainPEM) {
			t.Fatalf("export decrypted: %v", err)
		}
		p, err := ParsePrivate(plainPEM, nil)
		if err != nil || Fingerprint(p.Pub) != a.Fingerprint {
			t.Errorf("decrypted export is another key: %v", err)
		}

		// Remove clears the store and the key file.
		if err := m.Remove(a); err != nil {
			t.Fatal(err)
		}
		if err := m.Remove(b); err != nil {
			t.Fatal(err)
		}
		if ids := secretIDs(t, st); len(ids) != 0 {
			t.Errorf("store still holds %v", ids)
		}
		if _, err := os.Stat(b.Path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("key file left behind: %v", err)
		}
		if list, _ := m.List(); len(list) != 0 {
			t.Errorf("keys left: %v", list)
		}
	})
}

func TestManagerRemoveKeepsImportedFile(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestManager(t, NewMemRepo())
	g, _ := Generate(nil, Ed25519, 0, "", nil)
	path := filepath.Join(t.TempDir(), "id_ed25519")
	writeFile(t, path, g.PEM, 0o600)
	k, err := m.Import(ctx, ImportRequest{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(k); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("rm deleted the file the key was imported from: %v", err)
	}
}

func TestManagerFound(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestManager(t, NewMemRepo())
	if err := os.MkdirAll(m.SSHDir, 0o700); err != nil {
		t.Fatal(err)
	}
	g1, _ := Generate(nil, Ed25519, 0, "", nil)
	g2, _ := Generate(nil, Ed25519, 0, "", nil)
	writeFile(t, filepath.Join(m.SSHDir, "id_ed25519"), g1.PEM, 0o600)
	writeFile(t, filepath.Join(m.SSHDir, "other"), g2.PEM, 0o600)
	k, err := m.Import(ctx, ImportRequest{Path: filepath.Join(m.SSHDir, "id_ed25519")})
	if err != nil {
		t.Fatal(err)
	}
	// A file key under ~/.ssh/ferrybox/keys is not listed as found.
	if _, err := m.New(ctx, NewRequest{Name: "filed", File: true}); err != nil {
		t.Fatal(err)
	}
	found, err := m.Found()
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 2 {
		t.Fatalf("found %d, want 2: %+v", len(found), found)
	}
	for _, f := range found {
		switch filepath.Base(f.Path) {
		case "id_ed25519":
			if f.Imported != k.Name {
				t.Errorf("id_ed25519 imported = %q", f.Imported)
			}
		case "other":
			if f.Imported != "" {
				t.Errorf("other imported = %q", f.Imported)
			}
		default:
			t.Errorf("unexpected %s", f.Path)
		}
	}
}

// fakeSecurityKey makes ssh-keygen's two files for an sk-ssh-ed25519 key
// without a device: a public key blob and an OpenSSH handle file around it.
func fakeSecurityKey(t *testing.T, comment string) (handle, pub []byte) {
	t.Helper()
	str := func(b []byte) []byte {
		out := binary.BigEndian.AppendUint32(nil, uint32(len(b)))
		return append(out, b...)
	}
	raw := make([]byte, 32)
	rand.Read(raw)
	var blob []byte
	blob = append(blob, str([]byte(ssh.KeyAlgoSKED25519))...)
	blob = append(blob, str(raw)...)
	blob = append(blob, str([]byte("ssh:"))...)
	pk, err := ssh.ParsePublicKey(blob)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("openssh-key-v1\x00")
	body = append(body, str([]byte("none"))...)
	body = append(body, str([]byte("none"))...)
	body = append(body, str(nil)...)
	body = binary.BigEndian.AppendUint32(body, 1)
	body = append(body, str(blob)...)
	body = append(body, str([]byte("device handle, not a real private section"))...)
	handle = pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: body})
	return handle, []byte(AuthorizedLine(pk, comment) + "\n")
}

func TestManagerSecurityKey(t *testing.T) {
	ctx := context.Background()
	m, st := newTestManager(t, NewMemRepo())
	var gotArgs []string
	old := SSHKeygen
	t.Cleanup(func() { SSHKeygen = old })
	SSHKeygen = func(_ context.Context, args []string, _ io.Reader, _, _ io.Writer) error {
		gotArgs = args
		path := args[slices.Index(args, "-f")+1]
		handle, pub := fakeSecurityKey(t, args[slices.Index(args, "-C")+1])
		writeFile(t, path, handle, 0o600)
		writeFile(t, path+".pub", pub, 0o644)
		return nil
	}
	k, err := m.New(ctx, NewRequest{Type: Ed25519SK, Comment: "yubi@test", Resident: true})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-q", "-t", "ed25519-sk", "-C", "yubi@test", "-N", "", "-O", "resident"}
	got := slices.Clone(gotArgs)
	i := slices.Index(got, "-f")
	got = slices.Delete(got, i, i+2)
	if !slices.Equal(got, want) {
		t.Errorf("ssh-keygen args = %q, want %q (plus -f)", got, want)
	}
	if k.Location != OnSecurityKey || k.Type != Ed25519SK || k.Name != "id_ed25519_sk" || k.Comment != "yubi@test" {
		t.Errorf("sk key: %+v", k)
	}
	if !slices.Contains(secretIDs(t, st), "key:"+k.ID) {
		t.Error("handle not in the store")
	}
	if _, err := m.Signer(k); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Signer on a security key: %v", err)
	}
	if h, err := m.Export(k, true); err != nil || !LooksPrivate(h) {
		t.Errorf("export handle: %v", err)
	}
	if _, err := m.New(ctx, NewRequest{Type: ECDSASK, Passphrase: testPassphrase}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("passphrase on a security key: %v", err)
	}

	// Importing a handle ssh-keygen wrote elsewhere.
	handle, pub := fakeSecurityKey(t, "imported-sk")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "id_ed25519_sk"), handle, 0o600)
	writeFile(t, filepath.Join(dir, "id_ed25519_sk.pub"), pub, 0o644)
	ki, err := m.Import(ctx, ImportRequest{Path: filepath.Join(dir, "id_ed25519_sk")})
	if err != nil {
		t.Fatal(err)
	}
	if ki.Location != OnSecurityKey || ki.Comment != "imported-sk" || ki.Name != "id_ed25519_sk-2" {
		t.Errorf("imported sk: %+v", ki)
	}
}

// TestSecurityKeyDevice makes a real key on a plugged-in security key. It
// needs a touch, so it only runs when FERRYBOX_TEST_SK=1.
func TestSecurityKeyDevice(t *testing.T) {
	if os.Getenv("FERRYBOX_TEST_SK") != "1" {
		t.Skip("needs a security key and a touch: set FERRYBOX_TEST_SK=1")
	}
	res, err := GenerateSecurityKey(context.Background(), SecurityKeyRequest{Comment: "ferrybox-test", Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ParsePublic(res.Public); err != nil {
		t.Fatal(err)
	}
}
