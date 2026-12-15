// Package requestmemo keeps values worked out for a request, so the field
// rules of one form can share one run of a form struct's validation.
package requestmemo

import (
	"context"
	"errors"
	"sync"
)

// ErrRunning is Do's error for a key whose fn is still running, as when fn
// itself leads back to Do with its key.
var ErrRunning = errors.New("requestmemo: the value is being worked out")

type key struct{}

// store is a request's memo.
type store struct {
	mu      sync.Mutex
	entries map[any]*entry
}

type entry struct {
	done  bool
	value any
	err   error
}

// With returns ctx with an empty memo, for a request. A context that has
// one keeps it.
func With(ctx context.Context) context.Context {
	if _, ok := ctx.Value(key{}).(*store); ok {
		return ctx
	}
	return context.WithValue(ctx, key{}, &store{entries: map[any]*entry{}})
}

// Do returns fn's value and error, worked out once for each k in ctx's memo.
// k must be comparable. Without a memo in ctx, fn runs every time.
//
// A call for k while k's fn runs returns ErrRunning rather than waiting: a
// request's form is checked on one goroutine, where waiting for the fn that
// called back into Do would never end. If fn panics, the next call runs
// it again.
func Do[T any](ctx context.Context, k any, fn func() (T, error)) (T, error) {
	s, ok := ctx.Value(key{}).(*store)
	if !ok {
		return fn()
	}
	var zero T
	s.mu.Lock()
	if e, found := s.entries[k]; found {
		s.mu.Unlock()
		if !e.done {
			return zero, ErrRunning
		}
		value, _ := e.value.(T)
		return value, e.err
	}
	e := &entry{}
	s.entries[k] = e
	s.mu.Unlock()

	finished := false
	defer func() {
		if !finished {
			s.mu.Lock()
			delete(s.entries, k)
			s.mu.Unlock()
		}
	}()
	value, err := fn()
	s.mu.Lock()
	e.value, e.err, e.done = value, err, true
	s.mu.Unlock()
	finished = true
	return value, err
}
