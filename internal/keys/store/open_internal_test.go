package store

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A macOS build without cgo has no Keychain: the default must refuse rather
// than quietly use unencrypted files, while an explicit "file" still works.
func TestOpenDarwinWithoutKeychain(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secrets")
	h := homes{env: "/Users/me", passwd: "/Users/me"}
	if _, err := open(Options{Dir: dir}, "darwin", false, h); !errors.Is(err, ErrNoKeychain) {
		t.Fatalf("default on darwin without Keychain: %v, want ErrNoKeychain", err)
	}
	s, err := open(Options{Backend: "file", Dir: dir}, "darwin", false, h)
	if err != nil {
		t.Fatalf("explicit file: %v", err)
	}
	if s.Encrypted() {
		t.Error("file store says encrypted")
	}
	if s, err := open(Options{Dir: dir}, "linux", false, h); err != nil || s.Encrypted() {
		t.Errorf("linux default: %v", err)
	}
}

// On macOS a HOME that is not the user's home folder (a test or a browser
// check with a temp HOME) must never reach the Keychain: Security.framework
// would offer to reset the login keychain. These cases all return before
// NewKeychain, so no test here touches the real Keychain.
func TestOpenRefusesKeychainWithForeignHome(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secrets")
	for name, h := range map[string]homes{
		"temp HOME":     {env: t.TempDir(), passwd: "/Users/me"},
		"empty HOME":    {env: "", passwd: "/Users/me"},
		"no passwd":     {env: "/Users/me", passwd: ""},
		"lookup failed": {env: "/Users/me", err: errors.New("unknown userid 501")},
	} {
		for _, backend := range []string{"", "keychain"} {
			_, err := open(Options{Backend: backend, Dir: dir}, "darwin", true, h)
			if !errors.Is(err, ErrNotYourHome) {
				t.Errorf("%s, backend %q: %v, want ErrNotYourHome", name, backend, err)
				continue
			}
			if !strings.Contains(err.Error(), "FERRYBOX_SECRET_STORE=file") {
				t.Errorf("%s: error does not name FERRYBOX_SECRET_STORE=file: %v", name, err)
			}
		}
		// The file store is still there when asked for by name.
		if s, err := open(Options{Backend: "file", Dir: dir}, "darwin", true, h); err != nil || s.Backend() != "file" {
			t.Errorf("%s, file: %v", name, err)
		}
	}
}

func TestCheckHome(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "home")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
	} else {
		link = real
	}
	for _, c := range []struct {
		name string
		goos string
		h    homes
		ok   bool
	}{
		{"same", "darwin", homes{env: real, passwd: real}, true},
		{"trailing slash", "darwin", homes{env: real + "/", passwd: real}, true},
		{"dot segments", "darwin", homes{env: filepath.Join(real, "x", ".."), passwd: real}, true},
		{"symlink", "darwin", homes{env: link, passwd: real}, true},
		{"missing but equal", "darwin", homes{env: "/nonexistent/me", passwd: "/nonexistent/me/"}, true},
		{"different", "darwin", homes{env: t.TempDir(), passwd: real}, false},
		{"lookup failed", "darwin", homes{env: real, err: errors.New("no user")}, false},
		{"linux ignores HOME", "linux", homes{env: t.TempDir(), passwd: real}, true},
	} {
		err := checkHome(c.goos, c.h)
		if c.ok && err != nil {
			t.Errorf("%s: %v, want nil", c.name, err)
		}
		if !c.ok && !errors.Is(err, ErrNotYourHome) {
			t.Errorf("%s: %v, want ErrNotYourHome", c.name, err)
		}
	}
}
