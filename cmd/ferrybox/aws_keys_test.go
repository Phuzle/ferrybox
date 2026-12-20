package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// Keys built at run time; the file store only, never the Keychain.
func cliKeyID() string  { return "AKIA" + "CLITEST0" + "0000ABCD" }
func cliSecret() string { return strings.Join([]string{"cli", "fake", "secret", "0123456789"}, "/") }

func TestAWSKeysMoveCredentialsRestore(t *testing.T) {
	ws := shortTempDir(t)
	cred := "# keep me\n[default]\naws_access_key_id = " + cliKeyID() + "\naws_secret_access_key = " + cliSecret() + "\nregion = eu-west-1\n\n[other]\nregion = us-east-1\n"
	_, credPath := awsFiles(t, "[default]\noutput = json\n", cred)
	old, oldSelf := openSecrets, awsSelf
	t.Cleanup(func() { openSecrets, awsSelf = old, oldSelf })
	openSecrets = func(dir string) (store.Store, error) { return store.NewFile(filepath.Join(dir, "secrets")) }
	awsSelf = func() (string, error) { return "/opt/homebrew/opt/ferrybox/bin/ferrybox", nil }
	clean := func(what string, texts ...string) {
		t.Helper()
		for _, s := range texts {
			if strings.Contains(s, cliSecret()) || strings.Contains(s, cliKeyID()) {
				t.Errorf("%s shows the keys:\n%s", what, s)
			}
		}
	}

	_, out, _ := runCLI("aws", "doctor")
	if !strings.Contains(out, "warn  aws profile default keeps its access keys in plaintext in "+credPath) || !strings.Contains(out, "aws keys move default") {
		t.Errorf("aws doctor:\n%s", out)
	}
	_, out, _ = runCLI("aws", "profiles")
	if !strings.Contains(out, "keys in the credentials file (plaintext)") {
		t.Errorf("profiles:\n%s", out)
	}

	code, out, errOut := runCLI("aws", "keys", "move", "-y", "-workspace", ws, "default")
	if code != exitOK {
		t.Fatalf("move: %d\n%s\n%s", code, out, errOut)
	}
	clean("move", out, errOut)
	for _, want := range []string{"AKIA…ABCD", "credential_process = ", "Tools that read", "keep ferrybox installed"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("move preview missing %q:\n%s", want, errOut)
		}
	}
	if !strings.Contains(out, "Moved the keys of profile default") || !strings.Contains(out, "aws revert ") {
		t.Errorf("move output:\n%s", out)
	}
	got, _ := os.ReadFile(credPath)
	line := `"/opt/homebrew/opt/ferrybox/bin/ferrybox" aws credentials -store file -workspace ` + ws + ` default`
	if want := "# keep me\n[default]\nregion = eu-west-1\ncredential_process = " + line + "\n\n[other]\nregion = us-east-1\n"; string(got) != want {
		t.Errorf("credentials:\n%s\nwant:\n%s", got, want)
	}

	// Run the line as the AWS CLI does (its words after the binary).
	c, _ := aws.Load(aws.Paths{Home: os.Getenv("HOME"), Credentials: credPath, Config: filepath.Join(filepath.Dir(credPath), "config")})
	v, _ := c.Credentials.Profile("default").Get("credential_process")
	words := strings.Fields(v)
	code, out, errOut = runCLI(words[1:]...)
	if want := `{"Version":1,"AccessKeyId":"` + cliKeyID() + `","SecretAccessKey":"` + cliSecret() + `"}` + "\n"; code != exitOK || out != want || errOut != "" {
		t.Errorf("credentials: %d %q %q", code, out, errOut)
	}
	code, out, errOut = runCLI("aws", "credentials", "-store", "file", "-workspace", ws, "other")
	if code != exitError || out != "" || !strings.Contains(errOut, "no keys in the secret store") {
		t.Errorf("credentials of a profile without keys: %d %q %q", code, out, errOut)
	}
	if code, _, _ := runCLI("aws", "credentials"); code != exitUsage {
		t.Errorf("credentials without a profile: %d", code)
	}

	_, out, _ = runCLI("aws", "profiles")
	if !strings.Contains(out, "keys in the Keychain (via ferrybox)") {
		t.Errorf("profiles after:\n%s", out)
	}
	_, out, _ = runCLI("aws", "doctor")
	if strings.Contains(out, "plaintext") {
		t.Errorf("doctor after the move:\n%s", out)
	}
	_, out, _ = runCLI("aws", "history")
	if !strings.Contains(out, "keys.move") {
		t.Errorf("history:\n%s", out)
	}
	clean("history", out)

	// Forget refuses while the profile reads the keys.
	if code, _, errOut := runCLI("aws", "keys", "forget", "-y", "-workspace", ws, "default"); code != exitError || !strings.Contains(errOut, "restore") {
		t.Errorf("forget in use: %d %q", code, errOut)
	}

	code, out, errOut = runCLI("aws", "keys", "restore", "-y", "-workspace", ws, "default")
	if code != exitOK || !strings.Contains(out, "Put the keys of profile default back") {
		t.Fatalf("restore: %d\n%s\n%s", code, out, errOut)
	}
	clean("restore", out, errOut)
	got, _ = os.ReadFile(credPath)
	if want := "# keep me\n[default]\nregion = eu-west-1\naws_access_key_id = " + cliKeyID() + "\naws_secret_access_key = " + cliSecret() + "\n\n[other]\nregion = us-east-1\n"; string(got) != want {
		t.Errorf("after restore:\n%s", got)
	}
	if code, _, errOut := runCLI("aws", "keys", "forget", "-y", "-workspace", ws, "default"); code != exitError || !strings.Contains(errOut, "no keys") {
		t.Errorf("forget after restore: %d %q", code, errOut)
	}
	if code, _, errOut := runCLI("aws", "keys", "restore", "-y", "-workspace", ws, "default"); code != exitError || !strings.Contains(errOut, "does not get its keys from ferrybox") {
		t.Errorf("restore twice: %d %q", code, errOut)
	}
	if code, _, _ := runCLI("aws", "keys", "frob"); code != exitUsage {
		t.Errorf("unknown: %d", code)
	}
}
