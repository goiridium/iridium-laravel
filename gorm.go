package iridiumlaravel

import (
	"cmp"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/db"
	lpostgres "go.laravel.com/db/postgres"
	lsqlite "go.laravel.com/db/sqlite"

	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// openGORM opens WithGORM's pool on Laravel's database: a pool of its own,
// since Laravel's is reachable only from a request's or the app's context,
// after packages have registered, and Iridium's GORM drivers need GORM while
// panels are built. GORM doesn't ping the database on opening, so a process
// that never queries it, such as `./app list`, never connects.
func (p *Plugin) openGORM(cfg *config.Config) (*gorm.DB, error) {
	dialector, err := p.gorm(cfg)
	if err != nil {
		return nil, err
	}
	return gorm.Open(dialector, &gorm.Config{
		// Laravel stores timestamps in UTC; GORM's default is local time.
		NowFunc:              func() time.Time { return time.Now().UTC() },
		DisableAutomaticPing: true,
	})
}

// dialectorFor opens the pool with Laravel's own driver for the database
// URL's scheme, so it has the settings Laravel's pool has (SQLite's pragmas,
// write-locking transactions and UTC times; the pool's size, lifetime, Init
// statements and Password callback), and hands it to GORM's dialector for the
// database.
func dialectorFor(cfg *config.Config) (gorm.Dialector, error) {
	conn := cfg.Database.Connection
	url := cmp.Or(conn.WriteURL, conn.URL)
	if url == "" {
		return nil, errors.New("DATABASE_URL is empty")
	}
	options := db.Config{
		URL:            url,
		BasePath:       cfg.App.BasePath,
		MaxConnections: conn.MaxConnections,
		MaxLifetime:    conn.MaxLifetime,
		Init:           conn.Init,
		Password:       conn.Password,
	}
	scheme, _, _ := strings.Cut(url, ":")
	switch scheme {
	case "sqlite":
		pool, _, err := lsqlite.Driver.Open(options)
		if err != nil {
			return nil, err
		}
		return sqlite.New(sqlite.Config{Conn: pool}), nil
	case "postgres", "postgresql":
		pool, _, err := lpostgres.Driver.Open(options)
		if err != nil {
			return nil, err
		}
		return postgres.New(postgres.Config{Conn: pool}), nil
	}
	return nil, fmt.Errorf("no GORM dialector for a %q URL: set one with GORMDialector", scheme)
}
