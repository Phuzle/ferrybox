package backup

import (
	"errors"

	"context"
	"fmt"
	"github.com/Phuzle/ferrybox/internal/apps"
	"io"
)

// HostRunner is the part of apps.HostLink (PR 77) a restore needs: Run with
// stdin as bytes.
type HostRunner interface {
	Run(ctx context.Context, argv []string, stdin []byte) ([]byte, error)
}

// MaxHostStdin is the largest dump FromHost sends. apps.HostLink takes stdin
// as bytes; a streaming Run (asked on the board) lifts this.
const MaxHostStdin = 512 << 20

// FromHost makes a Runner of an app host's login.
func FromHost(h HostRunner) Runner { return hostRunner{h} }

type hostRunner struct{ h HostRunner }

func (r hostRunner) Run(ctx context.Context, argv []string, stdin io.Reader, stdout io.Writer) error {
	var in []byte
	if stdin != nil {
		b, err := io.ReadAll(io.LimitReader(stdin, MaxHostStdin+1))
		if err != nil {
			return err
		}
		if len(b) > MaxHostStdin {
			return fmt.Errorf("the dump is bigger than %s, which cannot go to a host yet", bytesText(MaxHostStdin))
		}
		in = b
	}
	out, err := r.h.Run(ctx, argv, in)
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
