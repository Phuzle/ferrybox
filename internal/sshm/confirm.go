package sshm

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"sync"
	"time"
)

const (
	// ConfirmFor is how long a confirm token (DELETE /v1/hosts/{name},
	// POST /v1/ssh/include, DELETE /v1/forwards/{id} from the dashboard)
	// stays good; maxConfirms caps tokens not yet used or expired: past it,
	// the oldest goes.
	ConfirmFor  = 2 * time.Minute
	maxConfirms = 16
)

// errStaleConfirm answers a ?confirm= token that is not good for the change.
var errStaleConfirm = errors.New("that confirmation is unknown, used, expired or for something else: ask again")

// confirmation is what a confirm token allows: one change to one target
// ("host:<name>", "include:<file>", "forward:<id>:<forward>"), until
// expires.
type confirmation struct {
	target  string
	expires time.Time
}

// confirmTokens are the confirm tokens of one service: random, one use
// (spent even when sent for another target), ConfirmFor long, at most
// maxConfirms at a time. The zero value is ready to use.
type confirmTokens struct {
	mu sync.Mutex
	m  map[string]confirmation // by token
}

// take spends token and reports whether it allowed target at now. An
// empty token is (false, nil); a token that does not allow target is
// (false, errStaleConfirm).
func (c *confirmTokens) take(now time.Time, token, target string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for t, v := range c.m {
		if !now.Before(v.expires) {
			delete(c.m, t)
		}
	}
	if token == "" {
		return false, nil
	}
	v, ok := c.m[token]
	delete(c.m, token)
	if !ok || v.target != target {
		return false, errStaleConfirm
	}
	return true, nil
}

// issue makes a token for target, dropping the oldest past maxConfirms.
func (c *confirmTokens) issue(now time.Time, target string) (string, time.Time) {
	b := make([]byte, 18)
	rand.Read(b)
	token := base64.RawURLEncoding.EncodeToString(b)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]confirmation{}
	}
	for len(c.m) >= maxConfirms {
		first := ""
		for t, v := range c.m {
			if first == "" || v.expires.Before(c.m[first].expires) {
				first = t
			}
		}
		delete(c.m, first)
	}
	expires := now.Add(ConfirmFor)
	c.m[token] = confirmation{target: target, expires: expires}
	return token, expires.UTC()
}

// len is how many tokens are kept (tests).
func (c *confirmTokens) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}
