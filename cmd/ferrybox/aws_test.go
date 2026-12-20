package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// No test reads the real ~/.aws or runs a real aws, kubectl or brew: every
// test (doctor's too) finds no tools unless it puts fakes in place, and
// the AWS files are in the temp HOME unless a test points elsewhere.
func init() {
	os.Unsetenv(aws.ConfigFileEnv)
	os.Unsetenv(aws.CredentialsFileEnv)
	awsLookPath = func(string) (string, error) { return "", errors.New("not found") }
	awsRunBrew = func([]string, io.Writer, io.Writer) error { panic("a test ran brew") }
}

// awsFiles points the AWS CLI's env variables at temp files with this text.
func awsFiles(t *testing.T, config, credentials string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	cfg, cred := filepath.Join(dir, "config"), filepath.Join(dir, "credentials")
	os.WriteFile(cfg, []byte(config), 0o600)
	os.WriteFile(cred, []byte(credentials), 0o600)
	t.Setenv(aws.ConfigFileEnv, cfg)
	t.Setenv(aws.CredentialsFileEnv, cred)
	return cfg, cred
}

// testAWSConfig has one profile ferrybox wrote, with this build's marker.
var testAWSConfig = strings.Replace(`# mine
[default]
region = eu-west-1

[profile dev]
sso_session = corp
sso_account_id = 111111111111
sso_role_name = Developer
region = us-east-1

# managed by ferrybox
[profile ferry-ops]
role_arn = arn:aws:iam::222222222222:role/Ops
source_profile = dev

[sso-session corp]
sso_start_url = https://fake.awsapps.com/start
sso_region = eu-west-1
`, "# managed by ferrybox\n", aws.Marker+"\n", 1)

func TestAWSProfiles(t *testing.T) {
	secret := strings.Join([]string{"fake", "secret", "value"}, "-")
	cfg, _ := awsFiles(t, testAWSConfig, "[legacy]\naws_access_key_id = fake-id\naws_secret_access_key = "+secret+"\n")
	before, _ := os.ReadFile(cfg)

	code, out, errOut := runCLI("aws", "profiles")
	if code != exitOK || errOut != "" {
		t.Fatalf("ls: %d %q", code, errOut)
	}
	for _, want := range []string{"NAME", "default", "dev ", "sso", "session corp / 111111111111 / Developer", "ferry-ops", "ferrybox", "role", "legacy", "keys in the credentials file"} {
		if !strings.Contains(out, want) {
			t.Errorf("ls missing %q:\n%s", want, out)
		}
	}
	code, out, _ = runCLI("aws", "profiles", "ls", "-json")
	var views []struct {
		Name  string   `json:"name"`
		Owner string   `json:"owner"`
		Kind  string   `json:"kind"`
		Files []string `json:"files"`
	}
	if err := json.Unmarshal([]byte(out), &views); code != exitOK || err != nil || len(views) != 4 {
		t.Fatalf("ls -json: %d %v\n%s", code, err, out)
	}
	var names []string
	for _, v := range views {
		names = append(names, v.Name+"/"+v.Kind+"/"+v.Owner)
	}
	if want := []string{"default/other/yours", "dev/sso/yours", "ferry-ops/role/ferrybox", "legacy/keys/yours"}; !slices.Equal(names, want) {
		t.Errorf("ls -json: %q", names)
	}
	if views[1].Files[0] != cfg+":5" {
		t.Errorf("files: %q", views[1].Files)
	}

	code, out, _ = runCLI("aws", "profiles", "show", "legacy")
	if code != exitOK || strings.Contains(out, secret) || !strings.Contains(out, "aws_secret_access_key = "+aws.Hidden) {
		t.Errorf("show hides secrets: %d\n%s", code, out)
	}
	code, out, _ = runCLI("aws", "profiles", "show", "dev", "-json")
	if code != exitOK || !strings.Contains(out, `"sso_session": "corp"`) || !strings.Contains(out, `"key": "sso_role_name"`) {
		t.Errorf("show -json: %d\n%s", code, out)
	}
	if code, _, errOut := runCLI("aws", "profiles", "show", "nope"); code != exitError || !strings.Contains(errOut, `no profile "nope"`) {
		t.Errorf("show missing: %d %q", code, errOut)
	}
	if code, _, _ := runCLI("aws", "profiles", "show"); code != exitUsage {
		t.Errorf("show without a name: %d", code)
	}
	if code, _, _ := runCLI("aws", "profiles", "frob"); code != exitUsage {
		t.Errorf("unknown: %d", code)
	}
	if code, _, _ := runCLI("aws"); code != exitUsage {
		t.Errorf("bare aws: %d", code)
	}
	if after, _ := os.ReadFile(cfg); string(after) != string(before) {
		t.Error("reading changed the file")
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), ".aws")); err == nil {
		t.Error("made ~/.aws")
	}

	// Lines the CLI would refuse are shown as warnings.
	awsFiles(t, "stray = x\n", "")
	if code, out, errOut := runCLI("aws", "profiles"); code != exitOK || !strings.Contains(errOut, "setting before any [section]") || !strings.Contains(out, "No AWS profiles") {
		t.Errorf("warnings: %d %q %q", code, out, errOut)
	}
}

