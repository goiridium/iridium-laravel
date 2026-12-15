package iridiumlaravel

import (
	"context"
	"fmt"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/cache"
	"go.laravel.com/feature"

	iauth "github.com/goiridium/iridium/bootstrap/auth"
	"github.com/goiridium/iridium/core/context/ctxbase"
)

// Active reports whether the Laravel feature flag is on for the request ctx
// serves, for Iridium's callbacks, which return its error: a callback's
// error fails the request (or halts a form). A flag Laravel doesn't know is
// an error too. Laravel counts a request it has signed no one in to as a
// guest's, for which a flag is off unless defined ForGuests: under Users,
// where Iridium signs users in, define the panels' flags ForGuests.
//
//	HiddenFn(func(ctx *ctxform.Field[models.Post]) (bool, error) {
//		on, err := iridiumlaravel.Active(ctx, features.Exports)
//		return !on, err
//	})
func Active[V any](ctx ctxbase.CustomContext, flag *feature.Flag[feature.Global, V]) (on bool, err error) {
	r := ctx.GetRequest()
	defer func() {
		if p := recover(); p != nil {
			on, err = false, fmt.Errorf("iridium: feature flag: %v", p)
		}
	}()
	return feature.Active(r.Context(), flag)
}

// Feature is an Iridium Authorize callback that allows what the request asks
// while the feature flag is on, for a callback whose context type is C.
// Gate with it, not with a hidden button alone, so a request made by hand is
// refused too:
//
//	page.Authorize(iridiumlaravel.Feature[*ctxpanel.PanelPage](features.Reports))
//
// A flag that is off answers 404, as though the page weren't there. A flag
// that can't be read refuses with 403, and Laravel reports its error.
func Feature[C ctxbase.CustomContext, V any](flag *feature.Flag[feature.Global, V]) func(C) iauth.Response {
	return func(ctx C) iauth.Response {
		on, err := Active(ctx, flag)
		switch {
		case err != nil:
			laravel.Report(ctx.GetRequest().Context(), err)
			return iauth.Deny("")
		case !on:
			return iauth.DenyAsNotFound()
		}
		return iauth.Allow()
	}
}

// Cached is cache.Remember for Iridium's callbacks: fn's value, kept in
// Laravel's cache under key for ttl, or the error of fn or the cache, which
// the callback returns.
//
//	ChartDataFn(func(ctx *ctxwidget.Chart) (map[string]any, error) {
//		return iridiumlaravel.Cached(ctx, "posts:by-month", time.Hour, postsByMonth)
//	})
func Cached[T any](ctx ctxbase.CustomContext, key string, ttl time.Duration, fn func(ctx context.Context) (T, error)) (T, error) {
	return cache.Remember(ctx.GetRequest().Context(), key, ttl, fn)
}
