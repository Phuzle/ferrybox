package apps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"strings"
	"testing"
)

// Every literal segment of the engine's routes right under /v1/apps/ is a
// reserved name, so no app is hidden by a route.
func TestEngineRoutesReserved(t *testing.T) {
	var patterns []string
	for _, r := range (&Daemon{}).Routes() {
		patterns = append(patterns, r.Pattern)
	}
	if err := CheckRoutes(patterns); err != nil {
		t.Fatal(err)
	}
}

func TestTailWriter(t *testing.T) {
	var out bytes.Buffer
	tw := &tailWriter{w: &out, keep: 4}
	for _, p := range []string{"ab", "cdefg", "h", ""} {
		_, _ = tw.Write([]byte(p))
	}
	if out.String() != "abcd" || string(tw.tail) != "efgh" {
		t.Fatalf("%q %q", out.String(), tw.tail)
	}
}

// TestRealSSHHost runs the HostLink over ssh on the test server
// (FERRYBOX_APPS_TEST_SERVER, as TestRealHelper).
func TestRealSSHHost(t *testing.T) {
	s := newRealServer(t)
	h := SSHHost{Name: s.host, Remote: s.runner.Remote}
	ctx := context.Background()
	odd := "it's $HOME `x` \"q\"\n; rm -rf /nothing"
	out, err := h.Run(ctx, []string{"printf", "%s", odd}, nil)
	if err != nil || string(out) != odd {
		t.Fatalf("argv: %q %v", out, err)
	}
	in := bytes.Repeat([]byte("dump line\x00\xff\n"), 200000)
	out, err = h.Run(ctx, []string{"sha256sum"}, in)
	if err != nil || !strings.HasPrefix(string(out), sha(in)) {
		t.Fatalf("stdin: %q %v", out, err)
	}
	_, err = h.Run(ctx, []string{"sh", "-c", "echo out; echo why >&2; exit 3"}, nil)
	var re *RunError
	if !errors.As(err, &re) || re.Code != 3 || strings.TrimSpace(re.Stderr) != "why" {
		t.Fatalf("exit: %v", err)
	}
	p := "/tmp/ferrybox-sshhost-test"
	if err := h.WriteFile(ctx, p, in, 0o640); err != nil {
		t.Fatal(err)
	}
	b, err := h.ReadFile(ctx, p)
	if err != nil || !bytes.Equal(b, in) {
		t.Fatalf("read back: %d bytes, %v", len(b), err)
	}
	if mode := strings.TrimSpace(s.exec("stat -c %a " + p)); mode != "640" {
		t.Fatalf("mode %s", mode)
	}
	if _, err := h.ReadFile(ctx, p+"-none"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
	var streamed bytes.Buffer
	if err := h.Stream(ctx, []string{"sh", "-c", "for i in 1 2 3; do echo line $i; done"}, &streamed); err != nil || streamed.String() != "line 1\nline 2\nline 3\n" {
		t.Fatalf("stream: %q %v", streamed.String(), err)
	}
	s.exec("rm -f " + p)
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
