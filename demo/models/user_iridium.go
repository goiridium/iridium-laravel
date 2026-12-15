package models

import (
	"github.com/goiridium/iridium/core/auth/user"
)

// User is also Iridium's user: the admin panel's users sign in with
// Laravel's session (iridiumlaravel.SignInWithLaravel), and since *User
// implements user.IUser, Iridium's callbacks get the model itself from
// ctx.UserAs[*models.User]().
func (u *User) GetID() string { return user.FormatID(u.ID) }
