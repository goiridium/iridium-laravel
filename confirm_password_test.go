package iridiumlaravel

import "testing"

// appUser is an app's user model that is Iridium's user itself, as
// under SignInWithLaravel: it has Laravel's AuthPassword, not
// GetPasswordHash.
type appUser struct{ hash string }

func (u appUser) GetID() string             { return "1" }
func (u appUser) AuthIdentifier() string    { return "1" }
func (u appUser) AuthPassword() string      { return u.hash }
func (u appUser) AuthRememberToken() string { return "" }

type passwordlessUser struct{}

func (passwordlessUser) GetID() string { return "1" }

// ConfirmPassword checks Iridium's password hash, or Laravel's on a user
// model that is Iridium's user itself.
func TestPasswordHashOf(t *testing.T) {
	wrapped := &User[appUser]{Model: &appUser{hash: "wrapped"}}
	if hash, ok := passwordHashOf(wrapped); !ok || hash != "wrapped" {
		t.Errorf("Iridium's: %q, %v", hash, ok)
	}
	if hash, ok := passwordHashOf(&appUser{hash: "own"}); !ok || hash != "own" {
		t.Errorf("Laravel's: %q, %v", hash, ok)
	}
	if _, ok := passwordHashOf(passwordlessUser{}); ok {
		t.Error("a user without a password has a hash")
	}
}
