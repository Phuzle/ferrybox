package remotesh

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBootstrapQuoting(t *testing.T) {
	inner := strings.TrimSuffix(strings.TrimPrefix(Bootstrap, "exec sh -c '"), "' ferrybox")
	if inner == Bootstrap || strings.Count(Bootstrap, "'") != 2 {
		t.Fatalf("Bootstrap is not exec sh -c '...' ferrybox: %s", Bootstrap)
	}
	for _, bad := range []string{"'", `\`, "\n", "\r", "!", "`"} {
		if strings.Contains(inner, bad) {
			t.Errorf("Bootstrap contains %q; every login shell must read it the same", bad)
		}
	}
	// Outside the quotes, only plain words.
	if strings.Trim("exec sh -c  ferrybox", "abcdefghijklmnopqrstuvwxyz -") != "" {
		t.Error("unexpected characters outside the quotes")
	}
}

func TestEncodeDecode(t *testing.T) {
	var all []byte
	for i := 1; i < 256; i++ {
		all = append(all, byte(i))
	}
	for _, s := range []string{"", "a", "é\n'\"\\!$`", string(all)} {
		d := Encode(s)
		if strings.Trim(d, "0123456789") != "" || len(d) != 3*len(s) {
			t.Errorf("Encode(%q) = %q", s, d)
		}
		if got, err := Decode(d); err != nil || got != s {
			t.Errorf("Decode(Encode(%q)) = %q, %v", s, got, err)
		}
	}
	for _, bad := range []string{"1", "12", "256", "-01", "abc"} {
		if _, err := Decode(bad); err == nil {
			t.Errorf("Decode(%q) worked", bad)
		}
	}
	if _, err := Command("a\x00b"); err == nil {
		t.Error("NUL accepted")
	}
	if _, err := Command(strings.Repeat("x", MaxScript+1)); err == nil {
		t.Error("oversized script accepted")
	}
}

// Shells lists the login shells installed here (sh always), for tests that
// run a remote command the way sshd does: <shell> -c CMD.
func Shells(t *testing.T) []string {
	var out []string
	for _, s := range []string{"sh", "dash", "bash", "zsh", "ksh", "mksh", "csh", "tcsh", "fish"} {
		if p, err := exec.LookPath(s); err == nil {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		t.Skip("no sh")
	}
	return out
}

func TestCommandUnderLoginShells(t *testing.T) {
	var all []byte
	for i := 1; i < 256; i++ {
		all = append(all, byte(i))
	}
	payload := string(all) + "\n'\"\\ !! $HOME `id` * ~"
	// The script prints the payload byte for byte (no newline added), then
	// what it reads from stdin.
	script := "printf '%s' " + Quote(payload) + "\nprintf '|'\ncat\n"
	cmd, err := Command(script)
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range Shells(t) {
		t.Run(filepath.Base(sh), func(t *testing.T) {
			c := exec.Command(sh, "-c", cmd)
			c.Env = []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "LANG=en_US.UTF-8"}
			c.Stdin = strings.NewReader("from stdin\n")
			var out, errb bytes.Buffer
			c.Stdout, c.Stderr = &out, &errb
			if err := c.Run(); err != nil {
				t.Fatalf("%v: %s", err, errb.String())
			}
			if want := payload + "|from stdin\n"; out.String() != want {
				t.Errorf("got  %q\nwant %q\nstderr %s", out.String(), want, errb.String())
			}
		})
	}
}

func TestQuote(t *testing.T) {
	for in, want := range map[string]string{
		"plain/path-1.2": "plain/path-1.2",
		"":               "''",
		"a b":            "'a b'",
		"it's":           `'it'\''s'`,
	} {
		if got := Quote(in); got != want {
			t.Errorf("Quote(%q) = %q, want %q", in, got, want)
		}
	}
}
