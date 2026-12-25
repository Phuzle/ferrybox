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

// TestRotateScriptSignalInWrite sends the signal the moment "removed" can be
// read, when the shell may still be inside the write. zsh runs a trap right
// there, and used to write "removed" again before "restored". One try hits
// that moment only sometimes, so there are many.
func TestRotateScriptSignalInWrite(t *testing.T) {
	const tries = 25
	before := oldKey + " me\n" + otherKey + "\n" + newLine + "\n"
	after := otherKey + "\n" + newLine + "\n" + oldKey + " me\n"
	for _, sh := range rotateShells(t) {
		for name, sig := range map[string]syscall.Signal{"term": syscall.SIGTERM, "hup": syscall.SIGHUP} {
			t.Run(filepath.Base(sh)+"/"+name, func(t *testing.T) {
				t.Parallel()
				for try := range tries {
					home, file := rotateHome(t, before)
					// A shell that is just about to read may only see the
					// signal when the watcher sends its own, so not 30 s.
					c := rotateSh(sh, home, "remove", 3)
					in, _ := c.StdinPipe()
					out, _ := c.StdoutPipe()
					if err := c.Start(); err != nil {
						t.Fatal(err)
					}
					io.WriteString(in, oldKey+"\n"+newLine+"\ngo\n")
					var got []byte
					buf := make([]byte, 512)
					sent := false
					for {
						n, err := out.Read(buf)
						got = append(got, buf[:n]...)
						if !sent && strings.Contains(string(got), "ferrybox:removed\n") {
							c.Process.Signal(sig)
							sent = true
						}
						if err != nil {
							break
						}
					}
					in.Close()
					c.Wait()
					if want := "ferrybox:ready\nferrybox:removed\nferrybox:restored\n"; string(got) != want {
						t.Fatalf("try %d: answers %q, want %q", try, got, want)
					}
					if f := readFile(t, file); f != after {
						t.Fatalf("try %d: file\n%s\nwant\n%s", try, f, after)
					}
				}
			})
		}
	}
}

// TestRotateScriptManySignals keeps sending signals while the old line is put
// back. ksh broke down in one of five tries: no last answer, or a shell that
// hung. Another shell may only see a signal that comes just before its read
// when the watcher sends its own.
func TestRotateScriptManySignals(t *testing.T) {
	const tries = 10
	before := oldKey + " me\n" + newLine + "\n"
	after := newLine + "\n" + oldKey + " me\n"
	for _, sh := range rotateShells(t) {
		t.Run(filepath.Base(sh), func(t *testing.T) {
			t.Parallel()
			for try := range tries {
				home, file := rotateHome(t, before)
				c := rotateSh(sh, home, "remove", 3)
				c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
				in, _ := c.StdinPipe()
				out, _ := c.StdoutPipe()
				if err := c.Start(); err != nil {
					t.Fatal(err)
				}
				stuck := time.AfterFunc(30*time.Second, func() { syscall.Kill(-c.Process.Pid, syscall.SIGKILL) })
				io.WriteString(in, oldKey+"\n"+newLine+"\ngo\n")
				sc := bufio.NewScanner(out)
				for sc.Scan() && sc.Text() != "ferrybox:removed" {
				}
				ended := make(chan struct{})
				var answers []string
				go func() {
					defer close(ended)
					for sc.Scan() {
						answers = append(answers, sc.Text())
					}
				}()
				for i, open := 0, true; open; i++ {
					c.Process.Signal([]syscall.Signal{syscall.SIGTERM, syscall.SIGHUP}[i%2])
					select {
					case <-ended:
						open = false
					case <-time.After(time.Duration(try%4+1) * time.Millisecond):
					}
				}
				in.Close()
				c.Wait()
				stuck.Stop()
				if len(answers) != 1 || answers[0] != "ferrybox:restored" {
					t.Fatalf("try %d: answers after removed %q", try, answers)
				}
				if got := readFile(t, file); got != after {
					t.Fatalf("try %d: file\n%s\nwant\n%s", try, got, after)
				}
			}
		})
	}
}

