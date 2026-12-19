package aws

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestOneCall: callers at once share one call and its answer; errors are
// kept for ErrTTL, answers for TTL; forget asks again; the map is bounded.
func TestOneCall(t *testing.T) {
	clk := &clock{now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	f := &oneCall[int]{TTL: time.Minute, ErrTTL: 10 * time.Second, Max: 4, Now: clk.Now}
	var calls atomic.Int32
	release := make(chan struct{})
	slow := func(context.Context) (int, error) {
		calls.Add(1)
		<-release
		return 0, ErrSignedOut
	}
	ctx := context.Background()
	var wg sync.WaitGroup
	var bad atomic.Int32
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.do(ctx, "corp", slow); !errors.Is(err, ErrSignedOut) {
				bad.Add(1)
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if calls.Load() != 1 || bad.Load() != 0 {
		t.Fatalf("5 at once: %d calls, %d wrong answers", calls.Load(), bad.Load())
	}
	f.do(ctx, "corp", slow)
	if calls.Load() != 1 {
		t.Errorf("error not kept: %d calls", calls.Load())
	}
	clk.set(clk.Now().Add(10 * time.Second))
	f.do(ctx, "corp", slow)
	if calls.Load() != 2 {
		t.Errorf("error kept past ErrTTL: %d calls", calls.Load())
	}
	ok := func(context.Context) (int, error) { calls.Add(1); return 7, nil }
	f.forget("corp")
	if v, err := f.do(ctx, "corp", ok); v != 7 || err != nil || calls.Load() != 3 {
		t.Errorf("after forget: %d %v %d", v, err, calls.Load())
	}
	clk.set(clk.Now().Add(30 * time.Second))
	f.do(ctx, "corp", ok)
	if calls.Load() != 3 {
		t.Errorf("answer not kept: %d calls", calls.Load())
	}
	for i := range 20 {
		clk.set(clk.Now().Add(time.Millisecond))
		f.do(ctx, fmt.Sprint("s", i), ok)
	}
	f.mu.Lock()
	n := len(f.calls)
	f.mu.Unlock()
	if n > 4 {
		t.Errorf("%d answers kept, want at most 4", n)
	}
}
