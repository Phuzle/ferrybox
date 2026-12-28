package proxy

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// recordRunner records each script and its input and answers from a func.
type recordRunner struct {
	mu      sync.Mutex
	scripts []string
	stdins  [][]byte
	answer  func(script string) (string, int)
}

func (r *recordRunner) Run(_ context.Context, _, script string, stdin []byte) (string, int, error) {
	r.mu.Lock()
	r.scripts = append(r.scripts, script)
	r.stdins = append(r.stdins, stdin)
	r.mu.Unlock()
	out, status := r.answer(script)
	return out, status, nil
}

// localRunner runs scripts with sh on this machine, with ferrybox's folder
// moved into a temporary root and docker, flock and the others replaced by
// the fakes in bin/.
type localRunner struct {
	root string
	bin  string
}

func newLocalRunner(t *testing.T) *localRunner {
	t.Helper()
	root := t.TempDir()
	l := &localRunner{root: root, bin: filepath.Join(root, "bin-fake")}
	if err := os.MkdirAll(l.bin, 0o755); err != nil {
		t.Fatal(err)
	}
	// flock: macOS has none; the lock itself is the host's business.
	l.fake(t, "flock", "exit 0\n")
	return l
}

func (l *localRunner) fake(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(l.bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (l *localRunner) path(p string) string {
	return filepath.Join(l.root, strings.TrimPrefix(p, "/"))
}

func (l *localRunner) Run(ctx context.Context, _, script string, stdin []byte) (string, int, error) {
	script = strings.ReplaceAll(script, apps.ServerRoot, l.path(apps.ServerRoot))
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+l.bin+":"+os.Getenv("PATH"), "FAKE_ROOT="+l.root)
	cmd.Stdin = bytes.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		return out.String(), ee.ExitCode(), nil
	}
	return out.String(), 0, err
}
