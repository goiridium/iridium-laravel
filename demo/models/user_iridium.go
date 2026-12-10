package models

import (
	"errors"

	"github.com/goiridium/iridium/core/auth/user"
)

// User is also Iridium's user: the admin panel's users sign in with
// Laravel's session (iridiumlaravel.SignInWithLaravel), and since *User
// implements user.IUser, Iridium's callbacks get the model itself from
// ctx.UserAs[*models.User]().
func (u *User) GetID() uint             { return uint(u.ID) }
func (u *User) GetIdentifier() string   { return u.Email }
func (u *User) GetPasswordHash() string { return u.Password }

// errSignedInByLaravel is what Iridium's user lookups return: Iridium looks
// users up only to sign them in itself, which it never does here.
var errSignedInByLaravel = errors.New("models: users sign in to the admin panel through Laravel")

func (u *User) GetByID(uint) (user.IUser, error)           { return nil, errSignedInByLaravel }
func (u *User) GetByIdentifier(string) (user.IUser, error) { return nil, errSignedInByLaravel }
