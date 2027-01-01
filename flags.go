package iridiumlaravel

import (
	"context"
	"fmt"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/feature"

	iauth "github.com/goiridium/iridium/bootstrap/auth"
	"github.com/goiridium/iridium/core/context/ctxbase"
)

// Active reports whether the Laravel feature flag is on for the request ctx
// serves, for Iridium's callbacks, which return its error: a callback's
// error fails the request (or halts a form). A flag Laravel doesn't know is
// an error too. The flag is one for the whole application (feature.Global),
// the same for every user. For one decided per user, write an ability that
// checks feature.For(user), and gate with Page or the other helpers.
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
// that can't be read is the check's error: Iridium fails the request with
// it, and never allows it.
func Feature[C ctxbase.CustomContext, V any](flag *feature.Flag[feature.Global, V]) func(C) (iauth.Response, error) {
	return func(ctx C) (iauth.Response, error) {
		on, err := Active(ctx, flag)
		switch {
		case err != nil:
			return iauth.Deny(""), err
		case !on:
			return iauth.DenyAsNotFound(), nil
		}
		return iauth.Allow(), nil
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
