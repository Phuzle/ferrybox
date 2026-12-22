//go:build unix

package keys

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// rotateHome is a fake server home whose authorized_keys holds lines.
func rotateHome(t *testing.T, content string) (home, file string) {
	t.Helper()
	home = t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(home, ".ssh", "authorized_keys")
	writeFile(t, file, []byte(content), 0o600)
	return home, file
}

func rotateShells(t *testing.T) []string {
	var out []string
	for _, s := range []string{"sh", "dash", "bash", "ksh", "mksh", "zsh"} {
		if p, err := exec.LookPath(s); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func rotateScriptFor(mode string, secs int) string {
	return strings.NewReplacer("@MODE@", mode, "@SECS@", fmt.Sprint(secs)).Replace(rotateScript)
}

func rotateSh(shell, home, mode string, secs int) *exec.Cmd {
	args := []string{"-c", rotateScriptFor(mode, secs)}
	if filepath.Base(shell) == "zsh" { // only ever run as sh
		args = append([]string{"--emulate", "sh"}, args...)
	}
	c := exec.Command(shell, args...)
	c.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	return c
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const (
	oldKey   = "ssh-ed25519 AAAAold"
	newLine  = "ssh-ed25519 AAAAnew new@test"
	otherKey = "ssh-ed25519 AAAAother someone@else"
)

func TestRotateScriptAddAndLook(t *testing.T) {
	for _, tc := range []struct{ name, before, answer, after string }{
		{"plain", oldKey + " me\n" + otherKey + "\n", "ferrybox:added old=1 new=0 link=0 opts=none", oldKey + " me\n" + otherKey + "\n" + newLine + "\n"},
		{"no newline at the end", oldKey, "ferrybox:added old=1 new=0", oldKey + "\n" + newLine + "\n"},
		{"options are copied", `from="10.0.0.0/8,!10.1.1.1",no-pty,environment="A=b c" ` + oldKey + "\n", "ferrybox:added old=1 new=0 link=0 opts=some",
			`from="10.0.0.0/8,!10.1.1.1",no-pty,environment="A=b c" ` + oldKey + "\n" + `from="10.0.0.0/8,!10.1.1.1",no-pty,environment="A=b c" ` + newLine + "\n"},
		{"command=", `no-pty,command="run --as \"me\"" ` + oldKey + "\n", "ferrybox:forced", ""},
		{"COMMAND=", `COMMAND="x" ` + oldKey + "\n", "ferrybox:forced", ""},
		{"command inside another option", `environment="command=x" ` + oldKey + "\n", "ferrybox:added", `environment="command=x" ` + oldKey + "\n" + `environment="command=x" ` + newLine + "\n"},
		{"lines that differ", oldKey + "\nno-pty " + oldKey + "\n", "ferrybox:mixed", ""},
		{"two the same", "no-pty " + oldKey + " a\nno-pty " + oldKey + " b\n", "ferrybox:added old=2", "no-pty " + oldKey + " a\nno-pty " + oldKey + " b\nno-pty " + newLine + "\n"},
		{"already there", oldKey + "\n" + newLine + "\n", "ferrybox:present old=1 new=1", ""},
		{"old gone, new there", newLine + "\n", "ferrybox:present old=0 new=1", ""},
		{"neither", "# " + oldKey + "\n" + otherKey + "\n", "ferrybox:absent old=0 new=0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, sh := range rotateShells(t) {
				home, file := rotateHome(t, tc.before)
				var ids []string
				for _, mode := range []string{"look", "add", "look"} {
					c := rotateSh(sh, home, mode, 5)
					c.Stdin = strings.NewReader(oldKey + "\n" + newLine + "\n")
					out, _ := c.CombinedOutput()
					_, f := parseAnswer(string(out))
					if mode == "add" && !strings.HasPrefix(string(out), tc.answer) {
						t.Errorf("%s: answer %q, want %q", sh, out, tc.answer)
					}
					if mode == "look" {
						if f.FileID == "" {
							t.Errorf("%s: look: %q", sh, out)
						}
						ids = append(ids, f.FileID)
					}
				}
				want := tc.after
				if want == "" {
					want = tc.before
				}
				if got := readFile(t, file); got != want {
					t.Errorf("%s: file\n%s\nwant\n%s", sh, got, want)
				}
				// The file is the same one before and after the new line, so
				// two names of one account are seen as one. (A missing last
				// newline is added, which counts as a change.)
				if strings.HasSuffix(tc.before, "\n") && ids[0] != ids[1] {
					t.Errorf("%s: file id changed: %v", sh, ids)
				}
			}
		})
	}
}

// TestRotateScriptGuard ends the removing session in every way there is, on
// every shell, while someone else edits the file.
func TestRotateScriptGuard(t *testing.T) {
	const options = `from="10.0.0.0/8",no-pty `
	before := "# keys\n" + options + oldKey + " me\n" + otherKey + "\n" + newLine + "\n"
	const theirs = "ssh-ed25519 AAAAadded by@another-admin\n"
	for _, sh := range rotateShells(t) {
		for _, end := range []string{"keep", "eof", "junk", "term", "hup", "silence", "killed", "not go"} {
			t.Run(filepath.Base(sh)+"/"+end, func(t *testing.T) {
				t.Parallel()
				home, file := rotateHome(t, before)
				if err := os.Chmod(file, 0o640); err != nil {
					t.Fatal(err)
				}
				secs := 30
				if end == "silence" || end == "killed" {
					secs = 2
				}
				c := rotateSh(sh, home, "remove", secs)
				c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
				in, _ := c.StdinPipe()
				out, _ := c.StdoutPipe()
				if err := c.Start(); err != nil {
					t.Fatal(err)
				}
				pgid := c.Process.Pid
				defer syscall.Kill(-pgid, syscall.SIGKILL)
				sc := bufio.NewScanner(out)
				next := func() string {
					if !sc.Scan() {
						return ""
					}
					return sc.Text()
				}
				io.WriteString(in, oldKey+"\n"+newLine+"\n")
				if a := next(); a != "ferrybox:ready" {
					t.Fatalf("answer %q", a)
				}
				if got := readFile(t, file); got != before {
					t.Fatalf("changed before go:\n%s", got)
				}
				if end == "not go" {
					in.Close()
					if a := next(); a != "ferrybox:unchanged" {
						t.Errorf("answer %q", a)
					}
					c.Wait()
					if got := readFile(t, file); got != before {
						t.Errorf("changed without go:\n%s", got)
					}
					return
				}
				io.WriteString(in, "go\n")
				if a := next(); a != "ferrybox:removed" {
					t.Fatalf("answer %q", a)
				}
				removed := "# keys\n" + otherKey + "\n" + newLine + "\n"
				if got := readFile(t, file); got != removed {
					t.Fatalf("after removing:\n%s", got)
				}
				f, _ := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0)
				io.WriteString(f, theirs)
				f.Close()

				want := removed + theirs + options + oldKey + " me\n"
				answer := "ferrybox:restored"
				switch end {
				case "keep":
					io.WriteString(in, "keep\n")
					want, answer = removed+theirs, "ferrybox:kept"
				case "eof":
					in.Close()
				case "junk":
					io.WriteString(in, "kee\n")
				case "term":
					c.Process.Signal(syscall.SIGTERM)
				case "hup":
					c.Process.Signal(syscall.SIGHUP)
				case "killed":
					c.Process.Kill()
					answer = ""
				}
				if a := next(); a != answer {
					t.Errorf("answer %q, want %q", a, answer)
				}
				c.Wait()
				var got string
				for range 50 { // killed: the watcher needs its time
					if got = readFile(t, file); got == want {
						break
					}
					time.Sleep(100 * time.Millisecond)
				}
				if got != want {
					t.Errorf("file\n%s\nwant\n%s", got, want)
				}
				if st, _ := os.Stat(file); st.Mode().Perm() != 0o640 {
					t.Errorf("mode %v", st.Mode())
				}
				if left, _ := filepath.Glob(file + ".*"); len(left) != 0 {
					t.Errorf("left behind: %v", left)
				}
				// Nothing of the session still runs.
				gone := false
				for range 30 {
					if gone = syscall.Kill(-pgid, 0) != nil; gone {
						break
					}
					time.Sleep(100 * time.Millisecond)
				}
				if !gone {
					ps, _ := exec.Command("ps", "-o", "pid,ppid,stat,command", "-g", fmt.Sprint(pgid)).Output()
					t.Errorf("processes left:\n%s", ps)
				}
			})
		}
	}
}

