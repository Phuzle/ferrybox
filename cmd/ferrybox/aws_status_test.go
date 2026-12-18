package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
)

func TestAWSStatus(t *testing.T) {
	token := fakeSSO(t)
	awsFiles(t, testAWSConfig, "")
	sts := filepath.Join(t.TempDir(), "sts")
	t.Setenv("FAKE_STS", sts)
	cache := os.Getenv("FAKE_CACHE")
	os.MkdirAll(filepath.Dir(cache), 0o700)
	os.WriteFile(cache, []byte(`{"accessToken":"`+token+`","expiresAt":"`+time.Now().Add(90*time.Minute).UTC().Format(time.RFC3339)+`"}`), 0o600)

	code, out, errOut := runCLI("aws", "status")
	if code != exitOK || !strings.Contains(out, "dev") || !strings.Contains(out, "111111111111") || !strings.Contains(out, "Admin") || !strings.Contains(out, "1h29m") && !strings.Contains(out, "1h30m") {
		t.Errorf("status: %d\n%s%s", code, out, errOut)
	}
	if strings.Contains(out+errOut, token) {
		t.Error("status printed the token")
	}
	os.WriteFile(sts, []byte("expired"), 0o600)
	code, out, errOut = runCLI("aws", "status", "-json", "dev")
	var st aws.Status
	if err := json.Unmarshal([]byte(out), &st); code != exitOK || err != nil || len(st.Profiles) != 1 || !st.Profiles[0].NeedsSignIn {
		t.Errorf("status -json: %d %v\n%s%s", code, err, out, errOut)
	}
	code, out, errOut = runCLI("aws", "status", "dev")
	if code != exitOK || !strings.Contains(out, "sign in") || !strings.Contains(errOut, "aws login corp") {
		t.Errorf("status, expired: %d\n%s%s", code, out, errOut)
	}
	if code, _, _ := runCLI("aws", "status", "nope"); code != exitError {
		t.Errorf("unknown profile: %d", code)
	}
}

func TestAWSDefaultAndEnv(t *testing.T) {
	awsFiles(t, testAWSConfig, "")
	t.Cleanup(func() { os.RemoveAll(filepath.Join(os.Getenv("HOME"), ".aws")) })
	if code, _, errOut := runCLI("aws", "env"); code != exitError || !strings.Contains(errOut, "aws default") {
		t.Errorf("env, no default: %d %q", code, errOut)
	}
	if code, out, _ := runCLI("aws", "default"); code != exitOK || out != "No default profile.\n" {
		t.Errorf("default, none: %d %q", code, out)
	}
	if code, _, _ := runCLI("aws", "default", "nope"); code != exitError {
		t.Errorf("default, unknown: %d", code)
	}
	if code, _, errOut := runCLI("aws", "default", "dev", "-warn", "30m"); code != exitOK || !strings.Contains(errOut, "aws env") {
		t.Errorf("default dev: %d %q", code, errOut)
	}
	if code, out, errOut := runCLI("aws", "default"); code != exitOK || out != "dev\n" || !strings.Contains(errOut, "30m0s before") {
		t.Errorf("default: %d %q %q", code, out, errOut)
	}
	if code, out, _ := runCLI("aws", "env"); code != exitOK || out != "export AWS_PROFILE='dev';\n" {
		t.Errorf("env: %d %q", code, out)
	}
	if code, out, _ := runCLI("aws", "env", "-c", "-profile", "ferry-ops"); code != exitOK || out != "setenv AWS_PROFILE 'ferry-ops';\n" {
		t.Errorf("env -c: %d %q", code, out)
	}
	if code, _, _ := runCLI("aws", "env", "-profile", "$(rm -rf x)"); code != exitError {
		t.Errorf("env, shell in the name: %d", code)
	}
	if code, _, _ := runCLI("aws", "default", "-clear"); code != exitOK {
		t.Errorf("clear: %d", code)
	}
	if code, out, errOut := runCLI("aws", "default"); code != exitOK || out != "No default profile.\n" || !strings.Contains(errOut, "30m0s") {
		t.Errorf("after clear: %d %q %q", code, out, errOut)
	}
	if code, _, _ := runCLI("aws", "default", "-warn", "10s"); code != exitUsage {
		t.Errorf("warn 10s: %d", code)
	}
}
