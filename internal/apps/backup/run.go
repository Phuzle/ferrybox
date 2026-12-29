package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

// Runner runs a command (argv, never through a shell on this side) where the
// database's containers are, with stdin (nil for none), and writes its stdout
// to stdout (nil to drop it). A command that exits with another code than 0
// gives a *RunError.
//
// Local runs on this machine. On an app's host the engine's login does it
// (FromHost adapts apps.HostLink once PR 77 is in).
type Runner interface {
	Run(ctx context.Context, argv []string, stdin io.Reader, stdout io.Writer) error
}

// RunError is a command that exited with another code than 0. Stderr is its
// last lines.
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
	return msg
}

// Local runs commands on this machine.
type Local struct{}

func (Local) Run(ctx context.Context, argv []string, stdin io.Reader, stdout io.Writer) error {
	if len(argv) == 0 {
		return errors.New("no command")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = stdin
	if stdout == nil {
		stdout = io.Discard
	}
	cmd.Stdout = stdout
	tail := &tailBuffer{max: 4096}
	cmd.Stderr = tail
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return &RunError{Argv: argv, Code: exit.ExitCode(), Stderr: tail.String()}
	}
	return err
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	max int
	b   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append(t.b[:0:0], t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return strings.ToValidUTF8(string(t.b), "?") }

// output runs argv and gives its stdout.
func output(ctx context.Context, r Runner, argv []string, stdin io.Reader) (string, error) {
	var out bytes.Buffer
	err := r.Run(ctx, argv, stdin, &out)
	return out.String(), err
}

// shell runs script with sh inside a container: docker exec -i C sh -c
// script sh args... The script gets args as $1...; nothing is put into its
// text.
func shell(ctx context.Context, r Runner, container, script string, args []string, stdin io.Reader, stdout io.Writer) error {
	argv := []string{"docker", "exec"}
	if stdin != nil {
		argv = append(argv, "-i")
	}
	argv = append(argv, container, "sh", "-c", script, "sh")
	return r.Run(ctx, append(argv, args...), stdin, stdout)
}

// prelude is put before every script: how passwords are read from variables
// where the tool runs, as Sync's dumps read them.
const prelude = `set -eu
fail() { echo "ferrybox: $1" >&2; exit 1; }
val() {
  eval "v=\${$1-}"
  [ -z "$v" ] || return 0
  eval "f=\${$1_FILE-}"
  [ -z "$f" ] || v=$(cat "$f") || fail "cannot read the file $1_FILE names"
}
first() { for n in "$@"; do val "$n"; [ -z "$v" ] || return 0; done; }
free() { df -Pk "$1" | awk 'NR==2 { print $4 * 1024 }'; }
`
