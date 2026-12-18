//go:build darwin && cgo

package fsperm

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// An ACL can open a 0700 folder to others; PrivateDir must strip it.
func TestACLStripped(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ws")
	os.Mkdir(dir, 0o700)
	if out, err := exec.Command("/bin/chmod", "+a", "everyone allow list,search,add_file", dir).CombinedOutput(); err != nil {
		t.Skipf("chmod +a: %v %s", err, out)
	}
	if err := Check(dir); !errors.Is(err, ErrOpen) || !strings.Contains(err.Error(), "access control list") {
		t.Fatalf("Check = %v, want ErrOpen for the ACL", err)
	}
	tightened, err := PrivateDir(dir)
	if err != nil || !tightened {
		t.Fatalf("PrivateDir = %v, %v", tightened, err)
	}
	out, _ := exec.Command("/bin/ls", "-lde", dir).Output()
	if strings.Contains(string(out), "everyone") {
		t.Errorf("ACL still there:\n%s", out)
	}
	if err := Check(dir); err != nil {
		t.Errorf("Check after = %v", err)
	}
}
