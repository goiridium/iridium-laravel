package iridiumlaravel

import (
	"context"
	"fmt"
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

	// identifier names the user under Users (see GetIdentifier).
	identifier func(*U) string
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

// GetIdentifier is Users' identifier, or else the email address of a user
// type that implements auth.MustVerifyEmail, or else AuthIdentifier.
func (u *User[U]) GetIdentifier() string {
	if u.Model == nil {
		return ""
	}
	if u.identifier != nil {
		return u.identifier(u.Model)
	}
	if v, ok := any(*u.Model).(auth.MustVerifyEmail); ok {
		return v.EmailForVerification()
	}
	if v, ok := any(u.Model).(auth.MustVerifyEmail); ok {
		return v.EmailForVerification()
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
	users      auth.Users[U]
	identifier func(*U) string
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
	return p.found(p.users.FindForLogin(ctx, identifier))
}

// found wraps a user the provider found: nil and no error when it found
// none.
func (p provider[U]) found(model *U, err error) (user.IUser, error) {
	if err != nil || model == nil {
		return nil, err
	}
	w, err := newUser(model)
	if err != nil {
		return nil, err
	}
	w.identifier = p.identifier
	return w, nil
}
