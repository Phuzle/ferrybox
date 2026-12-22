// Package confirm has the one-use tokens behind API changes that take two
// requests: the first changes nothing and answers with a token bound to
// what it would do, the second carries the token and does it.
package confirm

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"sync"
	"time"
)

const (
	// For is how long a token stays good.
	For = 2 * time.Minute
	// Max caps a Tokens' tokens not yet used or expired: past it, the
	// oldest goes.
	Max = 16
)

// ErrStale answers a token that is not good for the change.
var ErrStale = errors.New("that confirmation is unknown, used, expired or for something else: ask again")

// confirmation is what a token allows: one change to one target, until
// expires.
type confirmation struct {
	target  string
	expires time.Time
}

// Tokens are the confirm tokens of one service: random, one use (spent
// even when sent for another target), For long, at most Max at a time. The
// zero value is ready to use.
type Tokens struct {
	mu sync.Mutex
	m  map[string]confirmation // by token
}

// Take spends token and reports whether it allowed target at now. An empty
// token is (false, nil); a token that does not allow target is (false,
// ErrStale).
func (c *Tokens) Take(now time.Time, token, target string) (bool, error) {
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
		return false, ErrStale
	}
	return true, nil
}

// Issue makes a token for target, dropping the oldest past Max. The target
// must name the change and everything the user is shown about it that
// matters, quoted so that two changes never share one.
func (c *Tokens) Issue(now time.Time, target string) (string, time.Time) {
	b := make([]byte, 18)
	rand.Read(b)
	token := base64.RawURLEncoding.EncodeToString(b)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]confirmation{}
	}
	for len(c.m) >= Max {
		first := ""
		for t, v := range c.m {
			if first == "" || v.expires.Before(c.m[first].expires) {
				first = t
			}
		}
		delete(c.m, first)
	}
	expires := now.Add(For)
	c.m[token] = confirmation{target: target, expires: expires}
	return token, expires.UTC()
}

// Len is how many tokens are kept.
func (c *Tokens) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}
