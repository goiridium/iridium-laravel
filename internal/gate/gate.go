// Package gate carries the Laravel abilities given to the plugin's admin
// pages to the Iridium callbacks that check them, whatever their context.
package gate

import (
	"context"

	iauth "github.com/goiridium/iridium/bootstrap/auth"
	"github.com/goiridium/iridium/core/context/ctxbase"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
	"github.com/goiridium/iridium-laravel/internal/requestmemo"
)

// Check answers whether the panels' user of ctx's request may do something.
type Check func(ctx ctxbase.CustomContext) (iauth.Response, error)

// Ability is the Check of a Laravel ability, as iridiumlaravel.Allows
// decides it. It runs the ability once a request, however many rows and
// buttons ask. It panics without an ability; caller names the function that
// was given none.
func Ability[U any, A ~func(context.Context, *U) error](caller string, ability A) Check {
	if ability == nil {
		panic(caller + ": no ability given, so nobody's access could be checked")
	}
	key := new(int)
	return func(ctx ctxbase.CustomContext) (iauth.Response, error) {
		return requestmemo.Do(ctx.GetRequest().Context(), key, func() (iauth.Response, error) {
			return iridiumlaravel.Allows(ctx, ability)
		})
	}
}

// Allows reports whether c allows ctx's request. A nil Check allows nobody.
func (c Check) Allows(ctx ctxbase.CustomContext) (bool, error) {
	if c == nil {
		return false, nil
	}
	answer, err := c(ctx)
	return err == nil && answer.Allowed, err
}

// For is c as the Authorize of a callback whose context type is C.
func For[C ctxbase.CustomContext](c Check) func(C) (iauth.Response, error) {
	return func(ctx C) (iauth.Response, error) { return c(ctx) }
}
