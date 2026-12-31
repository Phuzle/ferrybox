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
# Only the whole file takes the place of the old one (a cut login, a full disk).
if cat > "$t" && chmod "$2" "$t" && [ $(($(wc -c <"$t"))) -eq "$3" ] && sync "$t" 2>/dev/null && mv -f "$t" "$1"; then exit 0; fi
rm -f "$t"; echo "the file did not arrive whole" >&2; exit 1`, "sh", path, strconv.FormatUint(uint64(mode.Perm()), 8), strconv.Itoa(len(data))}, data)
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
	// The mark starts with a record separator (0x1e), not a line break, so
	// the end of a log line is never held back as a possible mark.
	mark := "\x1eferrybox-run-end-" + hex.EncodeToString(r) + " "
	script := `t=$(mktemp) || exit 1
(exec ` + strings.Join(q, " ") + `) 2>"$t"
c=$?
printf '` + strings.ReplaceAll(mark, "\x1e", `\036`) + `%s\n' "$c"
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
	mw := &markWriter{w: w, mark: []byte(mark), limit: 24 + maxStderr}
	if _, err := io.Copy(mw, s.Out); err != nil {
		return fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	if !mw.found {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %w", ErrNoAnswer, s.Failure())
	}
	rest := string(mw.held)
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

// markWriter passes the command's output to w as it comes and keeps what
// follows the mark (exit code and stderr). It holds back only bytes that
// could be the start of the mark, so a live log is never held behind it.
type markWriter struct {
	w     io.Writer
	mark  []byte
	limit int    // most bytes kept after the mark
	held  []byte // before the mark: a possible start of it; after: the rest
	found bool
}

func (m *markWriter) Write(p []byte) (int, error) {
	n := len(p)
	if m.found {
		m.held = append(m.held, p[:min(len(p), max(m.limit-len(m.held), 0))]...)
		return n, nil
	}
	buf := append(m.held, p...)
	if i := bytes.Index(buf, m.mark); i >= 0 {
		if _, err := m.w.Write(buf[:i]); err != nil {
			return 0, err
		}
		after := buf[i+len(m.mark):]
		m.held = append([]byte(nil), after[:min(len(after), m.limit)]...)
		m.found = true
		return n, nil
	}
	k := len(buf)
	for j := max(0, len(buf)-len(m.mark)+1); j < len(buf); j++ {
		if bytes.HasPrefix(m.mark, buf[j:]) {
			k = j
			break
		}
	}
	if _, err := m.w.Write(buf[:k]); err != nil {
		return 0, err
	}
	m.held = append([]byte(nil), buf[k:]...)
	return n, nil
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
