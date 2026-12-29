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
		// A dump comes out as it is made, never whole in memory.
		err = streams.Stream(ctx, argv, stdout)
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
	if stdout != nil && len(out) > 0 {
		if _, werr := stdout.Write(out); err == nil {
			err = werr
		}
	}
	return err
}
