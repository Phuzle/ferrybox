package store_test

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/keys/store/storetest"
)

func TestFile(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store {
		s, err := store.NewFile(filepath.Join(t.TempDir(), "secrets"))
		if err != nil {
			t.Fatal(err)
		}
		return s
	})
}

func TestFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permissions")
	}
	dir := filepath.Join(t.TempDir(), "secrets")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := store.NewFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put("k", []byte("v")); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, "k"): 0o600} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("%s has mode %o, want %o", path, got, want)
		}
	}
	// Leftovers and foreign files are not ids.
	for _, name := range []string{".tmp-123", "README.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if ids, _ := s.List(); len(ids) != 1 || ids[0] != "k" {
		t.Errorf("List = %q, want [k]", ids)
	}
	if s.Encrypted() || s.Backend() != "file" {
		t.Error("the file backend must say it is not encrypted")
	}
}

func TestFileRefusesSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix symlinks")
	}
	dir := filepath.Join(t.TempDir(), "secrets")
	s, err := store.NewFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("not a secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("link"); err == nil {
		t.Error("Get followed a symlink")
	}
	if err := s.Delete("link"); err == nil {
		t.Error("Delete followed a symlink")
	}
	if err := s.Put("link", []byte("x")); !errors.Is(err, store.ErrExists) {
		t.Errorf("Put over a symlink = %v, want ErrExists", err)
	}
	if b, _ := os.ReadFile(outside); string(b) != "not a secret" {
		t.Errorf("the symlink's target changed: %q", b)
	}
}

func TestFileRemovesStaleTemps(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secrets")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old, fresh := filepath.Join(dir, ".tmp-old"), filepath.Join(dir, ".tmp-fresh")
	for _, p := range []string{old, fresh} {
		if err := os.WriteFile(p, []byte("half a secret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	if _, err := store.NewFile(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Error("a temp file over an hour old was kept")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("a fresh temp file (a Put in progress) was removed")
	}
}

func TestFileNotAFolder(t *testing.T) {
	f := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.NewFile(f); err == nil {
		t.Error("NewFile accepted a regular file")
	}
	if _, err := store.NewFile(""); err == nil {
		t.Error("NewFile accepted an empty path")
	}
}

// requireKeychainTests skips a test that uses the user's real login
// Keychain unless FERRYBOX_KEYCHAIN_TESTS=1. It is opt-in: a locked Keychain
// can wait on a dialog nobody sees, and a stray run should not write to it.
func requireKeychainTests(t *testing.T) {
	t.Helper()
	if os.Getenv("FERRYBOX_KEYCHAIN_TESTS") != "1" {
		t.Skip("uses the real login Keychain; set FERRYBOX_KEYCHAIN_TESTS=1 to run it")
	}
}

// TestKeychain runs the shared suite against the real login keychain, under a
// throwaway service name, and deletes its items afterwards. It runs on macOS
// only, and only with FERRYBOX_KEYCHAIN_TESTS=1.
func TestKeychain(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the Keychain backend is macOS only")
	}
	requireKeychainTests(t)
	storetest.Run(t, func(t *testing.T) store.Store {
		var r [8]byte
		_, _ = rand.Read(r[:])
		service := store.Service + ".test." + hex.EncodeToString(r[:])
		s, err := store.NewKeychain(service)
		if err != nil {
			t.Fatal(err)
		}
		// A locked keychain with no way to prompt (CI, ssh) cannot be tested.
		if err := s.Put("probe", []byte("x")); errors.Is(err, store.ErrUnavailable) || errors.Is(err, store.ErrDenied) {
			t.Skipf("no usable keychain here: %v", err)
		} else if err != nil {
			t.Fatal(err)
		}
		if err := s.Delete("probe"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			ids, err := s.List()
			if err != nil {
				t.Errorf("cleanup: %v", err)
			}
			for _, id := range ids {
				if err := s.Delete(id); err != nil {
					t.Errorf("cleanup: %v", err)
				}
			}
		})
		return s
	})
}

// TestKeychainSquatting has another program (/usr/bin/security) create the
// item first, as malware would to read what ferrybox writes into it. Put must
// refuse it and leave it alone.
func TestKeychainSquatting(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the Keychain backend is macOS only")
	}
	requireKeychainTests(t)
	var r [8]byte
	_, _ = rand.Read(r[:])
	service := store.Service + ".test." + hex.EncodeToString(r[:])
	add := exec.Command("security", "add-generic-password", "-s", service, "-a", "passphrase:squat", "-w", "squatter")
	if out, err := add.CombinedOutput(); err != nil {
		t.Skipf("cannot create a keychain item with security(1): %v: %s", err, out)
	}
	t.Cleanup(func() {
		_ = exec.Command("security", "delete-generic-password", "-s", service, "-a", "passphrase:squat").Run()
	})

	s, err := store.NewKeychain(service)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Put("passphrase:squat", []byte("the real passphrase"))
	if !errors.Is(err, store.ErrExists) {
		t.Fatalf("Put into a squatted item = %v, want ErrExists", err)
	}
	t.Logf("refused as expected: %v", err)
}

func TestWarning(t *testing.T) {
	if w := store.Warning(store.NewMemory()); w != "" {
		t.Errorf("Warning(memory) = %q, want none", w)
	}
	f, err := store.NewFile(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if w := store.Warning(f); w == "" {
		t.Error("Warning(file) is empty")
	}
}

func TestOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secrets")
	s, err := store.Open(store.Options{Backend: "file", Dir: dir})
	if err != nil || s.Backend() != "file" {
		t.Fatalf("Open(file) = %v, %v", s, err)
	}
	if _, err := store.Open(store.Options{Backend: "vault"}); err == nil {
		t.Error("Open accepted an unknown backend")
	}
	if runtime.GOOS == "darwin" {
		// The default is the Keychain, which a test must not open: with a
		// HOME that is not the user's own, Open refuses before reaching it.
		t.Setenv("HOME", t.TempDir())
		_, err := store.Open(store.Options{Dir: dir, Service: store.Service + ".test.open"})
		want := store.ErrNotYourHome
		if !store.KeychainBuilt() {
			want = store.ErrNoKeychain
		}
		if !errors.Is(err, want) {
			t.Errorf("default on macOS with a temp HOME: %v, want %v", err, want)
		}
	} else {
		def, err := store.Open(store.Options{Dir: dir, Service: store.Service + ".test.open"})
		if err != nil {
			t.Fatal(err)
		}
		if def.Backend() != "file" {
			t.Errorf("default backend %q, want file", def.Backend())
		}
	}
	if runtime.GOOS != "darwin" {
		if _, err := store.Open(store.Options{Backend: "keychain"}); !errors.Is(err, store.ErrUnavailable) {
			t.Errorf("Open(keychain) off macOS = %v, want ErrUnavailable", err)
		}
	}
}
