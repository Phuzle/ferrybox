package keys

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemoteScriptQuoting(t *testing.T) {
	for _, bad := range []string{"'", `\`, "\n", "!"} {
		if strings.Contains(remoteScript, bad) {
			t.Errorf("remote script contains %q; it must survive the remote login shell inside single quotes", bad)
		}
	}
}

// runScript runs the remote command the way sshd does, `<shell> -c CMD`,
// with HOME=home and key on stdin. It returns the output and exit code.
func runScript(t *testing.T, shell, home, mode, key string) (string, int) {
	t.Helper()
	cmd := exec.Command(shell, "-c", remoteCommand(mode))
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	cmd.Dir = "/"
	cmd.Stdin = strings.NewReader(key)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("%s: %v", shell, err)
	}
	return out.String(), code
}

// shells are the login shells to try; sh always, others when installed.
func shells(t *testing.T) []string {
	var out []string
	for _, s := range []string{"sh", "dash", "bash", "zsh", "csh", "tcsh", "fish", "busybox"} {
		if p, err := exec.LookPath(s); err == nil {
			if s == "busybox" {
				continue // needs "busybox sh -c"; covered by alpine in the e2e test
			}
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		t.Skip("no sh")
	}
	return out
}

func readAuth(t *testing.T, home string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRemoteScript(t *testing.T) {
	g1, _ := Generate(nil, Ed25519, 0, "", nil)
	g2, _ := Generate(nil, ECDSA, 0, "", nil)
	// A comment with glob characters, quotes and a backslash: must be
	// written as is and never expanded.
	key1 := AuthorizedLine(g1.Pub, `me@laptop * ? [x] $HOME "q" 'q' \n`)
	key2 := AuthorizedLine(g2.Pub, "other")

	for _, sh := range shells(t) {
		t.Run(filepath.Base(sh), func(t *testing.T) {
			home := t.TempDir()

			// Fresh home: makes .ssh 0700 and authorized_keys 0600.
			out, code := runScript(t, sh, home, "install", key1+"\n")
			if code != 0 || !strings.Contains(out, "ferrybox:added") {
				t.Fatalf("install: %d %q", code, out)
			}
			if st, _ := os.Stat(filepath.Join(home, ".ssh")); st.Mode().Perm() != 0o700 {
				t.Errorf(".ssh mode %v", st.Mode().Perm())
			}
			if st, _ := os.Stat(filepath.Join(home, ".ssh", "authorized_keys")); st.Mode().Perm() != 0o600 {
				t.Errorf("authorized_keys mode %v", st.Mode().Perm())
			}
			if got := readAuth(t, home); got != key1+"\n" {
				t.Errorf("authorized_keys = %q, want %q", got, key1+"\n")
			}

			// Idempotent, also with another comment and no trailing newline.
			other := strings.Join(strings.Fields(key1)[:2], " ") + " renamed"
			out, code = runScript(t, sh, home, "install", other)
			if code != 0 || !strings.Contains(out, "ferrybox:present") || readAuth(t, home) != key1+"\n" {
				t.Errorf("second install: %d %q, file %q", code, out, readAuth(t, home))
			}

			// A file without a final newline gets one before the new line.
			auth := filepath.Join(home, ".ssh", "authorized_keys")
			opts := `from="10.0.0.1",no-pty ` + key2
			os.WriteFile(auth, []byte("# keep me\n"+key1+"\n"+"ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQ== theirs"), 0o644)
			os.Chmod(auth, 0o644)
			out, code = runScript(t, sh, home, "install", key2+"\n")
			want := "# keep me\n" + key1 + "\nssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQ== theirs\n" + key2 + "\n"
			if code != 0 || readAuth(t, home) != want {
				t.Errorf("append: %d %q\nfile %q\nwant %q", code, out, readAuth(t, home), want)
			}
			// The existing file's mode is not changed.
			if st, _ := os.Stat(auth); st.Mode().Perm() != 0o644 {
				t.Errorf("install changed the mode to %v", st.Mode().Perm())
			}

			// Uninstall removes exactly that key's line (also with options).
			os.WriteFile(auth, []byte("# keep me\n"+key1+"\n"+opts+"\nssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQ== theirs\n"), 0o640)
			os.Chmod(auth, 0o640)
			out, code = runScript(t, sh, home, "uninstall", key2+"\n")
			want = "# keep me\n" + key1 + "\nssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQ== theirs\n"
			if code != 0 || !strings.Contains(out, "ferrybox:removed") || readAuth(t, home) != want {
				t.Errorf("uninstall: %d %q\nfile %q\nwant %q", code, out, readAuth(t, home), want)
			}
			if st, _ := os.Stat(auth); st.Mode().Perm() != 0o640 {
				t.Errorf("uninstall changed the mode to %v", st.Mode().Perm())
			}
			if _, err := os.Stat(auth + ".ferrybox-tmp"); err == nil {
				t.Error("temporary file left behind")
			}
			out, code = runScript(t, sh, home, "uninstall", key2+"\n")
			if code != 0 || !strings.Contains(out, "ferrybox:absent") {
				t.Errorf("uninstall absent: %d %q", code, out)
			}

			// The last key is kept unless forced.
			os.WriteFile(auth, []byte("# only comments\n\n"+key1+"\n"), 0o600)
			out, code = runScript(t, sh, home, "uninstall", key1+"\n")
			if code != 4 || !strings.Contains(out, "ferrybox:last") || readAuth(t, home) != "# only comments\n\n"+key1+"\n" {
				t.Errorf("uninstall last: %d %q, file %q", code, out, readAuth(t, home))
			}
			out, code = runScript(t, sh, home, "uninstall-force", key1+"\n")
			if code != 0 || !strings.Contains(out, "ferrybox:removed") || readAuth(t, home) != "# only comments\n\n" {
				t.Errorf("uninstall-force: %d %q, file %q", code, out, readAuth(t, home))
			}

			// No authorized_keys at all.
			empty := t.TempDir()
			if out, code := runScript(t, sh, empty, "uninstall", key1+"\n"); code != 0 || !strings.Contains(out, "ferrybox:absent") {
				t.Errorf("uninstall with no file: %d %q", code, out)
			}

			// Junk on stdin is refused before anything is touched.
			for _, junk := range []string{"", "\n", "hello", "ssh-ed25519", "ssh-ed25519 not*base64", "rm -rf ~ ;", "ssh-ed25519 AAAA$(id)"} {
				h := t.TempDir()
				out, code := runScript(t, sh, h, "install", junk+"\n")
				if code != 3 || !strings.Contains(out, "ferrybox:badkey") {
					t.Errorf("junk %q: %d %q", junk, code, out)
				}
				if _, err := os.Stat(filepath.Join(h, ".ssh")); err == nil {
					t.Errorf("junk %q created .ssh", junk)
				}
			}
		})
	}
}
