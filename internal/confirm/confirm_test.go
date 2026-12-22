package confirm

import (
	"errors"
	"testing"
	"time"
)

func TestTokens(t *testing.T) {
	var c Tokens
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	if ok, err := c.Take(now, "", "a"); ok || err != nil {
		t.Errorf("no token: %v %v", ok, err)
	}
	if ok, err := c.Take(now, "made-up", "a"); ok || !errors.Is(err, ErrStale) {
		t.Errorf("unknown token: %v %v", ok, err)
	}
	tok, expires := c.Issue(now, "a")
	if !expires.Equal(now.Add(For)) {
		t.Errorf("expires %v", expires)
	}
	if ok, err := c.Take(now, tok, "a"); !ok || err != nil {
		t.Errorf("good token: %v %v", ok, err)
	}
	if ok, _ := c.Take(now, tok, "a"); ok {
		t.Error("a token worked twice")
	}
	// Sent for something else it is spent.
	tok, _ = c.Issue(now, "a")
	if ok, _ := c.Take(now, tok, "b"); ok {
		t.Error("a token worked for another target")
	}
	if ok, _ := c.Take(now, tok, "a"); ok {
		t.Error("a misused token was not spent")
	}
	tok, _ = c.Issue(now, "a")
	if ok, _ := c.Take(now.Add(For), tok, "a"); ok {
		t.Error("an expired token worked")
	}
	oldest, _ := c.Issue(now, "a")
	for i := range Max {
		c.Issue(now.Add(time.Duration(i+1)*time.Second), "a")
	}
	if c.Len() != Max {
		t.Errorf("%d tokens kept, want %d", c.Len(), Max)
	}
	if ok, _ := c.Take(now, oldest, "a"); ok {
		t.Error("the oldest token was kept past the cap")
	}
}
