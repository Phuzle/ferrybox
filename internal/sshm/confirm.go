package sshm

import (
	"time"

	"github.com/Phuzle/ferrybox/internal/confirm"
)

const (
	// ConfirmFor is how long a confirm token (DELETE /v1/hosts/{name},
	// POST /v1/ssh/include, DELETE /v1/forwards/{id} from the dashboard)
	// stays good; maxConfirms caps tokens not yet used or expired.
	ConfirmFor  = confirm.For
	maxConfirms = confirm.Max
)

// errStaleConfirm answers a ?confirm= token that is not good for the change.
var errStaleConfirm = confirm.ErrStale

// confirmTokens are the confirm tokens of one service (confirm.Tokens),
// for targets "host:<name>", "include:<file>" and "forward:<id>:<forward>".
type confirmTokens struct{ t confirm.Tokens }

func (c *confirmTokens) take(now time.Time, token, target string) (bool, error) {
	return c.t.Take(now, token, target)
}

func (c *confirmTokens) issue(now time.Time, target string) (string, time.Time) {
	return c.t.Issue(now, target)
}

// len is how many tokens are kept (tests).
func (c *confirmTokens) len() int { return c.t.Len() }
