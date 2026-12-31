package apps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
)

// HostLink is a login on one host, as every part uses it for what it does
// there. The engine (part 4) makes them over ssh; appstest.Host is a
// stand-in for tests. Part 4 may add to it; say so on the board first.
type HostLink interface {
	// Host is the host's name (HostRef.Host).
	Host() string
	// Run runs argv on the host as root, never through a shell, with stdin
	// (nil for none), and gives what it wrote to stdout. A command that
	// exits with another code than 0 gives a *RunError; a host that does
	// not answer gives an error that wraps ErrNoAnswer.
	Run(ctx context.Context, argv []string, stdin []byte) ([]byte, error)
	// Stream runs argv as Run does, and writes stdout to w as it comes (a
	// log that follows), until the command ends or ctx is done.
	Stream(ctx context.Context, argv []string, w io.Writer) error
	// ReadFile reads a file as root; fs.ErrNotExist when there is none.
	ReadFile(ctx context.Context, path string) ([]byte, error)
	// WriteFile writes a file as root, whole or not at all (a temporary
	// file renamed over it), with mode.
	WriteFile(ctx context.Context, path string, data []byte, mode fs.FileMode) error
}

// ErrNoAnswer: the host does not answer (the login failed or broke off).
// What a command did there is then not known.
var ErrNoAnswer = errors.New("the host does not answer")

// RunError is a command on a host that exited with another code than 0.
type RunError struct {
	Argv   []string
	Code   int
	Stderr string
}

func (e *RunError) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = fmt.Sprintf("exit code %d", e.Code)
	}
	name := "command"
	if len(e.Argv) > 0 {
		name = e.Argv[0]
	}
	return name + ": " + msg
}
