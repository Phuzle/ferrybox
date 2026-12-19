package aws

import (
	"context"
	"sort"
	"sync"
	"time"
)

// oneCall runs one call per key at a time and keeps its answer for TTL (an
// error for ErrTTL), as Databases does: a caller that finds a call running
// waits for it and gets its answer. At most Max answers are kept.
type oneCall[T any] struct {
	TTL, ErrTTL time.Duration
	Max         int
	Now         func() time.Time

	mu    sync.Mutex
	calls map[string]*oneCallAnswer[T]
}

type oneCallAnswer[T any] struct {
	done chan struct{}
	at   time.Time
	v    T
	err  error
}

func (f *oneCall[T]) fresh(c *oneCallAnswer[T]) bool {
	ttl := f.TTL
	if c.err != nil {
		ttl = f.ErrTTL
	}
	return f.Now().Sub(c.at) < ttl
}

// prune is Databases.prune for oneCall; f.mu is held.
func (f *oneCall[T]) prune() {
	var done []string
	for k, c := range f.calls {
		select {
		case <-c.done:
			if !f.fresh(c) {
				delete(f.calls, k)
			} else {
				done = append(done, k)
			}
		default:
		}
	}
	sort.Slice(done, func(i, j int) bool { return f.calls[done[i]].at.Before(f.calls[done[j]].at) })
	for _, k := range done {
		if len(f.calls) < f.Max {
			break
		}
		delete(f.calls, k)
	}
}

// forget drops key's answer, so the next caller asks again.
func (f *oneCall[T]) forget(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.calls[key]; c != nil {
		select {
		case <-c.done:
			delete(f.calls, key)
		default:
		}
	}
}

func (f *oneCall[T]) do(ctx context.Context, key string, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	f.mu.Lock()
	if f.calls == nil {
		f.calls = map[string]*oneCallAnswer[T]{}
		if f.Now == nil {
			f.Now = time.Now
		}
		if f.TTL <= 0 {
			f.TTL = 30 * time.Second
		}
		if f.ErrTTL <= 0 {
			f.ErrTTL = DefaultListMinAgain
		}
		if f.Max <= 0 {
			f.Max = maxAnswers
		}
	}
	if c := f.calls[key]; c != nil {
		select {
		case <-c.done:
			if f.fresh(c) {
				f.mu.Unlock()
				return c.v, c.err
			}
		default:
			f.mu.Unlock()
			select {
			case <-c.done:
				return c.v, c.err
			case <-ctx.Done():
				return zero, ctx.Err()
			}
		}
	}
	f.prune()
	c := &oneCallAnswer[T]{done: make(chan struct{})}
	f.calls[key] = c
	f.mu.Unlock()
	go func() {
		defer close(c.done)
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		c.v, c.err = fn(cctx)
		c.at = f.Now()
	}()
	select {
	case <-c.done:
		return c.v, c.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}
