package sshm

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
)

// TestConnectEndToEnd logs in to a real sshd (alpine: busybox sh and awk,
// root's login shell is ash) with the arguments Connect builds, and checks
// that the login variables and commands run before the command, and that a
// container goes through docker exec (a fake docker in the container).
func TestConnectEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh client")
	}
	g, err := keys.Generate(nil, keys.Ed25519, 0, "e2e", nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := sshdtest.Start(t, keys.AuthorizedLine(g.Pub, "e2e"))
	idFile := filepath.Join(t.TempDir(), "id")
	if err := os.WriteFile(idFile, g.PEM, 0o600); err != nil {
		t.Fatal(err)
	}
	kh := srv.KnownHosts(t)
	srv.Exec(t, "sh", "-c", `printf '#!/bin/sh\necho "docker $*" FOO=$FOO PWD=$PWD\n' > /usr/local/bin/docker && chmod 755 /usr/local/bin/docker`)

	run := func(c Connect) string {
		t.Helper()
		c.Host = "root@127.0.0.1"
		c.Options = []Option{
			{Keyword: "Port", Args: []string{srv.Port}},
			{Keyword: "UserKnownHostsFile", Args: []string{kh}},
			{Keyword: "GlobalKnownHostsFile", Args: []string{"/dev/null"}},
			{Keyword: "BatchMode", Args: []string{"yes"}},
			{Keyword: "IdentityAgent", Args: []string{"none"}},
			{Keyword: "IdentitiesOnly", Args: []string{"yes"}},
			{Keyword: "IdentityFile", Args: []string{EscapePercent(idFile)}},
			{Keyword: "ConnectTimeout", Args: []string{"10"}},
		}
		args, err := c.SSHArgs()
		if err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("ssh", append([]string{"-F", "/dev/null"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("ssh: %v\n%s", err, out)
		}
		return string(out)
	}

	login := Login{
		Env: []EnvVar{{Name: "FOO", Value: `it's "x" $y`}},
		Run: []string{"cd /tmp", "echo snippet"},
	}
	if out := run(Connect{Command: []string{"echo", `"$FOO"`, "$PWD"}, Login: login}); out != "snippet\nit's \"x\" $y /tmp\n" {
		t.Errorf("login then command: %q", out)
	}
	if out := run(Connect{Command: []string{"id", "-u"}, Container: "app", Login: login}); out != "snippet\ndocker exec -e FOO -i app sh -c id -u FOO=it's \"x\" $y PWD=/tmp\n" {
		t.Errorf("container: %q", out)
	}
	// No extras: exactly plain ssh.
	if out := run(Connect{Command: []string{"echo", "plain"}}); out != "plain\n" {
		t.Errorf("plain: %q", out)
	}
}
