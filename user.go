package iridiumlaravel

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"

	"go.laravel.com/auth"

	"github.com/goiridium/iridium/core/auth/user"
)

// User is the panels' user for a Laravel user type: under SignInWithLaravel
// when *U doesn't implement user.IUser itself, and always under Users. In
// Iridium's callbacks, ctx.UserAs[*iridiumlaravel.User[models.User]]()
// returns it, and Model is the user.
type User[U auth.Authenticatable] struct {
	Model *U
}

func newUser[U auth.Authenticatable](u *U) (*User[U], error) {
	if (*u).AuthIdentifier() == "" {
		return nil, fmt.Errorf("iridium: a signed-in %s's AuthIdentifier is empty", reflect.TypeFor[U]())
	}
	return &User[U]{Model: u}, nil
}

// GetID is AuthIdentifier.
func (u *User[U]) GetID() string {
	if u.Model == nil {
		return ""
	}
	return (*u.Model).AuthIdentifier()
}

// GetPasswordHash is AuthPassword: Iridium's sign-in checks the password
// against it under Users.
func (u *User[U]) GetPasswordHash() string {
	if u.Model == nil {
		return ""
	}
	return (*u.Model).AuthPassword()
}

var _ user.WithPassword = (*User[struct{ auth.Authenticatable }])(nil)

// provider is Users' user.Provider for Iridium's own sign-in (sessionguard):
// it finds users through the app's auth.Users provider, on the database of
// the request's context.
type provider[U auth.Authenticatable] struct {
	users auth.Users[U]
}

var _ user.Provider = provider[struct{ auth.Authenticatable }]{}

// FindByID finds a signed-in user's account with the provider's Find. A user
// it no longer finds is signed out.
func (p provider[U]) FindByID(ctx context.Context, id string) (user.IUser, error) {
	return p.found(p.users.Find(ctx, id))
}

// FindByIdentifier finds the account signing in with the provider's
// FindForLogin. A user it doesn't find can't sign in.
func (p provider[U]) FindByIdentifier(ctx context.Context, identifier string) (user.IUser, error) {
	model, err := p.users.FindForLogin(ctx, identifier)
	if err == nil && hasTwoFactor(model) {
		slog.WarnContext(ctx, "iridium: a user with two-factor authentication on can't sign in to the panels, since Iridium's own sign-in (Users) asks for a password only: SignInWithLaravel asks for the code too",
			"user", (*model).AuthIdentifier())
	}
	return p.found(model, err)
}

// found wraps a user the provider found: nil and no error when it found
// none, or one with two-factor authentication on, whom a password alone
// mustn't sign in. Turning it on so ends the user's sessions in the panels,
// as it does their others in Laravel.
func (p provider[U]) found(model *U, err error) (user.IUser, error) {
	model, err = auth.Found(model, err)
	if err != nil || model == nil || hasTwoFactor(model) {
		return nil, err
	}
	return newUser(model)
}

// hasTwoFactor reports whether u turned on Laravel's two-factor
// authentication. It is auth.HasTwoFactor for any user type.
func hasTwoFactor[U auth.Authenticatable](u *U) bool {
	if u == nil {
		return false
	}
	t, ok := any(*u).(auth.TwoFactorAuthenticatable)
	return ok && t.TwoFactorCredentials() != nil
}
