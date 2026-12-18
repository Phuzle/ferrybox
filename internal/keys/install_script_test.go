package keys

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/remotesh"
)

func TestRemoteCommand(t *testing.T) {
	for _, mode := range []string{"install", "uninstall", "uninstall-force"} {
		cmd := remoteCommand(mode)
		digits, ok := strings.CutPrefix(cmd, remotesh.Bootstrap+" ")
		if !ok {
			t.Fatalf("%s: not sent through remotesh: %.80s", mode, cmd)
		}
		script, err := remotesh.Decode(digits)
		if err != nil || !strings.HasPrefix(script, "m="+mode+"\n") {
			t.Errorf("%s: script starts %.20q (%v)", mode, script, err)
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
			noTemp(t, home)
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

// noTemp fails if a temporary file is left in home's .ssh.
func noTemp(t *testing.T, home string) {
	t.Helper()
	left, _ := filepath.Glob(filepath.Join(home, ".ssh", "*ferrybox*"))
	if len(left) > 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}

// From the T-06 review: matching is by fields as sshd reads them, and a
// failed uninstall never damages authorized_keys.
func TestRemoteScriptReview(t *testing.T) {
	g, _ := Generate(nil, Ed25519, 0, "", nil)
	key := AuthorizedLine(g.Pub, "me")
	f := strings.Fields(key)
	typ, blob := f[0], f[1]
	other := "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQ== theirs"

	write := func(t *testing.T, home, content string) string {
		t.Helper()
		os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
		auth := filepath.Join(home, ".ssh", "authorized_keys")
		if err := os.WriteFile(auth, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return auth
	}

	for _, sh := range shells(t) {
		t.Run(filepath.Base(sh), func(t *testing.T) {
			// A commented-out copy is not "present": install adds the key.
			home := t.TempDir()
			write(t, home, "# "+key+"\n"+other+"\n")
			if out, code := runScript(t, sh, home, "install", key+"\n"); code != 0 || !strings.Contains(out, "ferrybox:added") {
				t.Errorf("commented copy: %d %q", code, out)
			}
			if got := readAuth(t, home); got != "# "+key+"\n"+other+"\n"+key+"\n" {
				t.Errorf("commented copy: file %q", got)
			}

			// A key named inside another line's options is not ours: install
			// adds it, uninstall then removes only the real line.
			home = t.TempDir()
			optLine := `command="echo ` + typ + " " + blob + `",no-pty ` + other
			write(t, home, optLine+"\n")
			if out, code := runScript(t, sh, home, "install", key+"\n"); code != 0 || !strings.Contains(out, "ferrybox:added") {
				t.Errorf("key in options: install %d %q", code, out)
			}
			if out, code := runScript(t, sh, home, "uninstall", key+"\n"); code != 0 || !strings.Contains(out, "ferrybox:removed") {
				t.Errorf("key in options: uninstall %d %q", code, out)
			}
			if got := readAuth(t, home); got != optLine+"\n" {
				t.Errorf("key in options: file %q", got)
			}

			// Tabs, double spaces, CRLF, quoted options with spaces and \":
			// all of these are our key and are removed; the rest stays.
			home = t.TempDir()
			keep := "# " + typ + " " + blob + " commented\n" + other + "\n"
			write(t, home, keep[:0]+
				typ+"\t"+blob+"\ttabbed\n"+
				"# "+typ+" "+blob+" commented\n"+
				"  "+typ+"  "+blob+"\r\n"+
				other+"\n"+
				`from="10.0.0.1",command="echo \"a b\" c" `+typ+" "+blob+" opts\n"+
				`no-pty,environment="X=1 2"`+"\t"+typ+" "+blob)
			if out, code := runScript(t, sh, home, "uninstall", key+"\n"); code != 0 || !strings.Contains(out, "ferrybox:removed") {
				t.Errorf("variants: %d %q", code, out)
			}
			if got := readAuth(t, home); got != keep {
				t.Errorf("variants: file %q\nwant %q", got, keep)
			}
			noTemp(t, home)

			// T-28: a cert-authority line with our key trusts certificates it
			// signed; it is not our login key. Install adds the key, uninstall
			// leaves the CA lines. An option value that only says
			// cert-authority does not make a line one.
			home = t.TempDir()
			ca := `cert-authority,principals="a,b" ` + typ + " " + blob + " ca\n" +
				`no-pty,CERT-AUTHORITY ` + typ + " " + blob + " ca2\n"
			write(t, home, ca)
			if out, code := runScript(t, sh, home, "install", key+"\n"); code != 0 || !strings.Contains(out, "ferrybox:added") {
				t.Errorf("cert-authority: install %d %q", code, out)
			}
			if out, code := runScript(t, sh, home, "uninstall", key+"\n"); code != 0 || !strings.Contains(out, "ferrybox:removed") {
				t.Errorf("cert-authority: uninstall %d %q", code, out)
			}
			if got := readAuth(t, home); got != ca {
				t.Errorf("cert-authority: file %q\nwant %q", got, ca)
			}
			home = t.TempDir()
			write(t, home, `command="x cert-authority",environment="A=cert-authority" `+typ+" "+blob+"\n"+other+"\n")
			if out, code := runScript(t, sh, home, "uninstall", key+"\n"); code != 0 || !strings.Contains(out, "ferrybox:removed") {
				t.Errorf("quoted cert-authority: %d %q", code, out)
			}
			if got := readAuth(t, home); got != other+"\n" {
				t.Errorf("quoted cert-authority: file %q", got)
			}

			// A symlinked authorized_keys is not replaced by uninstall.
			home = t.TempDir()
			os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
			real := filepath.Join(home, "dotfiles-keys")
			os.WriteFile(real, []byte(key+"\n"+other+"\n"), 0o600)
			os.Symlink(real, filepath.Join(home, ".ssh", "authorized_keys"))
			if out, code := runScript(t, sh, home, "uninstall", key+"\n"); code != 5 || !strings.Contains(out, "ferrybox:link") {
				t.Errorf("symlink: %d %q", code, out)
			}
			if got, _ := os.ReadFile(real); string(got) != key+"\n"+other+"\n" {
				t.Errorf("symlink target changed: %q", got)
			}

			// ~/.ssh not writable: uninstall fails and the file is intact.
			if os.Geteuid() != 0 {
				home = t.TempDir()
				auth := write(t, home, key+"\n")
				os.Chmod(filepath.Join(home, ".ssh"), 0o500)
				out, code := runScript(t, sh, home, "uninstall-force", key+"\n")
				os.Chmod(filepath.Join(home, ".ssh"), 0o700)
				if code == 0 || strings.Contains(out, "ferrybox:removed") {
					t.Errorf("read-only .ssh: %d %q", code, out)
				}
				if got, _ := os.ReadFile(auth); string(got) != key+"\n" {
					t.Errorf("read-only .ssh: file now %q", got)
				}
			}
		})
	}
}

// A short write (a full disk) is caught by the line count: the old file
// stays. wc is replaced by one that reports a wrong count.
func TestRemoteScriptShortWrite(t *testing.T) {
	g, _ := Generate(nil, Ed25519, 0, "", nil)
	key := AuthorizedLine(g.Pub, "me")
	other := "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQ== theirs"
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	auth := filepath.Join(home, ".ssh", "authorized_keys")
	os.WriteFile(auth, []byte(key+"\n"+other+"\n"), 0o600)
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "wc"), []byte("#!/bin/sh\necho 0\n"), 0o755)
	cmd := exec.Command("sh", "-c", remoteCommand("uninstall-force"))
	cmd.Env = []string{"HOME=" + home, "PATH=" + bin + ":" + os.Getenv("PATH")}
	cmd.Stdin = strings.NewReader(key + "\n")
	out, err := cmd.CombinedOutput()
	if err == nil || strings.Contains(string(out), "ferrybox:removed") {
		t.Errorf("short write not caught: %v %s", err, out)
	}
	if got, _ := os.ReadFile(auth); string(got) != key+"\n"+other+"\n" {
		t.Errorf("file changed: %q", got)
	}
	noTemp(t, home)
}
