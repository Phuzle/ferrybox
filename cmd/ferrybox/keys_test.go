package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/ns"
)

// keysEnv points the keys CLI at a temporary HOME and workspace and an
// in-memory secret store shared by every command of the test. It never
// touches the real ~/.ssh or Keychain.
func keysEnv(t *testing.T) (home string, secrets store.Store) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FERRYBOX_WORKSPACE", filepath.Join(home, "ws"))
	secrets = store.NewMemory()
	oldOpen, oldIn, oldTTY := openSecrets, keysStdin, stdinIsTTY
	openSecrets = func(string) (store.Store, error) { return secrets, nil }
	stdinIsTTY = func() bool { return false }
	t.Cleanup(func() { openSecrets, keysStdin, stdinIsTTY = oldOpen, oldIn, oldTTY })
	setStdin("")
	return home, secrets
}

func setStdin(s string) { keysStdin = strings.NewReader(s) }

func mustRun(t *testing.T, args ...string) string {
	t.Helper()
	code, out, errOut := runCLI(args...)
	if code != exitOK {
		t.Fatalf("%v: exit %d\nstdout: %s\nstderr: %s", args, code, out, errOut)
	}
	return out
}

func TestKeysEndToEnd(t *testing.T) {
	home, secrets := keysEnv(t)

	// new: default Ed25519, prints the fingerprint and public key.
	out := mustRun(t, "keys", "new", "-C", "me@test", "laptop")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "SHA256:") || !strings.HasPrefix(lines[1], "ssh-ed25519 ") || !strings.HasSuffix(lines[1], " me@test") {
		t.Fatalf("keys new output:\n%s", out)
	}
	fp := lines[0]

	// new with a passphrase from a file, RSA 4096 is slow: use ECDSA 384.
	passFile := filepath.Join(t.TempDir(), "pass")
	if err := os.WriteFile(passFile, []byte(strings.Join([]string{"cli", "pass", "test"}, "-")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "keys", "new", "-t", "ecdsa", "-b", "384", "-passphrase-file", passFile, "deploy")
	mustRun(t, "keys", "new", "-file", "for-git")
	if st, err := os.Stat(filepath.Join(home, ".ssh", ns.Name(), "keys", "for-git")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("file key: %v %v", st, err)
	}

	// A key in ~/.ssh that is not imported shows up in ls, unmoved.
	g, err := keys.Generate(nil, keys.Ed25519, 0, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	sshKey := filepath.Join(home, ".ssh", "id_ed25519")
	if err := os.WriteFile(sshKey, g.PEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sshKey+".pub", []byte(keys.AuthorizedLine(g.Pub, "old@laptop")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out = mustRun(t, "keys", "ls")
	for _, want := range []string{"laptop", "deploy", "ecdsa 384", "for-git", "key file", "memory store", "not imported", "~/.ssh/id_ed25519", "old@laptop", fp} {
		if !strings.Contains(out, want) {
			t.Errorf("keys ls lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, ns.Name()+"/keys/for-git") {
		t.Errorf("ls lists ferrybox's own file key as found in ~/.ssh:\n%s", out)
	}

	// import it; then ls no longer lists it as outside.
	out = mustRun(t, "keys", "import", sshKey)
	if !strings.Contains(out, keys.Fingerprint(g.Pub)) {
		t.Errorf("import output: %s", out)
	}
	var listed struct {
		Keys   []keys.Key      `json:"keys"`
		SSHDir []keys.FoundKey `json:"ssh_dir"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "keys", "ls", "-json")), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Keys) != 4 || len(listed.SSHDir) != 0 {
		t.Errorf("ls -json: %d keys, %d outside", len(listed.Keys), len(listed.SSHDir))
	}
	if _, err := os.Stat(sshKey); err != nil {
		t.Error("import moved ~/.ssh/id_ed25519")
	}
	if code, _, _ := runCLI("keys", "import", sshKey); code != exitError {
		t.Errorf("second import: exit %d", code)
	}

	// show and pub, by name, ID prefix and fingerprint.
	out = mustRun(t, "keys", "show", "laptop")
	for _, want := range []string{"Name:", "laptop", fp, "Hosts:", "none yet", "ssh-ed25519 "} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	if out := mustRun(t, "keys", "show", "deploy"); !strings.Contains(out, "Passphrase:") || !strings.Contains(out, "yes") {
		t.Errorf("show deploy:\n%s", out)
	}
	pub := mustRun(t, "keys", "pub", fp)
	if !strings.HasPrefix(pub, "ssh-ed25519 ") || strings.Count(pub, "\n") != 1 {
		t.Errorf("pub = %q", pub)
	}
	var shown keys.Key
	if err := json.Unmarshal([]byte(mustRun(t, "keys", "show", "-json", "laptop")), &shown); err != nil {
		t.Fatal(err)
	}
	if mustRun(t, "keys", "pub", shown.ID[:6]) != pub {
		t.Error("pub by ID prefix differs")
	}

	// export: asks; "n" exports nothing, "y" exports; -y skips the ask.
	setStdin("n\n")
	code, out, errOut := runCLI("keys", "export", "laptop")
	if code != exitError || out != "" || !strings.Contains(errOut, "[y/N]") {
		t.Errorf("export declined: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	setStdin("") // EOF is a no
	if code, out, _ := runCLI("keys", "export", "laptop"); code != exitError || out != "" {
		t.Errorf("export with no answer: exit %d, stdout %q", code, out)
	}
	setStdin("y\n")
	out = mustRun(t, "keys", "export", "laptop")
	if p, err := keys.ParsePrivate([]byte(out), nil); err != nil || keys.Fingerprint(p.Pub) != fp {
		t.Errorf("exported key: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "deploy.key")
	mustRun(t, "keys", "export", "-y", "-o", dest, "deploy")
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.ParsePrivate(data, nil); err == nil {
		t.Error("export without -decrypt wrote the key unencrypted")
	}
	if st, _ := os.Stat(dest); st.Mode().Perm() != 0o600 {
		t.Errorf("export file mode %v", st.Mode().Perm())
	}
	if code, _, _ := runCLI("keys", "export", "-y", "-o", dest, "deploy"); code != exitError {
		t.Error("export replaced an existing file")
	}
	out = mustRun(t, "keys", "export", "-y", "-decrypt", "deploy")
	if _, err := keys.ParsePrivate([]byte(out), nil); err != nil {
		t.Errorf("export -decrypt: %v", err)
	}

	// rm: asks; declining keeps the key; -y removes without asking.
	setStdin("no\n")
	if code, _, _ := runCLI("keys", "rm", "laptop"); code != exitError {
		t.Errorf("rm declined: exit %d", code)
	}
	mustRun(t, "keys", "show", "laptop")
	setStdin("yes\n")
	mustRun(t, "keys", "rm", "laptop")
	if code, _, _ := runCLI("keys", "show", "laptop"); code != exitError {
		t.Error("laptop still there after rm")
	}
	mustRun(t, "keys", "rm", "-y", "deploy", "for-git", "id_ed25519")
	if _, err := os.Stat(filepath.Join(home, ".ssh", ns.Name(), "keys", "for-git")); !os.IsNotExist(err) {
		t.Errorf("for-git key file not removed: %v", err)
	}
	if _, err := os.Stat(sshKey); err != nil {
		t.Errorf("rm touched the imported original: %v", err)
	}
	if ids, _ := secrets.List(); len(ids) != 0 {
		t.Errorf("secrets left after rm: %v", ids)
	}
	if out := mustRun(t, "keys", "ls", "-ssh=false"); !strings.Contains(out, "No keys") {
		t.Errorf("ls after rm:\n%s", out)
	}
}

func TestKeysWorkspaceFlag(t *testing.T) {
	home, _ := keysEnv(t)
	mustRun(t, "keys", "-workspace", "~/other", "new", "elsewhere")
	if _, err := os.Stat(filepath.Join(home, "other", "ferrybox.db")); err != nil {
		t.Errorf("-workspace not used: %v", err)
	}
	if out := mustRun(t, "keys", "ls", "-ssh=false"); strings.Contains(out, "elsewhere") {
		t.Error("key from -workspace shows in the default workspace")
	}
}

func TestKeysUsage(t *testing.T) {
	keysEnv(t)
	for _, c := range []struct {
		args []string
		code int
	}{
		{[]string{"keys"}, exitUsage},
		{[]string{"keys", "help"}, exitOK},
		{[]string{"keys", "-h"}, exitOK},
		{[]string{"keys", "nope"}, exitUsage},
		{[]string{"keys", "new", "-t", "dsa"}, exitUsage},
		{[]string{"keys", "new", "-t", "rsa", "-b", "2048"}, exitUsage},
		{[]string{"keys", "new", "a", "b"}, exitUsage},
		{[]string{"keys", "import"}, exitUsage},
		{[]string{"keys", "import", "-name", "x", "a", "b"}, exitUsage},
		{[]string{"keys", "show"}, exitUsage},
		{[]string{"keys", "pub", "missing"}, exitError},
		{[]string{"keys", "rm"}, exitUsage},
		{[]string{"keys", "export", "-y", "missing"}, exitError},
		{[]string{"keys", "new", "-p"}, exitError}, // no terminal to ask on
	} {
		if code, _, errOut := runCLI(c.args...); code != c.code {
			t.Errorf("%v: exit %d, want %d (stderr %q)", c.args, code, c.code, errOut)
		}
	}
}

func TestKeysImportEncryptedNeedsPassphrase(t *testing.T) {
	keysEnv(t)
	pass := strings.Join([]string{"imp", "test"}, "-")
	g, err := keys.Generate(nil, keys.Ed25519, 0, "", []byte(pass))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "enc")
	if err := os.WriteFile(path, g.PEM, 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runCLI("keys", "import", path)
	if code != exitError || !strings.Contains(errOut, "-passphrase-file") {
		t.Errorf("no passphrase: exit %d, %q", code, errOut)
	}
	setStdin(pass + "\n")
	mustRun(t, "keys", "import", "-passphrase-file", "-", path)
	if out := mustRun(t, "keys", "show", "enc"); !strings.Contains(out, "yes (kept in the store)") {
		t.Errorf("show enc:\n%s", out)
	}
}

func TestKeysReviewFixes(t *testing.T) {
	keysEnv(t)

	// A store that is not encrypted at rest is pointed out on new and import.
	plain, err := store.NewFile(filepath.Join(t.TempDir(), "secrets"))
	if err != nil {
		t.Fatal(err)
	}
	openSecrets = func(string) (store.Store, error) { return plain, nil }
	code, _, errOut := runCLI("keys", "new", "k1")
	if code != exitOK || !strings.Contains(errOut, "warning: secrets are stored unencrypted") {
		t.Errorf("new on the file store: exit %d, stderr %q", code, errOut)
	}

	// Export refuses the terminal unless -o is given.
	old := stdoutIsTTY
	t.Cleanup(func() { stdoutIsTTY = old })
	stdoutIsTTY = func(io.Writer) bool { return true }
	code, out, errOut := runCLI("keys", "export", "-y", "k1")
	if code != exitError || out != "" || !strings.Contains(errOut, "terminal") {
		t.Errorf("export to a terminal: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	mustRun(t, "keys", "export", "-y", "-o", filepath.Join(t.TempDir(), "k1"), "k1")
	stdoutIsTTY = old

	// RSA 2048 imports with a warning.
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	p := filepath.Join(t.TempDir(), "rsa2048")
	os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}), 0o600)
	if code, _, errOut := runCLI("keys", "import", p); code != exitOK || !strings.Contains(errOut, "RSA 2048") {
		t.Errorf("import RSA 2048: exit %d, stderr %q", code, errOut)
	}
}

func TestReadPassphraseFile(t *testing.T) {
	keysEnv(t)
	setStdin("first line\r\nsecond\n")
	got, err := readPassphraseFile("-")
	if err != nil || string(got) != "first line" {
		t.Errorf("got %q, %v", got, err)
	}
	setStdin(strings.Repeat("x", maxPassphrase+1))
	if _, err := readPassphraseFile("-"); err == nil {
		t.Error("over-long passphrase accepted")
	}
	setStdin("\n")
	if _, err := readPassphraseFile("-"); err == nil {
		t.Error("empty passphrase accepted")
	}
	setStdin("no newline")
	if got, err := readPassphraseFile("-"); err != nil || string(got) != "no newline" {
		t.Errorf("no newline: %q, %v", got, err)
	}
}
