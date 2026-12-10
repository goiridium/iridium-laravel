// Package iridiumtest starts tests of a Laravel for Go application whose
// Iridium panels the iridiumlaravel plugin serves.
//
// New is laraveltest.New with laraveltest.RefreshDatabase: each test gets a
// migrated database whose writes roll back when it ends. Panels on
// laraveldriver run their queries on each request's database, so they read
// and write the test's.
//
// Iridium keeps its app in package globals, so the plugin builds it once per
// process, from the first application's settings, and every later client
// mounts that app. A GORM pool opened with WithGORM is the plugin's own, on
// the first application's database, and doesn't see a test's transaction:
// test panels on gormdriver with laraveltest alone, on a database file.
package iridiumtest

import (
	"slices"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
)

// New returns a laraveltest client for the application options describe,
// with APP_ENV set to testing and laraveltest.RefreshDatabase. The database
// is the application's: DATABASE_URL, from .env.testing, .env or an Env
// option; on SQLite, RefreshDatabase gives each client one in memory.
// Laravel's SQLite driver is added to the options' drivers, so an
// application on PostgreSQL can be tested on SQLite. Options in with apply
// after New's.
func New(t testing.TB, options laravel.Options, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	if !slices.Contains(options.Drivers, sqlite.Driver) {
		options.Drivers = append(slices.Clip(options.Drivers), sqlite.Driver)
	}
	base := []laraveltest.Option{
		laraveltest.Env(map[string]string{"APP_ENV": "testing"}),
		laraveltest.RefreshDatabase,
	}
	return laraveltest.New(t, options, append(base, with...)...)
}
