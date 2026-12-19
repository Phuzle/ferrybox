package keys

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/ns"
)

func TestIdentityFile(t *testing.T) {
	home := t.TempDir()
	g, _ := Generate(nil, Ed25519, 0, "", nil)
	info, _ := Describe(g.Pub)
	k := Key{ID: info.ID, Name: "laptop", Location: InStore, PublicKey: AuthorizedLine(g.Pub, "me@laptop")}

	path, err := IdentityFile(home, k)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(home, ".ssh", ns.Name(), "pubkeys", info.ID+".pub") {
		t.Errorf("path %s", path)
	}
	if data, _ := os.ReadFile(path); string(data) != k.PublicKey+"\n" {
		t.Errorf("contents %q", data)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	// Unchanged: not rewritten.
	old := time.Now().Add(-time.Hour)
	os.Chtimes(path, old, old)
	before, _ := os.Stat(path)
	IdentityFile(home, k)
	if after, _ := os.Stat(path); !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("rewritten although unchanged")
	}
	// Same key, another comment: rewritten.
	k.PublicKey = AuthorizedLine(g.Pub, "renamed")
	IdentityFile(home, k)
	if data, _ := os.ReadFile(path); string(data) != k.PublicKey+"\n" {
		t.Errorf("not updated: %q", data)
	}
	// Another key in the file: refused, left alone.
	g2, _ := Generate(nil, Ed25519, 0, "", nil)
	os.WriteFile(path, []byte(AuthorizedLine(g2.Pub, "x")+"\n"), 0o600)
	if _, err := IdentityFile(home, k); !errors.Is(err, ErrPublicFileMismatch) {
		t.Errorf("mismatch: %v", err)
	}
	os.WriteFile(path, []byte(k.PublicKey+"\n"), 0o600)
	// An ID that does not match the key: refused.
	if _, err := IdentityFile(home, Key{ID: "000000000000", Name: "x", Location: InStore, PublicKey: k.PublicKey}); err == nil {
		t.Error("wrong ID accepted")
	}
	// Legacy references.
	if n, ok := IsLegacyPublicRef(home, filepath.Join(home, ".ssh", ns.Name(), "keys", "work.pub")); !ok || n != "work" {
		t.Errorf("legacy ref: %q %v", n, ok)
	}
	if _, ok := IsLegacyPublicRef(home, path); ok {
		t.Error("new file taken for legacy")
	}
	// An open folder is made private.
	os.Chmod(filepath.Dir(path), 0o755)
	if _, err := IdentityFile(home, k); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(filepath.Dir(path)); st.Mode().Perm() != 0o700 {
		t.Errorf("folder mode %v", st.Mode().Perm())
	}
	// Not a plain file there: refused.
	os.Remove(path)
	os.Symlink("/etc/hosts", path)
	if _, err := IdentityFile(home, k); err == nil {
		t.Error("replaced a symlink")
	}

	if _, err := IdentityFile(home, Key{Name: "p", Location: PublicOnly, PublicKey: k.PublicKey}); !errors.Is(err, ErrNoPrivate) {
		t.Errorf("public-only: %v", err)
	}
	if p, err := IdentityFile(home, Key{Name: "sk", Location: OnSecurityKey, Path: "/h/.ssh/id_ed25519_sk"}); err != nil || p != "/h/.ssh/id_ed25519_sk" {
		t.Errorf("security key: %q %v", p, err)
	}
}
