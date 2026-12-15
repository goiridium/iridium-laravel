// Package requestmemo keeps values worked out for a request, so the field
// rules of one form can share one run of a form struct's validation.
package requestmemo

import (
	"context"
	"sync"
)

type key struct{}

// store is a request's memo.
type store struct {
	mu      sync.Mutex
	entries map[any]*entry
}

type entry struct {
	once  sync.Once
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
func Do[T any](ctx context.Context, k any, fn func() (T, error)) (T, error) {
	s, ok := ctx.Value(key{}).(*store)
	if !ok {
		return fn()
	}
	s.mu.Lock()
	e, found := s.entries[k]
	if !found {
		e = &entry{}
		s.entries[k] = e
	}
	s.mu.Unlock()
	e.once.Do(func() { e.value, e.err = fn() })
	value, _ := e.value.(T)
	return value, e.err
}
