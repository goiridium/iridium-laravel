package iridiumlaravel

import (
	"context"

	"go.laravel.com/web"
)

// webRequestKey keeps Laravel's request in the context of the request Iridium
// serves.
type webRequestKey struct{}

// carryRequest keeps Laravel's request in the context Iridium serves, for
// WebRequest.
func carryRequest(r *web.Request, next web.Next) *web.Response {
	return next(r.WithContext(WithWebRequest(r.Context(), r)))
}

// WithWebRequest returns ctx carrying Laravel's request r, as the plugin's
// routes give it to Iridium, for code that serves Iridium another way, such
// as a test calling a handler itself.
func WithWebRequest(ctx context.Context, r *web.Request) context.Context {
	return context.WithValue(ctx, webRequestKey{}, r)
}

// WebRequest returns the Laravel request an Iridium request came in as, from
// the context of the request Iridium serves (an Iridium callback's
// ctx.GetRequest().Context()), for Laravel APIs that take a *web.Request.
// Laravel's route parameters aren't set on it: Iridium's routes are its own.
func WebRequest(ctx context.Context) (*web.Request, bool) {
	r, ok := ctx.Value(webRequestKey{}).(*web.Request)
	return r, ok && r != nil
}
