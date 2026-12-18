package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
)

func TestKeysInstallUsage(t *testing.T) {
	keysEnv(t)
	mustRun(t, "keys", "new", "k")
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"keys", "install"}, exitUsage, "Usage"},
		{[]string{"keys", "install", "k"}, exitUsage, "Usage"},
		{[]string{"keys", "uninstall", "k", "a", "b"}, exitUsage, "Usage"},
		{[]string{"keys", "install", "missing", "host"}, exitError, "no such key"},
		// Option injection through the host is refused before ssh runs.
		{[]string{"keys", "install", "k", "-oProxyCommand=x"}, exitError, "invalid host"},
		{[]string{"keys", "uninstall", "--", "k", "-oProxyCommand=x"}, exitError, "invalid host"},
		{[]string{"keys", "install", "k", "host with space"}, exitError, "invalid host"},
	} {
		code, _, errOut := runCLI(c.args...)
		if code != c.code || !strings.Contains(errOut, c.want) {
			t.Errorf("%v: exit %d (want %d), stderr %q", c.args, code, c.code, errOut)
		}
	}
}

func TestKeysInstallEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh client")
	}
	keysEnv(t)
	boot, err := keys.Generate(nil, keys.Ed25519, 0, "boot", nil)
	if err != nil {
		t.Fatal(err)
	}
	bootFile := filepath.Join(t.TempDir(), "boot")
	if err := os.WriteFile(bootFile, boot.PEM, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := sshdtest.Start(t, keys.AuthorizedLine(boot.Pub, "boot"))
	old := keysRemote
	t.Cleanup(func() { keysRemote = old })
	keysRemote.Args = []string{"-F", "/dev/null", "-p", srv.Port,
		"-o", "UserKnownHostsFile=" + srv.KnownHosts(t), "-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "BatchMode=yes", "-o", "IdentityAgent=none", "-o", "IdentitiesOnly=yes", "-i", bootFile}

	mustRun(t, "keys", "new", "laptop")
	pub := strings.TrimSpace(mustRun(t, "keys", "pub", "laptop"))
	if out := mustRun(t, "keys", "install", "laptop", "root@127.0.0.1"); !strings.Contains(out, "Installed") {
		t.Errorf("install: %s", out)
	}
	if out := mustRun(t, "keys", "install", "laptop", "root@127.0.0.1"); !strings.Contains(out, "already installed") {
		t.Errorf("second install: %s", out)
	}
	if !strings.Contains(srv.AuthorizedKeys(t), pub) {
		t.Error("key not on the server")
	}
	if out := mustRun(t, "keys", "show", "laptop"); !strings.Contains(out, "root@127.0.0.1") {
		t.Errorf("show lacks the host:\n%s", out)
	}
	if out := mustRun(t, "keys", "uninstall", "laptop", "root@127.0.0.1"); !strings.Contains(out, "Removed") {
		t.Errorf("uninstall: %s", out)
	}
	if strings.Contains(srv.AuthorizedKeys(t), pub) {
		t.Error("key still on the server")
	}
	if out := mustRun(t, "keys", "show", "laptop"); !strings.Contains(out, "none yet") {
		t.Errorf("host still recorded:\n%s", out)
	}
}
