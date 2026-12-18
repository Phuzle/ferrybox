package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/web"
)

func TestPassword(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "ws")
	t.Setenv("FERRYBOX_WORKSPACE", ws)
	oldTTY, oldRead := stdinIsTTY, readPassword
	t.Cleanup(func() { stdinIsTTY, readPassword = oldTTY, oldRead })

	// Without a terminal there is nothing to ask.
	stdinIsTTY = func() bool { return false }
	if code, _, errOut := runCLI("password"); code != exitError || !strings.Contains(errOut, "no terminal") {
		t.Errorf("no tty: %d %s", code, errOut)
	}

	stdinIsTTY = func() bool { return true }
	answers := func(a ...string) {
		readPassword = func() ([]byte, error) {
			next := a[0]
			a = a[1:]
			return []byte(next), nil
		}
	}
	answers("short")
	if code, _, errOut := runCLI("password"); code != exitError || !strings.Contains(errOut, "at least 8") {
		t.Errorf("short: %d %s", code, errOut)
	}
	answers("long enough", "long enouhg")
	if code, _, errOut := runCLI("password"); code != exitError || !strings.Contains(errOut, "do not match") {
		t.Errorf("mismatch: %d %s", code, errOut)
	}
	answers("long enough", "long enough")
	code, out, errOut := runCLI("password")
	if code != exitOK || !strings.Contains(out, "password set") || !strings.Contains(errOut, "Same password again") {
		t.Fatalf("set: %d %q %q", code, out, errOut)
	}

	d, err := db.Open(context.Background(), ws)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := web.NewAuth(d.DB).Login(context.Background(), "long enough"); err != nil {
		t.Errorf("login with the new password: %v", err)
	}
	if code, _, _ := runCLI("password", "extra"); code != exitUsage {
		t.Errorf("extra arg: %d", code)
	}
}