// TestRotateScriptWatcherAlone stops the shell for good and sends the signal
// to the whole group, sleeps and watcher too. The watcher must still put the
// line back.
func TestRotateScriptWatcherAlone(t *testing.T) {
	before := oldKey + " me\n" + newLine + "\n"
	after := newLine + "\n" + oldKey + " me\n"
	for _, sh := range rotateShells(t) {
		for name, sig := range map[string]syscall.Signal{"term": syscall.SIGTERM, "hup": syscall.SIGHUP, "int": syscall.SIGINT} {
			t.Run(filepath.Base(sh)+"/"+name, func(t *testing.T) {
				t.Parallel()
				home, file := rotateHome(t, before)
				c := rotateSh(sh, home, "remove", 1)
				c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
				in, _ := c.StdinPipe()
				out, _ := c.StdoutPipe()
				if err := c.Start(); err != nil {
					t.Fatal(err)
				}
				pgid := c.Process.Pid
				defer syscall.Kill(-pgid, syscall.SIGKILL)
				io.WriteString(in, oldKey+"\n"+newLine+"\ngo\n")
				sc := bufio.NewScanner(out)
				for sc.Scan() && sc.Text() != "ferrybox:removed" {
				}
				c.Process.Signal(syscall.SIGSTOP)
				if got := readFile(t, file); got != newLine+"\n" {
					t.Fatalf("after removing:\n%s", got)
				}
				syscall.Kill(-pgid, sig)
				for end := time.Now().Add(30 * time.Second); readFile(t, file) != after; time.Sleep(100 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatalf("not put back:\n%s", readFile(t, file))
					}
				}
				// The shell wakes up to a late "keep", or to the watcher's
				// TERM. It must not say "kept", nor add the line again.
				io.WriteString(in, "keep\n")
				c.Process.Signal(syscall.SIGCONT)
				if sc.Scan(); sc.Text() != "ferrybox:restored" {
					t.Errorf("answer %q", sc.Text())
				}
				c.Wait()
				if got := readFile(t, file); got != after {
					t.Errorf("file\n%s\nwant\n%s", got, after)
				}
			})
		}
	}
}

