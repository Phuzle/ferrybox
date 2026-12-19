package main

import (
	"crypto/sha1"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/ns"
)

// fakeSSO puts the recorded fake aws in place (internal/cloud/aws's
// testdata) and removes the token cache it writes afterwards.
func fakeSSO(t *testing.T) (token string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes")
	}
	dir, _ := filepath.Abs("../../internal/cloud/aws/testdata/sso")
	old := awsLookPath
	awsLookPath = func(name string) (string, error) {
		if name == "aws" {
			return filepath.Join(dir, "fake-aws.sh"), nil
		}
		return old(name)
	}
	home := os.Getenv("HOME")
	sum := sha1.Sum([]byte("corp"))
	token = strings.Join([]string{"fake", "cli", "token"}, "-")
	t.Setenv("FAKE_LOG", filepath.Join(t.TempDir(), "log"))
	t.Setenv("FAKE_DIR", dir)
	t.Setenv("FAKE_TOKEN", token)
	t.Setenv("FAKE_EXPIRES", time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	t.Setenv("FAKE_CACHE", filepath.Join(home, ".aws", "sso", "cache", hex.EncodeToString(sum[:])+".json"))
	t.Cleanup(func() { awsLookPath = old; os.RemoveAll(filepath.Join(home, ".aws")) })
	return token
}

