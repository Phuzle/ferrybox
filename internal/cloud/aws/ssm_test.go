package aws

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestSSMProxyCommand(t *testing.T) {
	for _, c := range []struct{ aws, plugin, profile, want string }{
		{"/opt/homebrew/bin/aws", "/opt/homebrew/bin/session-manager-plugin", "dev",
			"env PATH=/opt/homebrew/bin:/usr/bin:/bin /opt/homebrew/bin/aws ssm start-session --target %h --document-name AWS-StartSSHSession --parameters portNumber=%p --profile dev"},
		{"/usr/local/bin/aws", "/usr/local/sessionmanagerplugin/bin/session-manager-plugin", "",
			"env PATH=/usr/local/sessionmanagerplugin/bin:/usr/local/bin:/usr/bin:/bin /usr/local/bin/aws ssm start-session --target %h --document-name AWS-StartSSHSession --parameters portNumber=%p"},
	} {
		got, err := SSMProxyCommand(c.aws, c.plugin, c.profile)
		if err != nil || got != c.want {
			t.Errorf("%+v:\n%s\n%v", c, got, err)
		}
	}
	const a, p = "/opt/homebrew/bin/aws", "/opt/homebrew/bin/session-manager-plugin"
	for _, bad := range []string{"a b", "x;rm", "%h", "-p"} {
		if _, err := SSMProxyCommand(a, p, bad); err == nil {
			t.Errorf("profile %q accepted", bad)
		}
	}
	// Both tools must be found, by an absolute path that needs no quoting:
	// never a bare aws behind a PATH that may not have it.
	for _, c := range [][2]string{{"", p}, {a, ""}, {"aws", p}, {"/Users/me/My Tools/aws", p}, {a, "/x/$(id)/session-manager-plugin"}, {a, "bin/session-manager-plugin"}} {
		if pc, err := SSMProxyCommand(c[0], c[1], ""); err == nil {
			t.Errorf("%q accepted: %s", c, pc)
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
	if p, err := LookTool("aws"); err != nil || p != filepath.Join(dir, "aws") {
		t.Errorf("LookTool %q %v", p, err)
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
	t.Setenv("AWS_PAGER", "less")
	t.Setenv("PATH", "/nonexistent")
	if env := ToolEnv(); !slices.Contains(env, "AWS_PAGER=") || slices.Contains(env, "AWS_PAGER=less") {
		t.Error("AWS_PAGER not cleared without the tools")
	}
	if _, err := LookTool("no-such-tool-here"); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("LookTool of a missing tool: %v", err)
	}
	// session-manager-plugin's own installer puts it here, off PATH.
	if !slices.Contains(toolDirs, "/usr/local/sessionmanagerplugin/bin") || !slices.Contains(toolDirs, "/opt/homebrew/bin") || !slices.Contains(toolDirs, "/usr/local/bin") {
		t.Errorf("toolDirs %q", toolDirs)
	}
	if ToolPath("no-such-tool-here") != "" {
		t.Error("found a missing tool")
	}
}
