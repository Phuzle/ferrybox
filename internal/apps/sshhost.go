package apps

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// SSHHost is the HostLink over the system ssh (keys.Remote): one login per
// call, as root, the command never through a shell of the caller's making.
type SSHHost struct {
	Name   string
	Remote keys.Remote
}

var (
	_ HostLink  = SSHHost{}
	_ HostStdin = SSHHost{}
)

// HostStdin is a HostLink whose command reads its stdin from a reader, so
// what goes in (a dump) need not be in memory. SSHHost is one; a part that
// needs it asks a HostLink for it with a type assertion.
type HostStdin interface {
	RunFrom(ctx context.Context, argv []string, stdin io.Reader) ([]byte, error)
}

// maxRunOutput is the most Run keeps of what a command writes.
const maxRunOutput = 64 << 20

// maxStderr is how much of a command's stderr comes back in a RunError.
const maxStderr = 4000

func (h SSHHost) Host() string { return h.Name }

func (h SSHHost) Run(ctx context.Context, argv []string, stdin []byte) ([]byte, error) {
	var in io.Reader
	if stdin != nil {
		in = bytes.NewReader(stdin)
	}
	return h.RunFrom(ctx, argv, in)
}

func (h SSHHost) RunFrom(ctx context.Context, argv []string, stdin io.Reader) ([]byte, error) {
	var out limitedBuffer
	err := h.run(ctx, argv, stdin, &out)
	if err == nil && out.over {
		err = fmt.Errorf("%s wrote more than %d MB", argv[0], maxRunOutput>>20)
	}
	return out.b.Bytes(), err
}

func (h SSHHost) Stream(ctx context.Context, argv []string, w io.Writer) error {
	return h.run(ctx, argv, nil, w)
}

func (h SSHHost) ReadFile(ctx context.Context, path string) ([]byte, error) {
	b, err := h.Run(ctx, []string{"sh", "-c", `[ -e "$1" ] || exit 66; exec cat -- "$1"`, "sh", path}, nil)
	var re *RunError
	if errors.As(err, &re) && re.Code == 66 {
		return nil, fs.ErrNotExist
	}
	return b, err
}

func (h SSHHost) WriteFile(ctx context.Context, path string, data []byte, mode fs.FileMode) error {
	_, err := h.Run(ctx, []string{"sh", "-c", `umask 077; t="$1.ferrybox-new"
cat > "$t" && chmod "$2" "$t" && sync "$t" 2>/dev/null; [ -s "$t" ] || [ "$3" = 0 ] || { rm -f "$t"; exit 1; }
mv -f "$t" "$1"`, "sh", path, strconv.FormatUint(uint64(mode.Perm()), 8), strconv.Itoa(len(data))}, data)
	return err
}

// run runs argv with its stdout to w. The end of what the host sends is a
// mark (random for each call, so no output can fake it), the exit code and
// the end of stderr; w gets everything before the mark.
func (h SSHHost) run(ctx context.Context, argv []string, stdin io.Reader, w io.Writer) error {
	if len(argv) == 0 {
		return errors.New("no command")
	}
	var q []string
	for _, a := range argv {
		q = append(q, remotesh.Quote(a))
	}
	r := make([]byte, 12)
	_, _ = rand.Read(r)
	mark := "\nferrybox-run-end-" + hex.EncodeToString(r) + " "
	script := `t=$(mktemp) || exit 1
(exec ` + strings.Join(q, " ") + `) 2>"$t"
c=$?
printf '` + strings.ReplaceAll(mark, "\n", `\n`) + `%s\n' "$c"
tail -c ` + strconv.Itoa(maxStderr) + ` "$t"
rm -f "$t"
`
	s, err := h.Remote.Open(ctx, h.Name, script)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	defer s.Close()
	go func() {
		if stdin != nil {
			_, _ = io.Copy(s.In, stdin)
		}
		s.In.Close()
	}()
	tw := &tailWriter{w: w, keep: len(mark) + 24 + maxStderr}
	if _, err := io.Copy(tw, s.Out); err != nil {
		return fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	i := bytes.LastIndex(tw.tail, []byte(mark))
	if i < 0 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %w", ErrNoAnswer, s.Failure())
	}
	if _, err := w.Write(tw.tail[:i]); err != nil {
		return err
	}
	rest := string(tw.tail[i+len(mark):])
	codeText, stderr, _ := strings.Cut(rest, "\n")
	code, err := strconv.Atoi(strings.TrimSpace(codeText))
	if err != nil {
		return fmt.Errorf("%w: no exit code", ErrNoAnswer)
	}
	if code != 0 {
		return &RunError{Argv: argv, Code: code, Stderr: stderr}
	}
	return nil
}

// tailWriter passes everything to w but the last keep bytes, which it holds.
type tailWriter struct {
	w    io.Writer
	keep int
	tail []byte
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.tail = append(t.tail, p...)
	if n := len(t.tail) - t.keep; n > 0 {
		if _, err := t.w.Write(t.tail[:n]); err != nil {
			return 0, err
		}
		t.tail = append(t.tail[:0], t.tail[n:]...)
	}
	return len(p), nil
}

// limitedBuffer keeps up to maxRunOutput bytes and notes more.
type limitedBuffer struct {
	b    bytes.Buffer
	over bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := maxRunOutput - l.b.Len(); len(p) > room {
		l.b.Write(p[:max(room, 0)])
		l.over = true
		return len(p), nil
	}
	return l.b.Write(p)
}
