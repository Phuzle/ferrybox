//go:build unix

package fsperm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func mode(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func TestPrivateDirTightens(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ws")
	os.Mkdir(dir, 0o755)
	os.Chmod(dir, 0o755) // past the umask
	if err := Check(dir); !errors.Is(err, ErrOpen) {
		t.Errorf("Check = %v, want ErrOpen", err)
	}
	if mode(t, dir) != 0o755 {
		t.Fatal("Check changed the mode")
	}
	tightened, err := PrivateDir(dir)
	if err != nil || !tightened {
		t.Fatalf("PrivateDir = %v, %v", tightened, err)
	}
	if m := mode(t, dir); m != 0o700 {
		t.Errorf("mode = %o, want 700", m)
	}
	if tightened, err := PrivateDir(dir); err != nil || tightened {
		t.Errorf("second PrivateDir = %v, %v", tightened, err)
	}
	if err := Check(dir); err != nil {
		t.Errorf("Check after = %v", err)
	}
}

func TestPrivateDirRefusesSymlink(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	os.Mkdir(real, 0o700)
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := PrivateDir(link); !errors.Is(err, ErrNotPrivate) || !errors.Is(err, ErrSymlink) {
		t.Errorf("symlink: %v, want ErrNotPrivate", err)
	}
	if err := Check(link); !errors.Is(err, ErrNotPrivate) {
		t.Errorf("Check symlink: %v", err)
	}
}

func TestPrivateDirRefusesFileAndMissing(t *testing.T) {
	f := filepath.Join(t.TempDir(), "f")
	os.WriteFile(f, nil, 0o600)
	if _, err := PrivateDir(f); !errors.Is(err, ErrNotPrivate) {
		t.Errorf("file: %v", err)
	}
	if _, err := PrivateDir(filepath.Join(t.TempDir(), "nope")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing: %v", err)
	}
}

// A folder owned by someone else is refused. /  is root's; skip when the
// tests run as root.
func TestPrivateDirRefusesOtherOwner(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("running as root")
	}
	_, err := PrivateDir("/")
	if !errors.Is(err, ErrNotPrivate) {
		t.Fatalf("/: %v, want ErrNotPrivate", err)
	}
	if m := mode(t, "/"); m&0o077 == 0 {
		t.Fatal("test expects / to be readable by others")
	}
}

func TestOpenGivesErrNotExist(t *testing.T) {
	if err := Check(filepath.Join(t.TempDir(), "nope")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing: %v", err)
	}
}
