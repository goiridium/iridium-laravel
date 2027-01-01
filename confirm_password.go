package iridiumlaravel

import (
	"context"
	"errors"
	"log/slog"
	"math"

	"go.laravel.com/hash"
	"go.laravel.com/lang"
	"go.laravel.com/rate"

	"github.com/goiridium/iridium/core"
	"github.com/goiridium/iridium/core/auth/user"
	"github.com/goiridium/iridium/core/context/ctxform"
	"github.com/goiridium/iridium/core/field/fields"
	"github.com/goiridium/iridium/core/rules"
)

// ConfirmPasswordField is the name of ConfirmPassword's field: Laravel's
// name for a user's current password. It is on no model, so it saves
// nothing.
const ConfirmPasswordField = "current_password"

// Messages ConfirmPassword shows under its field, in the request's language
// if the app translates them. All but uncheckedPassword are Laravel's own;
// :seconds is the wait.
const (
	wrongPassword      = "The password is incorrect."
	confirmAgainSecond = "Too many attempts. Please try again in :seconds second."
	confirmAgain       = "Too many attempts. Please try again in :seconds seconds."
	uncheckedPassword  = "The password couldn't be checked. Please try again."
)

// confirmLimit is how many wrong passwords ConfirmPassword takes from a user
// a minute.
var confirmLimit = rate.PerMinute(5)

// ConfirmPassword is a password field that accepts only the panels' user's
// own password, for an action's modal form: the form's action runs once the
// user has typed it, so a destructive action asks for it first.
//
//	page.NewHeaderRecordAction[models.Post]("Delete").
//		Can(iridiumlaravel.Record(policies.DeletePost)).
//		ModalTitle("Delete this post?").ModalSubmitLabel("Delete").
//		ModalForm(Form(d).Schema(iridiumlaravel.ConfirmPassword[models.Post]()).
//			Action(func(ctx *ctxform.FormSubmit[models.Post]) error { ... }))
//
// The password is checked against the user's stored hash with Laravel's
// hash.Check. After five wrong passwords in a minute (counted per user in
// Laravel's cache, so every server shares the count) the field refuses until
// the minute is up. The check is the field's validation, so keep the form's
// validation on, as it is by default. Each submission asks again: nothing
// remembers a confirmation.
func ConfirmPassword[T core.Model]() *fields.InputResolvable[T] {
	return fields.NewInput[T](ConfirmPasswordField).
		Label("Password").
		Password().
		Required().
		ValidateFn(checkPassword[T])
}

// checkPassword is ConfirmPassword's validation.
func checkPassword[T core.Model](ctx *ctxform.Field[T]) error {
	r := ctx.GetRequest()
	// What a validation returns is shown to the user: an internal failure is
	// logged instead.
	failed := func(what string, err error) error {
		slog.ErrorContext(r.Context(), "iridium: ConfirmPassword "+what, "error", err)
		return rules.NewValidationError(lang.Get(r.Context(), uncheckedPassword))
	}
	wrong := func() error { return rules.NewValidationError(lang.Get(r.Context(), wrongPassword)) }
	password, err := ctx.GetRaw(ConfirmPasswordField)
	if err != nil {
		return failed("couldn't read its field", err)
	}
	if password == "" {
		return nil // Required says so
	}
	found, ok := ctx.User()
	if !ok || user.IsNil(found) {
		return wrong()
	}
	passwordHash, ok := passwordHashOf(found)
	if !ok {
		return wrong()
	}
	key := "iridium-confirm-password:" + found.GetID()
	// The try counts before the password is checked, as in Laravel's login
	// throttling, so tries sent at once can't slip past the limit while their
	// hashes are checked. The right password clears the count.
	if _, err := rate.Attempt(r.Context(), key, confirmLimit); err != nil {
		if tooMany, ok := errors.AsType[*rate.TooManyAttemptsError](err); ok {
			return rules.NewValidationError(waitMessage(r.Context(), tooMany, confirmAgainSecond, confirmAgain))
		}
		return failed("couldn't count the try", err)
	}
	if !hash.Check(password, passwordHash) {
		return wrong()
	}
	if err := rate.Clear(r.Context(), key); err != nil {
		slog.ErrorContext(r.Context(), "iridium: ConfirmPassword couldn't clear the user's wrong passwords", "error", err)
	}
	return nil
}

// waitMessage is one of Laravel's two messages for a limit that was reached,
// for a wait of one second and of more, in ctx's language.
func waitMessage(ctx context.Context, tooMany *rate.TooManyAttemptsError, second, seconds string) string {
	wait := max(int(math.Ceil(tooMany.RetryAfter.Seconds())), 1)
	return lang.Choice(ctx, wait, second, seconds, "seconds", wait)
}

// passwordHashOf is the hash of found's password: Iridium's
// (user.WithPassword), or, for an app's user model that is Iridium's user
// itself under SignInWithLaravel, Laravel's (AuthPassword).
func passwordHashOf(found user.IUser) (string, bool) {
	switch u := found.(type) {
	case user.WithPassword:
		return u.GetPasswordHash(), true
	case interface{ AuthPassword() string }:
		return u.AuthPassword(), true
	}
	return "", false
}
