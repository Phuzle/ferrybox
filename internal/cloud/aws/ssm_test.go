package aws

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSSMProxyCommand(t *testing.T) {
	for _, c := range []struct{ aws, plugin, profile, want string }{
		{"/opt/homebrew/bin/aws", "/opt/homebrew/bin/session-manager-plugin", "dev",
			"env PATH=/opt/homebrew/bin:/usr/bin:/bin /opt/homebrew/bin/aws ssm start-session --target %h --document-name AWS-StartSSHSession --parameters portNumber=%p --profile dev"},
		{"/usr/local/bin/aws", "/usr/local/sessionmanagerplugin/bin/session-manager-plugin", "",
			"env PATH=/usr/local/sessionmanagerplugin/bin:/usr/local/bin:/usr/bin:/bin /usr/local/bin/aws ssm start-session --target %h --document-name AWS-StartSSHSession --parameters portNumber=%p"},
		{"", "", "", "aws ssm start-session --target %h --document-name AWS-StartSSHSession --parameters portNumber=%p"},
		{"/Users/me/My Tools/aws", "", "", "aws ssm start-session --target %h --document-name AWS-StartSSHSession --parameters portNumber=%p"},
	} {
		got, err := SSMProxyCommand(c.aws, c.plugin, c.profile)
		if err != nil || got != c.want {
			t.Errorf("%+v:\n%s\n%v", c, got, err)
		}
	}
	for _, bad := range []string{"a b", "x;rm", "%h", "-p"} {
		if _, err := SSMProxyCommand("", "", bad); err == nil {
			t.Errorf("profile %q accepted", bad)
		}
	}
}

func TestToolPathAndEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix tools")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "aws"), []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	if got := ToolPath("aws"); got != filepath.Join(dir, "aws") {
		t.Errorf("ToolPath %q", got)
	}
	if AWSPath() != filepath.Join(dir, "aws") {
		t.Errorf("AWSPath %q", AWSPath())
	}
	var path string
	for _, kv := range ToolEnv() {
		if strings.HasPrefix(kv, "PATH=") {
			if path != "" {
				t.Error("two PATHs")
			}
			path = kv
		}
	}
	if !strings.HasPrefix(path, "PATH="+dir+":") {
		t.Errorf("ToolEnv PATH %q", path)
	}
	if ToolPath("no-such-tool-here") != "" {
		t.Error("found a missing tool")
	}
}