func TestRotateScriptRefusals(t *testing.T) {
	run := func(home string) string {
		c := rotateSh("sh", home, "remove", 5)
		c.Stdin = strings.NewReader(oldKey + "\n" + newLine + "\ngo\nkeep\n")
		out, _ := c.CombinedOutput()
		return string(out)
	}
	t.Run("no new line", func(t *testing.T) {
		home, file := rotateHome(t, oldKey+"\n")
		if out := run(home); !strings.Contains(out, "ferrybox:nonew") || readFile(t, file) != oldKey+"\n" {
			t.Errorf("%q", out)
		}
	})
	t.Run("old gone", func(t *testing.T) {
		home, _ := rotateHome(t, newLine+"\n")
		if out := run(home); !strings.Contains(out, "ferrybox:gone") {
			t.Errorf("%q", out)
		}
	})
	t.Run("symlink", func(t *testing.T) {
		home, file := rotateHome(t, "")
		real := filepath.Join(home, "real")
		writeFile(t, real, []byte(oldKey+"\n"+newLine+"\n"), 0o600)
		os.Remove(file)
		if err := os.Symlink(real, file); err != nil {
			t.Fatal(err)
		}
		if out := run(home); !strings.Contains(out, "ferrybox:link") || readFile(t, real) != oldKey+"\n"+newLine+"\n" {
			t.Errorf("%q", out)
		}
	})
	t.Run("read-only folder", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root writes anywhere")
		}
		home, file := rotateHome(t, oldKey+"\n"+newLine+"\n")
		os.Chmod(filepath.Dir(file), 0o500)
		defer os.Chmod(filepath.Dir(file), 0o700)
		if out := run(home); strings.Contains(out, "ferrybox:removed") || readFile(t, file) != oldKey+"\n"+newLine+"\n" {
			t.Errorf("%q", out)
		}
	})
}