func TestAWSSSOFlow(t *testing.T) {
	token := fakeSSO(t)
	cfg, _ := awsFiles(t, testAWSConfig, "")
	oldIn := keysStdin
	t.Cleanup(func() { keysStdin = oldIn })
	check := func(what string, outs ...string) {
		t.Helper()
		for _, o := range outs {
			if strings.Contains(o, token) {
				t.Errorf("%s printed the token", what)
			}
		}
	}

	code, out, _ := runCLI("aws", "sso")
	if code != exitOK || !strings.Contains(out, "corp") || !strings.Contains(out, "no\n") {
		t.Errorf("sso ls: %d\n%s", code, out)
	}

	// sso add: shows the diff and asks; no writes nothing.
	before, _ := os.ReadFile(cfg)
	setStdin("n\n")
	code, _, errOut := runCLI("aws", "sso", "add", "ferry", "-start-url", "https://fake.awsapps.com/start", "-region", "eu-west-1")
	if after, _ := os.ReadFile(cfg); code != exitOK || string(after) != string(before) || !strings.Contains(errOut, "+ [sso-session ferry]") || !strings.Contains(errOut, "Nothing written") {
		t.Errorf("sso add, no: %d %q", code, errOut)
	}
	setStdin("y\n")
	code, out, _ = runCLI("aws", "sso", "add", "ferry", "-start-url", "https://fake.awsapps.com/start", "-region", "eu-west-1")
	if code != exitOK || !strings.Contains(out, "the old one is in") || !strings.Contains(out, "aws login ferry") {
		t.Errorf("sso add, yes: %d %q", code, out)
	}
	if code, _, _ := runCLI("aws", "sso", "add", "x", "-start-url", "http://no", "-region", "eu-west-1", "-y"); code != exitError {
		t.Errorf("bad URL: %d", code)
	}
	if code, _, _ := runCLI("aws", "sso", "add", "-name", "x"); code != exitUsage {
		t.Errorf("missing flags: %d", code)
	}

	// Signed out: accounts says how to sign in.
	code, _, errOut = runCLI("aws", "accounts", "corp")
	if code != exitError || !strings.Contains(errOut, "aws login corp") {
		t.Errorf("accounts signed out: %d %q", code, errOut)
	}
	code, out, errOut = runCLI("aws", "login", "corp")
	check("login", out, errOut)
	if code != exitOK || !strings.Contains(out, "Signed in to corp until") || !strings.Contains(errOut, "ABCD-EFGH") {
		t.Fatalf("login: %d %q %q", code, out, errOut)
	}
	if code, _, _ := runCLI("aws", "login", "nope"); code != exitError {
		t.Errorf("login unknown: %d", code)
	}
	if _, out, _ := runCLI("aws", "sso", "ls"); !strings.Contains(out, "until ") {
		t.Errorf("sso ls after login:\n%s", out)
	}

	code, out, errOut = runCLI("aws", "accounts", "corp")
	check("accounts", out, errOut)
	if code != exitOK || !strings.Contains(out, "acme-dev") || !hasRow(out, "acme-dev 111111111111 Developer dev") || !hasRow(out, "Acme Prod 222222222222 AdministratorAccess -") {
		t.Errorf("accounts: %d\n%s%s", code, out, errOut)
	}

	// profiles add: existing ones are skipped, names default to <account>-<role>.
	setStdin("y\n")
	code, out, errOut = runCLI("aws", "profiles", "add", "-session", "corp", "-all")
	check("profiles add", out, errOut)
	if code != exitOK || !strings.Contains(errOut, "already profile dev") || !strings.Contains(errOut, "+ [profile acme-prod-AdministratorAccess]") ||
		!strings.Contains(errOut, "+ [profile acme-dev-ReadOnly]") {
		t.Errorf("profiles add -all: %d %q %q", code, out, errOut)
	}
	c, _ := loadAWS()
	if p, ok := c.Profile("acme-dev-ReadOnly"); !ok || p.Owner != aws.OwnerFerrybox || p.Region != "eu-west-1" || p.AccountID != "111111111111" {
		t.Errorf("profile: %+v", p)
	}
	if code, out, _ := runCLI("aws", "profiles", "add", "-session", "corp", "-all", "-y"); code != exitOK || !strings.Contains(out, "Nothing to add") {
		t.Errorf("again: %d %q", code, out)
	}
	// Renamed, with its own region; by account name.
	code, _, errOut = runCLI("aws", "profiles", "add", "-session", "corp", "-role", "Acme Prod/AdministratorAccess", "-name", "prod", "-region", "us-east-1", "-y")
	if code != exitOK || !strings.Contains(errOut, "+ [profile prod]") || !strings.Contains(errOut, "+ region = us-east-1") {
		t.Errorf("renamed: %d %q", code, errOut)
	}
	// Your own profile is never overwritten.
	if code, _, errOut := runCLI("aws", "profiles", "add", "-session", "corp", "-role", "111111111111/ReadOnly", "-name", "dev", "-y"); code != exitError || !strings.Contains(errOut, "profile dev is yours") {
		t.Errorf("yours: %d %q", code, errOut)
	}
	for _, bad := range [][]string{{"-session", "corp"}, {"-all"}, {"-session", "corp", "-all", "-name", "x"}, {"-session", "corp", "-all", "-role", "a/b"}} {
		if code, _, _ := runCLI(append([]string{"aws", "profiles", "add"}, bad...)...); code != exitUsage {
			t.Errorf("%v: %d", bad, code)
		}
	}
	if code, _, _ := runCLI("aws", "profiles", "add", "-session", "corp", "-role", "111111111111/Nope", "-y"); code != exitError {
		t.Errorf("unknown role: %d", code)
	}

	// A role that disappears is flagged, and its profile stays.
	os.WriteFile(cfg, append(mustRead(t, cfg), []byte("\n[profile gone]\nsso_session = corp\nsso_account_id = 333333333333\nsso_role_name = Old\n")...), 0o600)
	_, _, errOut = runCLI("aws", "accounts", "corp")
	if !strings.Contains(errOut, "profile gone: its account or role is no longer offered") {
		t.Errorf("stale: %q", errOut)
	}
	if c, _ := loadAWS(); func() bool { _, ok := c.Profile("gone"); return !ok }() {
		t.Error("stale profile removed")
	}
	backups, _ := os.ReadDir(filepath.Join(os.Getenv("HOME"), ".aws", ns.Name(), "backups"))
	if len(backups) == 0 {
		t.Error("no backups")
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// hasRow reports whether a table line has these words, spacing aside.
func hasRow(table, words string) bool {
	for _, l := range strings.Split(table, "\n") {
		if strings.Join(strings.Fields(l), " ") == words {
			return true
		}
	}
	return false
}

// Two accounts called Dev and dev: -role by that name is ambiguous, and
// -all would give both the default name dev-Admin, so it writes nothing.
func TestAWSProfilesAddCollisions(t *testing.T) {
	fakeSSO(t)
	cfg, _ := awsFiles(t, testAWSConfig, "")
	data := t.TempDir()
	os.WriteFile(filepath.Join(data, "list-accounts.json"), []byte(`{"accountList": [
		{"accountId": "222222222222", "accountName": "Dev"}, {"accountId": "111111111111", "accountName": "dev"}]}`), 0o600)
	for _, id := range []string{"111111111111", "222222222222"} {
		os.WriteFile(filepath.Join(data, "roles-"+id+".json"), []byte(`{"roleList": [{"roleName": "Admin"}]}`), 0o600)
	}
	t.Setenv("FAKE_DIR", data)
	if code, _, _ := runCLI("aws", "login", "corp"); code != exitOK {
		t.Fatal("login")
	}
	before := mustRead(t, cfg)
	if code, _, errOut := runCLI("aws", "profiles", "add", "-session", "corp", "-role", "dev/Admin", "-y"); code != exitError || !strings.Contains(errOut, `2 accounts are called "dev"; use the account id`) {
		t.Errorf("ambiguous: %d %q", code, errOut)
	}
	if code, _, errOut := runCLI("aws", "profiles", "add", "-session", "corp", "-all", "-y"); code != exitError || !strings.Contains(errOut, "dev-Admin is wanted for both") {
		t.Errorf("colliding names: %d %q", code, errOut)
	}
	if string(mustRead(t, cfg)) != string(before) {
		t.Error("a refused batch wrote the file")
	}
	if code, _, errOut := runCLI("aws", "profiles", "add", "-session", "corp", "-role", "111111111111/Admin", "-y"); code != exitOK || !strings.Contains(errOut, "+ [profile dev-Admin]") {
		t.Errorf("by id: %d %q", code, errOut)
	}
}