// TestRotateScriptNoWatcher ends the watcher as it starts: without one,
// nothing may be removed.
func TestRotateScriptNoWatcher(t *testing.T) {
	bin := t.TempDir()
	// The mv is the watcher's.
	writeFile(t, filepath.Join(bin, "mv"), []byte("#!/bin/sh\nkill -KILL $PPID\n"), 0o755)
	before := oldKey + " me\n" + newLine + "\n"
	for _, sh := range rotateShells(t) {
		t.Run(filepath.Base(sh), func(t *testing.T) {
			t.Parallel()
			home, file := rotateHome(t, before)
			c := rotateSh(sh, home, "remove", 30)
			c.Env = []string{"HOME=" + home, "PATH=" + bin + ":" + os.Getenv("PATH")}
			c.Stdin = strings.NewReader(oldKey + "\n" + newLine + "\ngo\nkeep\n")
			out, _ := c.CombinedOutput()
			if !strings.Contains(string(out), "nothing was removed") || strings.Contains(string(out), "ferrybox:removed") {
				t.Errorf("answers %q", out)
			}
			if got := readFile(t, file); got != before {
				t.Errorf("file\n%s", got)
			}
			if left, _ := filepath.Glob(file + ".*"); len(left) != 0 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}

// TestRotateScriptEndsEarlyWatcher ends the watcher before its first sleep: it
// is still in its mv when the shell is done. With no sleep to end, it once
// signalled the whole process group, and the shell died without its answer.
func TestRotateScriptEndsEarlyWatcher(t *testing.T) {
	mv, err := exec.LookPath("mv")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	// The mv is the watcher's.
	writeFile(t, filepath.Join(bin, "mv"), []byte("#!/bin/sh\n"+mv+" \"$@\"\nsleep 1\n"), 0o755)
	before := oldKey + " me\n" + newLine + "\n"
	for _, sh := range rotateShells(t) {
		for _, end := range []string{"keep", "eof", "term"} {
			t.Run(filepath.Base(sh)+"/"+end, func(t *testing.T) {
				t.Parallel()
				home, file := rotateHome(t, before)
				c := rotateSh(sh, home, "remove", 30)
				c.Env = []string{"HOME=" + home, "PATH=" + bin + ":" + os.Getenv("PATH")}
				c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
				in, _ := c.StdinPipe()
				out, _ := c.StdoutPipe()
				if err := c.Start(); err != nil {
					t.Fatal(err)
				}
				defer syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
				io.WriteString(in, oldKey+"\n"+newLine+"\ngo\n")
				sc := bufio.NewScanner(out)
				for sc.Scan() && sc.Text() != "ferrybox:removed" {
				}
				answer, want := "ferrybox:restored", newLine+"\n"+oldKey+" me\n"
				switch end {
				case "keep":
					io.WriteString(in, "keep\n")
					answer, want = "ferrybox:kept", newLine+"\n"
				case "eof":
					in.Close()
				case "term":
					c.Process.Signal(syscall.SIGTERM)
				}
				if sc.Scan(); sc.Text() != answer {
					t.Errorf("answer %q, want %q", sc.Text(), answer)
				}
				c.Wait()
				if got := readFile(t, file); got != want {
					t.Errorf("file\n%s\nwant\n%s", got, want)
				}
			})
		}
	}
}

// TestRotateScriptCountFails breaks the count of the old line while it is put
// back: once by a failure, once by a second signal. "restored" must still mean
// that the line is there. A count that never works must not be called
// "restored", and the line must be there all the same.
func TestRotateScriptCountFails(t *testing.T) {
	awk, err := exec.LookPath("awk")
	if err != nil {
		t.Fatal(err)
	}
	before := oldKey + " me\n" + newLine + "\n"
	for _, sh := range rotateShells(t) {
		for name, stub := range map[string]string{
			"once":   "rm \"$HOME/arm\"; exit 1",
			"signal": "rm \"$HOME/arm\"; kill -TERM $PPID",
			"always": "exit 1",
		} {
			t.Run(filepath.Base(sh)+"/"+name, func(t *testing.T) {
				t.Parallel()
				home, file := rotateHome(t, before)
				bin := t.TempDir()
				writeFile(t, filepath.Join(bin, "awk"), []byte("#!/bin/sh\nif [ -e \"$HOME/arm\" ]; then "+stub+"; fi\nexec "+awk+" \"$@\"\n"), 0o755)
				c := rotateSh(sh, home, "remove", 1)
				c.Env = []string{"HOME=" + home, "PATH=" + bin + ":" + os.Getenv("PATH")}
				in, _ := c.StdinPipe()
				out, _ := c.StdoutPipe()
				if err := c.Start(); err != nil {
					t.Fatal(err)
				}
				defer in.Close()
				io.WriteString(in, oldKey+"\n"+newLine+"\ngo\n")
				sc := bufio.NewScanner(out)
				for sc.Scan() && sc.Text() != "ferrybox:removed" {
				}
				writeFile(t, filepath.Join(home, "arm"), nil, 0o600)
				c.Process.Signal(syscall.SIGTERM)
				last := ""
				for sc.Scan() {
					last = sc.Text()
				}
				c.Wait()
				if want := map[bool]string{true: "", false: "ferrybox:restored"}[name == "always"]; last != want {
					t.Errorf("answer %q, want %q", last, want)
				}
				if got := readFile(t, file); !strings.Contains(got, "\n"+oldKey+" me\n") {
					t.Errorf("the old line is not back:\n%s", got)
				}
			})
		}
	}
}

// TestRotateScriptSignalAnytime sends a signal at moments spread over the
// whole removal. Whatever the shell makes of it, without a "keep" the old line
// must come back, "kept" must mean that it is gone, and "restored" that it is
// there. A shell can die of the signal after "keep", with no last word: the
// client then says that it does not know.
func TestRotateScriptSignalAnytime(t *testing.T) {
	before := oldKey + " me\n" + newLine + "\n"
	for _, sh := range rotateShells(t) {
		for name, sig := range map[string]syscall.Signal{"term": syscall.SIGTERM, "hup": syscall.SIGHUP} {
			t.Run(filepath.Base(sh)+"/"+name, func(t *testing.T) {
				t.Parallel()
				for i := range 50 {
					keep := i%2 == 0
					home, file := rotateHome(t, before)
					c := rotateSh(sh, home, "remove", 3)
					in, _ := c.StdinPipe()
					out, _ := c.StdoutPipe()
					if err := c.Start(); err != nil {
						t.Fatal(err)
					}
					io.WriteString(in, oldKey+"\n"+newLine+"\n")
					sc := bufio.NewScanner(out)
					sc.Scan()
					if io.WriteString(in, "go\n"); keep {
						io.WriteString(in, "keep\n")
					} else {
						in.Close()
					}
					time.Sleep(time.Duration(i) * time.Millisecond)
					c.Process.Signal(sig)
					last := sc.Text()
					for sc.Scan() {
						last = sc.Text()
					}
					c.Wait()
					in.Close()
					there := func() bool { return strings.Contains(readFile(t, file), oldKey) }
					switch {
					case last == "ferrybox:kept":
						if !keep || there() {
							t.Errorf("after %d ms: kept, but asked to: %v, old line there: %v", i, keep, there())
						}
					case last == "ferrybox:restored":
						if !there() {
							t.Errorf("after %d ms: restored, but the old line is not there", i)
						}
					case !keep:
						for end := time.Now().Add(20 * time.Second); !there(); time.Sleep(50 * time.Millisecond) {
							if time.Now().After(end) {
								t.Fatalf("after %d ms: answer %q, and the old line never came back", i, last)
							}
						}
					}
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
