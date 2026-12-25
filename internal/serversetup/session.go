package serversetup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// A session is one ssh login that takes commands, so that a server which
// asks for a password asks once, and so that the login that was there before
// a guarded change stays open through it.
//
// The server's side reads one line at a time from stdin: a script, each byte
// as three digits (as remotesh does on the command line, and for the same
// reason: nothing on the way can read it as something else). It runs the
// script and says how that ended, on a line with the session's own random
// word. A line that did not arrive whole has no line end, and never runs.
const (
	sessionStart = `LC_ALL=C; export LC_ALL
u=$(id -u); n=$(id -un); how=none
c=$SSH_CONNECTION
l='while IFS= read -r l; do
s=$(printf "%s\n" "$l" | awk -v f=%c "{n=length(\$0);for(i=1;i<=n;i+=3)printf(f,substr(\$0,i,3)+0)}") || s="exit 97"
(eval "$s") </dev/null 2>/dev/null
printf "\n%s end %s\n" "$1" "$?"
done'
if [ "$u" = 0 ]; then how=root
elif command -v sudo >/dev/null 2>&1; then
	if sudo -n true </dev/null >/dev/null 2>&1; then how=free
	else case " $(id -Gn) " in *" sudo "*|*" admin "*|*" wheel "*) how=password ;; esac
	fi
fi
printf '\n%s user %s\n%s conn %s\n%s ready %s\n' @W@ "$n" @W@ "$c" @W@ "$how"
if [ $how = free ]; then exec sudo -n sh -c "$l" ferrybox @W@; fi
exec sh -c "$l" ferrybox @W@
`
	maxAnswer = 256 << 10
	// connectWait is how long a login may take, with the time the user needs
	// to answer a question of ssh.
	connectWait = 3 * time.Minute
)

// lostError is a login that ended, or never began: what the server did with
// the last command is not known.
type lostError struct{ err error }

func (e *lostError) Error() string { return e.err.Error() }
func (e *lostError) Unwrap() error { return e.err }

func isLost(err error) bool {
	var l *lostError
	return errors.As(err, &l)
}

// errGarbage is a server that does not talk as ferrybox's scripts do.
var errGarbage = errors.New("the server's answer makes no sense")

type session struct {
	ssh    *keys.Session
	word   string
	chunks chan []byte
	closed chan struct{}
	buf    []byte

	user string // who logged in
	conn string // $SSH_CONNECTION there
	how  string // root, free (sudo asks nothing), password or none
}

func (s *session) root() bool { return s.how == "root" || s.how == "free" }

var connPattern = regexp.MustCompile(`^[0-9a-fA-F.:]{2,64}(%[a-zA-Z0-9._-]{1,20})? [0-9]{1,5} [0-9a-fA-F.:]{2,64}(%[a-zA-Z0-9._-]{1,20})? [0-9]{1,5}$`)
var loginPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@+-]{0,63}$`)

func openSession(ctx context.Context, remote keys.Remote, dest string) (*session, error) {
	b := make([]byte, 12)
	rand.Read(b)
	s := &session{word: "ferrybox-" + hex.EncodeToString(b), chunks: make(chan []byte), closed: make(chan struct{})}
	var err error
	if s.ssh, err = remote.Open(ctx, dest, strings.ReplaceAll(sessionStart, "@W@", s.word)); err != nil {
		return nil, &lostError{err}
	}
	go func() {
		defer close(s.chunks)
		for {
			b := make([]byte, 32<<10)
			n, err := s.ssh.Out.Read(b)
			if n > 0 {
				select {
				case s.chunks <- b[:n]:
				case <-s.closed:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	cctx, cancel := context.WithTimeout(ctx, connectWait)
	defer cancel()
	out, how, err := s.until(cctx, "ready", maxAnswer)
	if err != nil {
		s.Close()
		return nil, err
	}
	s.how = how
	for _, l := range strings.Split(out, "\n") {
		if u, ok := strings.CutPrefix(l, s.word+" user "); ok && loginPattern.MatchString(u) {
			s.user = u
		}
		if c, ok := strings.CutPrefix(l, s.word+" conn "); ok && connPattern.MatchString(c) {
			s.conn = c
		}
	}
	switch how {
	case "root", "free", "password", "none":
	default:
		s.Close()
		return nil, &lostError{errGarbage}
	}
	return s, nil
}

// until reads up to the session's line with what, and gives what came before
// it and the rest of that line. After an error the session is of no use.
func (s *session) until(ctx context.Context, what string, limit int) (before, rest string, err error) {
	mark := []byte("\n" + s.word + " " + what + " ")
	from := 0
	for {
		if i := bytes.Index(s.buf[from:], mark); i >= 0 {
			i += from
			if j := bytes.IndexByte(s.buf[i+len(mark):], '\n'); j >= 0 {
				before, rest = string(s.buf[:i]), string(s.buf[i+len(mark):i+len(mark)+j])
				s.buf = bytes.Clone(s.buf[i+len(mark)+j+1:])
				return before, rest, nil
			}
		}
		from = max(0, len(s.buf)-len(mark))
		if len(s.buf) > limit {
			return "", "", &lostError{fmt.Errorf("%w: it does not end", errGarbage)}
		}
		select {
		case b, ok := <-s.chunks:
			if !ok {
				return "", "", &lostError{s.ssh.Failure()}
			}
			s.buf = append(s.buf, b...)
		case <-ctx.Done():
			err := ctx.Err()
			if errors.Is(err, context.DeadlineExceeded) {
				err = errors.New("the server does not answer")
			}
			return "", "", &lostError{err}
		}
	}
}

// do runs a script (as root where the login allows it) and returns what it
// wrote to stdout and its exit status.
func (s *session) do(ctx context.Context, script string, wait time.Duration) (string, int, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	sent := make(chan error, 1)
	go func() {
		_, err := io.WriteString(s.ssh.In, remotesh.Encode(script)+"\n")
		sent <- err
	}()
	out, status, err := s.until(ctx, "end", maxAnswer)
	if err != nil {
		s.Close() // it may still answer the last command: never read that as the next one's
		<-sent
		return "", 0, err
	}
	if err := <-sent; err != nil {
		s.Close()
		return "", 0, &lostError{err}
	}
	code, err := strconv.Atoi(status)
	if err != nil {
		s.Close()
		return "", 0, &lostError{errGarbage}
	}
	return out, code, nil
}

// Close ends the login.
func (s *session) Close() {
	select {
	case <-s.closed:
		return
	default:
		close(s.closed)
	}
	s.ssh.Close()
}
