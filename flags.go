package iridiumlaravel

import (
	"context"
	"log/slog"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/cache"
	"go.laravel.com/feature"

	"github.com/goiridium/iridium/core/context/ctxbase"
)

// Active reports whether the Laravel feature flag is on for the request ctx
// serves, for Iridium's callbacks, which can't return an error: an error is
// reported, a panic (a flag Laravel doesn't know) logged, and either way the
// flag is off. Laravel counts a request it has signed no one in to as a
// guest's, for which a flag is off unless defined ForGuests: under Users,
// where Iridium signs users in, define the panels' flags ForGuests.
//
//	if iridiumlaravel.Active(ctx, features.Exports) { ... }
func Active[V any](ctx ctxbase.CustomContext, flag *feature.Flag[feature.Global, V]) (on bool) {
	r := ctx.GetRequest()
	defer func() {
		if p := recover(); p != nil {
			slog.ErrorContext(r.Context(), "iridium: a feature flag panicked, so it is off", "panic", p, "path", r.URL.Path)
			on = false
		}
	}()
	on, err := feature.Active(r.Context(), flag)
	if err != nil {
		laravel.Report(r.Context(), err)
		return false
	}
	return on
}

// Feature is an Iridium callback (CanAccess, Can) that allows what the
// request asks while the feature flag is on, for a callback whose context
// type is C. Gate with it, not with a hidden button alone, so a request
// made by hand is refused too:
//
//	page.CanAccess(iridiumlaravel.Feature[*ctxpanel.PanelPage](features.Reports))
func Feature[C ctxbase.CustomContext, V any](flag *feature.Flag[feature.Global, V]) func(C) bool {
	return func(ctx C) bool { return Active(ctx, flag) }
}

// Cached is cache.Remember for Iridium's widget callbacks, which can't
// return an error: fn's value, kept in Laravel's cache under key for ttl.
// An error is reported, and the widget gets T's zero value.
//
//	ChartDataFn(func(ctx *ctxwidget.Chart) map[string]any {
//		return iridiumlaravel.Cached(ctx, "posts:by-month", time.Hour, postsByMonth)
//	})
func Cached[T any](ctx ctxbase.CustomContext, key string, ttl time.Duration, fn func(ctx context.Context) (T, error)) T {
	r := ctx.GetRequest()
	value, err := cache.Remember(r.Context(), key, ttl, fn)
	if err != nil {
		laravel.Report(r.Context(), err)
		var zero T
		return zero
	}
	return value
}
