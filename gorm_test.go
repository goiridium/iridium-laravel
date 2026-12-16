package iridiumlaravel

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"go.laravel.com/config"
	"gorm.io/driver/postgres"
)

// WithGORM's pool logs in with the password Laravel's Password callback gives
// for each connection (a token that expires, say), as Laravel's own pool does.
func TestGORMLogsInWithLaravelsPassword(t *testing.T) {
	errExpired := errors.New("the token expired")
	var asked config.PasswordRequest
	cfg := &config.Config{}
	cfg.Database.URL = "postgres://app@127.0.0.1:1/app"
	cfg.Database.Password = func(_ context.Context, req config.PasswordRequest) (string, error) {
		asked = req
		return "", errExpired
	}
	dialector, err := dialectorFor(cfg)
	must(t, err)
	pool := dialector.(*postgres.Dialector).Conn.(*sql.DB)
	defer pool.Close()

	if err := pool.PingContext(t.Context()); !errors.Is(err, errExpired) {
		t.Errorf("connecting failed with %v, want the callback's error", err)
	}
	if want := (config.PasswordRequest{Host: "127.0.0.1", Port: 1, Username: "app"}); asked != want {
		t.Errorf("the callback was asked for %+v, want %+v", asked, want)
	}
}
