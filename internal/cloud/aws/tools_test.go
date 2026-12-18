package aws

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// fakeBin writes an executable shell script name into dir that prints out.
func fakeBin(t *testing.T, dir, name, script string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func lookIn(dir string) func(string) (string, error) {
	return func(name string) (string, error) {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err != nil {
			return "", err
		}
		return path, nil
	}
}

func TestDetectTools(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes")
	}
	dir := t.TempDir()
	tools := DetectTools(context.Background(), lookIn(dir))
	if len(tools) != 3 || tools[0].Problem != "not installed" || tools[0].Installed() {
		t.Fatalf("none installed: %+v", tools)
	}
	if got := InstallCommand(tools); !slices.Equal(got, []string{"brew", "install", "awscli", "session-manager-plugin", "kubectl"}) {
		t.Errorf("install: %q", got)
	}

	fakeBin(t, dir, "aws", `echo "aws-cli/2.22.1 Python/3.12.6 Darwin/24.1.0 exe/arm64"`)
	fakeBin(t, dir, "session-manager-plugin", `echo 1.2.677.0`)
	fakeBin(t, dir, "kubectl", `[ "$1 $2 $3" = "version --client --output=json" ] || exit 9
echo '{"clientVersion": {"gitVersion": "v1.31.2"}, "kustomizeVersion": "v5.4.2"}'`)
	tools = DetectTools(context.Background(), lookIn(dir))
	var got []string
	for _, tl := range tools {
		got = append(got, tl.Name+" "+tl.Version+" "+tl.Problem)
	}
	if want := []string{"aws 2.22.1 ", "session-manager-plugin 1.2.677.0 ", "kubectl 1.31.2 "}; !slices.Equal(got, want) {
		t.Errorf("versions:\n%q\nwant\n%q", got, want)
	}
	if InstallCommand(tools) != nil {
		t.Error("install offered with everything there")
	}

	// v1 (prints to stderr), a broken binary, and old kubectl text output.
	fakeBin(t, dir, "aws", `echo "aws-cli/1.18.69 Python/2.7.18" >&2`)
	fakeBin(t, dir, "session-manager-plugin", `exit 3`)
	fakeBin(t, dir, "kubectl", `echo "Client Version: v1.20.0"`)
	tools = DetectTools(context.Background(), lookIn(dir))
	if tools[0].Version != "1.18.69" || tools[0].Problem == "" {
		t.Errorf("v1: %+v", tools[0])
	}
	if tools[1].Problem == "" || !tools[1].Installed() {
		t.Errorf("broken: %+v", tools[1])
	}
	if tools[2].Version != "1.20.0" {
		t.Errorf("kubectl text: %+v", tools[2])
	}
}
