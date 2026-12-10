package iridiumlaravel

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"

	"go.laravel.com/auth"

	"github.com/goiridium/iridium/core/auth/user"
)

// User is the panels' user for a Laravel user type: under SignInWithLaravel
// when *U doesn't implement user.IUser itself, and always under Users. In
// Iridium's callbacks, ctx.UserAs[*iridiumlaravel.User[models.User]]()
// returns it, and Model is the user.
type User[U auth.Authenticatable] struct {
	Model *U
	id    uint

	// Under Users, Iridium's own sign-in looks users up through users, and
	// identifier names them.
	users      auth.Users[U]
	identifier func(*U) string
}

func newUser[U auth.Authenticatable](u *U) (*User[U], error) {
	raw := (*u).AuthIdentifier()
	id, err := strconv.ParseUint(raw, 10, 0)
	if err != nil {
		return nil, fmt.Errorf("iridium: %s's AuthIdentifier is %q, but Iridium's user IDs are numbers", reflect.TypeFor[U](), raw)
	}
	return &User[U]{Model: u, id: uint(id)}, nil
}

// errSignedInByLaravel is what User's lookups return: Laravel finds users.
var errSignedInByLaravel = errors.New("iridium: users sign in through Laravel, which looks them up")

// GetID is AuthIdentifier as a number.
func (u *User[U]) GetID() uint { return u.id }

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

// GetPasswordHash is AuthPassword.
func (u *User[U]) GetPasswordHash() string {
	if u.Model == nil {
		return ""
	}
	return (*u.Model).AuthPassword()
}

// errNeedsContext is what User's lookups without a context return: Laravel
// finds users on the database of a request's context.
var errNeedsContext = errors.New("iridium: Laravel looks users up on a request's database; this Iridium has no user.ContextLookup")

// GetByID fails: Iridium calls GetByIDContext.
func (u *User[U]) GetByID(uint) (user.IUser, error) { return nil, u.lookupError() }

// GetByIdentifier fails: Iridium calls GetByIdentifierContext.
func (u *User[U]) GetByIdentifier(string) (user.IUser, error) { return nil, u.lookupError() }

func (u *User[U]) lookupError() error {
	if u.users == nil {
		return errSignedInByLaravel
	}
	return errNeedsContext
}

// GetByIDContext finds a signed-in user's account, under Users, through the
// app's Users provider (Find) on the request's database. A user the provider
// no longer finds is signed out.
func (u *User[U]) GetByIDContext(ctx context.Context, id uint) (user.IUser, error) {
	if u.users == nil {
		return nil, errSignedInByLaravel
	}
	return u.found(u.users.Find(ctx, strconv.FormatUint(uint64(id), 10)))
}

// GetByIdentifierContext finds the account signing in, under Users, through
// the app's Users provider (FindForLogin) on the request's database. A user
// the provider doesn't find can't sign in.
func (u *User[U]) GetByIdentifierContext(ctx context.Context, identifier string) (user.IUser, error) {
	if u.users == nil {
		return nil, errSignedInByLaravel
	}
	return u.found(u.users.FindForLogin(ctx, identifier))
}

// found wraps a user the provider found; nil, nil when it found none.
func (u *User[U]) found(model *U, err error) (user.IUser, error) {
	if err != nil || model == nil {
		return nil, err
	}
	w, err := newUser(model)
	if err != nil {
		return nil, err
	}
	w.users, w.identifier = u.users, u.identifier
	return w, nil
}

var _ user.ContextLookup = (*User[struct{ auth.Authenticatable }])(nil)
