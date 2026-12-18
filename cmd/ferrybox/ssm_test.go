package main

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/sshm"
)

func TestForwardsAddSSMOffline(t *testing.T) {
	ws := shortTempDir(t)
	cli := func(args ...string) (int, string, string) {
		return runCLI(append([]string{"forwards", "-workspace", ws}, args...)...)
	}
	code, out, errOut := cli("add", "acme-dev", "-ssm", "i-0123456789abcdef0", "-L", "15432:db.internal:5432")
	if code != exitOK || !strings.Contains(out, "Saved forward 1: acme-dev -L 15432:db.internal:5432 via SSM i-0123456789abcdef0") {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	_, out, _ = cli("ls", "-json")
	var list []sshm.ForwardStatus
	if json.Unmarshal([]byte(out), &list); len(list) != 1 || list[0].Via != sshm.ViaSSM || list[0].Instance != "i-0123456789abcdef0" {
		t.Errorf("ls -json: %s", out)
	}
	for _, bad := range [][]string{
		{"add", "acme-dev", "-ssm", "i-0123456789abcdef0", "-D", "1080"},
		{"add", "acme-dev", "-ssm", "nope", "-L", "15433:db:5432"},
		{"add", "acme-dev", "-ssm", "i-0123456789abcdef0", "-L", "0.0.0.0:15434:db:5432", "-public"},
	} {
		if code, _, _ := cli(bad...); code != exitError {
			t.Errorf("%v: %d", bad, code)
		}
	}
}

func TestHostsAddSSM(t *testing.T) {
	p, _, hosts := hostsEnv(t)
	old := awsToolPath
	awsToolPath = func(name string) string { return "/opt/fake/bin/" + name }
	t.Cleanup(func() { awsToolPath = old })

	code, _, errOut := hosts("", "add", "box", "-ssm", "i-0123456789abcdef0", "-aws-profile", "acme-dev", "-user", "ec2-user", "-agent=false")
	if code != exitOK {
		t.Fatalf("add: %d %q", code, errOut)
	}
	const pc = "env PATH=/opt/fake/bin:/usr/bin:/bin /opt/fake/bin/aws ssm start-session --target %h --document-name AWS-StartSSHSession --parameters portNumber=%p --profile acme-dev"
	got := readFile(t, p.FerryboxConfig())
	if !strings.Contains(got, "HostName i-0123456789abcdef0") || !strings.Contains(got, "ProxyCommand "+pc) {
		t.Errorf("config:\n%s", got)
	}
	// ssh reads it as written (it expands %h, the HostName, when it connects).
	if ssh, err := exec.LookPath("ssh"); err == nil {
		out, err := exec.Command(ssh, "-G", "-F", p.FerryboxConfig(), "box").Output()
		if err != nil || !strings.Contains(string(out), "\nhostname i-0123456789abcdef0\n") || !strings.Contains(string(out), "\nproxycommand "+pc+"\n") {
			t.Errorf("ssh -G: %v\n%s", err, out)
		}
	}
	for _, bad := range [][]string{
		{"add", "b2", "-ssm", "i-0123456789abcdef0", "-hostname", "x.example"},
		{"add", "b3", "-ssm", "i-0123456789abcdef0", "-jump", "bastion"},
		{"add", "b4", "-ssm", "i-nothex"},
		{"add", "b5", "-ssm", "i-0123456789abcdef0", "-aws-profile", "bad profile"},
		{"add", "b6", "-aws-profile", "acme-dev", "-hostname", "x.example"},
	} {
		if code, _, _ := hosts("", bad...); code != exitError {
			t.Errorf("%v: %d", bad, code)
		}
	}
	if code, _, errOut := hosts("", "edit", "box", "-hostname", "10.0.0.5"); code != exitOK || !strings.Contains(errOut, "warning: box reaches instance i-0123456789abcdef0 through SSM") {
		t.Errorf("edit an SSM host: %d %q", code, errOut)
	}

	// Without the plugin, -ssm is refused (no ProxyCommand that cannot work).
	awsToolPath = func(name string) string {
		if name == "aws" {
			return "/opt/fake/bin/aws"
		}
		return ""
	}
	if code, _, errOut := hosts("", "add", "b7", "-ssm", "i-0123456789abcdef0"); code != exitError || !strings.Contains(errOut, "session-manager-plugin is not installed") {
		t.Errorf("no plugin: %d %q", code, errOut)
	}
}
