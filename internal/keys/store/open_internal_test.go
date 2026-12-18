package store

import (
	"errors"
	"path/filepath"
	"testing"
)

// A macOS build without cgo has no Keychain: the default must refuse rather
// than quietly use unencrypted files, while an explicit "file" still works.
func TestOpenDarwinWithoutKeychain(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secrets")
	if _, err := open(Options{Dir: dir}, "darwin", false); !errors.Is(err, ErrNoKeychain) {
		t.Fatalf("default on darwin without Keychain: %v, want ErrNoKeychain", err)
	}
	s, err := open(Options{Backend: "file", Dir: dir}, "darwin", false)
	if err != nil {
		t.Fatalf("explicit file: %v", err)
	}
	if s.Encrypted() {
		t.Error("file store says encrypted")
	}
	if s, err := open(Options{Dir: dir}, "linux", false); err != nil || s.Encrypted() {
		t.Errorf("linux default: %v", err)
	}
}
