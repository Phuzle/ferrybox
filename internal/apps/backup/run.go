package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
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
	return shellAs(ctx, r, "", container, script, args, stdin, stdout)
}

// shellAs is shell as user in the container ("" the image's own user).
func shellAs(ctx context.Context, r Runner, user, container, script string, args []string, stdin io.Reader, stdout io.Writer) error {
	argv := []string{"docker", "exec"}
	if user != "" {
		argv = append(argv, "--user", user)
	}
	if stdin != nil {
		argv = append(argv, "-i")
	}
	argv = append(argv, container, "sh", "-c", script, "sh")
	return r.Run(ctx, append(argv, args...), stdin, stdout)
}

// execUser is the user the server's own tools run as in container: the
// image's user when it is not root, else def (the database's user in the
// official images: postgres, mysql). Never root: what a dump might make the
// client run, it runs as that user.
func execUser(ctx context.Context, r Runner, container, def string) (string, error) {
	var out strings.Builder
	if err := r.Run(ctx, []string{"docker", "inspect", "-f", "{{.Config.User}}", container}, nil, &out); err != nil {
		return "", err
	}
	u := strings.TrimSpace(out.String())
	switch name, _, _ := strings.Cut(u, ":"); name {
	case "", "root", "0":
		return def, nil
	}
	if !userRE.MatchString(u) {
		return "", fmt.Errorf("the container's user %q is not one ferrybox runs as", clip(u))
	}
	return u, nil
}

var userRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,31}(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,31})?$`)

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
