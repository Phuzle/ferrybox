package keys

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIdentityFile(t *testing.T) {
	home := t.TempDir()
	g, _ := Generate(nil, Ed25519, 0, "", nil)
	k := Key{Name: "laptop", Location: InStore, PublicKey: AuthorizedLine(g.Pub, "me@laptop")}

	path, err := IdentityFile(home, k)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(home, ".ssh", "ferrybox", "keys", "laptop.pub") {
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
	// Changed (another key took the name): rewritten.
	g2, _ := Generate(nil, Ed25519, 0, "", nil)
	k.PublicKey = AuthorizedLine(g2.Pub, "new")
	IdentityFile(home, k)
	if data, _ := os.ReadFile(path); string(data) != k.PublicKey+"\n" {
		t.Errorf("not updated: %q", data)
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