// fakeTools makes fake aws (and brew) scripts and finds tools only there.
func fakeTools(t *testing.T, scripts map[string]string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes")
	}
	dir := t.TempDir()
	for name, body := range scripts {
		os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755)
	}
	old := awsLookPath
	awsLookPath = func(name string) (string, error) {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err != nil {
			return "", err
		}
		return p, nil
	}
	t.Cleanup(func() { awsLookPath = old })
}

func TestAWSTools(t *testing.T) {
	fakeTools(t, map[string]string{"aws": `echo "aws-cli/2.22.1 Python/3.12.6 Darwin/24.1.0"`, "brew": `exit 0`})

	code, out, _ := runCLI("aws", "tools")
	if code != exitOK || !strings.Contains(out, "ok    aws 2.22.1") || !strings.Contains(out, "kubectl: not installed") ||
		!strings.Contains(out, "To install: brew install kubectl && brew install --cask session-manager-plugin") {
		t.Errorf("tools: %d\n%s", code, out)
	}
	code, out, _ = runCLI("aws", "tools", "-json")
	var tools []aws.Tool
	if json.Unmarshal([]byte(out), &tools); code != exitOK || len(tools) != 3 || tools[0].Version != "2.22.1" ||
		tools[1].Formula != "session-manager-plugin" || !tools[1].Cask || tools[1].Install != "brew install --cask session-manager-plugin" ||
		tools[2].Install != "brew install kubectl" {
		t.Errorf("tools -json: %s", out)
	}

	// -install asks; "no" installs nothing.
	var ran [][]string
	oldBrew := awsRunBrew
	awsRunBrew = func(args []string, _, _ io.Writer) error { ran = append(ran, args); return nil }
	t.Cleanup(func() { awsRunBrew = oldBrew })
	oldIn := keysStdin
	t.Cleanup(func() { keysStdin = oldIn })
	setStdin("n\n")
	code, _, errOut := runCLI("aws", "tools", "-install")
	if code != exitOK || len(ran) != 0 || !strings.Contains(errOut, "This runs: brew install kubectl && brew install --cask session-manager-plugin") || !strings.Contains(errOut, "Nothing installed") {
		t.Errorf("install, no: %d %q %v", code, errOut, ran)
	}
	setStdin("y\n")
	if code, _, _ := runCLI("aws", "tools", "-install"); code != exitOK || len(ran) != 2 ||
		!slices.Equal(ran[0], []string{"brew", "install", "kubectl"}) || !slices.Equal(ran[1], []string{"brew", "install", "--cask", "session-manager-plugin"}) {
		t.Errorf("install, yes: %d %v", code, ran)
	}
	// The forwards' hint installs the plugin the same way.
	if tools[1].Install != sshm.SSMPluginInstall || tools[1].Name != sshm.SSMPlugin {
		t.Errorf("sshm says %q, aws tools %q", sshm.SSMPluginInstall, tools[1].Install)
	}
}

func TestAWSDoctor(t *testing.T) {
	fakeTools(t, map[string]string{"aws": `echo "aws-cli/1.18.69 Python/2.7.18" >&2`, "kubectl": `echo '{"clientVersion":{"gitVersion":"v1.31.2"}}'`})
	awsFiles(t, testAWSConfig, "")
	_, out, _ := runCLI("doctor", "-workspace", shortTempDir(t))
	for _, want := range []string{
		"warn  aws 1.18.69: AWS CLI v1",
		"ok    session-manager-plugin not installed (needed only for SSM sessions and tunnels)",
		"brew install --cask session-manager-plugin when you want it",
		"ok    kubectl 1.31.2",
		"ok    aws config: 3 profiles (1 written by ferrybox)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor missing %q:\n%s", want, out)
		}
	}
}
