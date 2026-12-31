package backup

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// HostRunner is the part of apps.HostLink a restore needs: Run with stdin
// as bytes.
type HostRunner interface {
	Run(ctx context.Context, argv []string, stdin []byte) ([]byte, error)
}

// MaxHostStdin is the largest dump FromHost sends to a login that takes
// stdin only as bytes. A login that streams it (apps.HostStdin, the
// engine's ssh one) has no such limit.
const MaxHostStdin = 512 << 20

// MaxHostOutput is the most a command on a host may send back, but a dump
// (dumpWriter): a host that sends more ends the command with an error, so a
// broken or hostile one can't fill ferrybox's memory.
var MaxHostOutput int64 = 64 << 20

// dumpWriter marks the writer of a dump, which has no limit (Engine.Dump).
type dumpWriter struct{ io.Writer }

// limitWriter fails once more than n bytes were written.
type limitWriter struct {
	w io.Writer
	n int64
}

func (l *limitWriter) Write(b []byte) (int, error) {
	if int64(len(b)) > l.n {
		return 0, fmt.Errorf("the host sent more than %s for one answer", bytesText(MaxHostOutput))
	}
	l.n -= int64(len(b))
	return l.w.Write(b)
}

// FromHost makes a Runner of an app host's login.
func FromHost(h HostRunner) Runner { return hostRunner{h} }

type hostRunner struct{ h HostRunner }

func (r hostRunner) Run(ctx context.Context, argv []string, stdin io.Reader, stdout io.Writer) error {
	var out []byte
	var err error
	streams, canStream := r.h.(interface {
		Stream(ctx context.Context, argv []string, w io.Writer) error
	})
	if canStream && stdin == nil && stdout != nil {
		// A dump comes out as it is made, never whole in memory; any other
		// answer has a limit.
		w := stdout
		if d, ok := stdout.(dumpWriter); ok {
			w = d.Writer
		} else {
			w = &limitWriter{w: stdout, n: MaxHostOutput}
		}
		err = streams.Stream(ctx, argv, w)
	} else if hs, ok := r.h.(apps.HostStdin); ok && stdin != nil {
		out, err = hs.RunFrom(ctx, argv, stdin)
	} else {
		var in []byte
		if stdin != nil {
			b, rerr := io.ReadAll(io.LimitReader(stdin, MaxHostStdin+1))
			if rerr != nil {
				return rerr
			}
			if len(b) > MaxHostStdin {
				return fmt.Errorf("the dump is bigger than %s, which cannot go to this host", bytesText(MaxHostStdin))
			}
			in = b
		}
		out, err = r.h.Run(ctx, argv, in)
	}
	// A command that exited with another code is this package's RunError,
	// as Local gives it.
	var re *apps.RunError
	if errors.As(err, &re) {
		err = &RunError{Argv: re.Argv, Code: re.Code, Stderr: re.Stderr}
	}
	if _, ok := stdout.(dumpWriter); !ok && int64(len(out)) > MaxHostOutput && err == nil {
		return fmt.Errorf("the host sent more than %s for one answer", bytesText(MaxHostOutput))
	}
	if stdout != nil && len(out) > 0 {
		if _, werr := stdout.Write(out); err == nil {
			err = werr
		}
	}
	return err
}
