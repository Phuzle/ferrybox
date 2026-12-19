//go:build unix

package aws

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// An aws that never answers is killed with its children at the deadline;
// the status says so plainly and the log keeps the end of its stderr,
// with the token hidden.
func TestNoAnswerKillsGroup(t *testing.T) {
	p := lockHome(t)
	cli, _ := fakeAWS(t, p)
	state := t.TempDir()
	t.Setenv("FAKE_STATE", state)
	sts := filepath.Join(t.TempDir(), "sts")
	os.WriteFile(sts, []byte("hang"), 0o600)
	t.Setenv("FAKE_STS", sts)
	old := whoamiTimeout
	whoamiTimeout = time.Second
	t.Cleanup(func() { whoamiTimeout = old })
	var logs syncBuffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	s := &Sessions{Paths: p, AWSPath: cli.Path, log: log}

	start := time.Now()
	st, err := s.Status(context.Background(), "a1", Refresh)
	took := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if took > 3*time.Second {
		t.Errorf("took %v: aws was not killed at the deadline", took)
	}
	ps := st.Profiles[0]
	if ps.Healthy || ps.NeedsSignIn || !strings.HasPrefix(ps.Error, "aws did not answer within 1 s") {
		t.Errorf("status: %+v", ps)
	}
	if strings.Contains(ps.Error, fakeToken()) || !strings.Contains(ps.Error, "still waiting for portal") {
		t.Errorf("error: %q", ps.Error)
	}

	data, err := os.ReadFile(filepath.Join(state, "pids"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range strings.Fields(string(data)) {
		pid, _ := strconv.Atoi(f)
		deadline := time.Now().Add(3 * time.Second)
		for syscall.Kill(pid, 0) == nil {
			if time.Now().After(deadline) {
				syscall.Kill(pid, syscall.SIGKILL)
				t.Fatalf("pid %d (of %s) still running after the deadline", pid, data)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	l := logs.String()
	if !strings.Contains(l, "level=WARN") || !strings.Contains(l, `msg="aws failed"`) ||
		!strings.Contains(l, "aws sts get-caller-identity") || !strings.Contains(l, "Refreshing the SSO token") {
		t.Errorf("log:\n%s", l)
	}
	if strings.Contains(l, fakeToken()) {
		t.Errorf("token in the log:\n%s", l)
	}

	// The caller giving up is not aws's fault: ctx's error, nothing logged.
	n := len(logs.String())
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	c := &CLI{Paths: p, Path: cli.Path, Log: log}
	if _, err := c.WhoAmI(ctx, "a1"); !errors.Is(err, context.DeadlineExceeded) || errors.As(err, new(*NoAnswerError)) {
		t.Errorf("caller's deadline: %v", err)
	}
	if len(logs.String()) != n {
		t.Errorf("logged a caller's own deadline:\n%s", logs.String()[n:])
	}
}
