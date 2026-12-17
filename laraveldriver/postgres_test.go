package laraveldriver_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sync/atomic"
	"testing"

	"github.com/goiridium/iridium/core/driver"
	"github.com/goiridium/iridium/core/driver/drivertest"
	"go.laravel.com/db"
	"go.laravel.com/db/postgres"

	"github.com/goiridium/iridium-laravel/laraveldriver"
)

// postgresURL names a PostgreSQL server the Postgres tests may create
// databases on, such as postgres://postgres@localhost:5432/postgres. The
// tests are skipped without it.
const postgresURL = "LARAVELDRIVER_POSTGRES_URL"

var databases atomic.Int64

// openPostgres creates a database of its own for one test, and drops it
// when the test ends.
func openPostgres(t *testing.T) *db.DB {
	t.Helper()
	server := os.Getenv(postgresURL)
	if server == "" {
		t.Skipf("set %s to run the PostgreSQL tests", postgresURL)
	}
	admin, err := db.Open(db.Config{URL: server, MaxConnections: 2}, postgres.Driver)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	ctx := context.Background()
	name := fmt.Sprintf("laraveldriver_%d_%d", os.Getpid(), databases.Add(1))
	if _, err := admin.Exec(ctx, "create database "+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	u, err := url.Parse(server)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	conn, err := db.Open(db.Config{URL: u.String(), MaxConnections: 4}, postgres.Driver)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		_, _ = admin.Exec(ctx, "drop database if exists "+name+" with (force)")
		_ = admin.Close()
	})
	return conn
}

// eachDatabase runs test on SQLite and on PostgreSQL, each with a database
// of its own.
func eachDatabase(t *testing.T, test func(t *testing.T, conn *db.DB)) {
	t.Helper()
	for name, open := range map[string]func(*testing.T) *db.DB{"SQLite": openSQLite, "Postgres": openPostgres} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, open(t))
		})
	}
}

// TestPostgres runs the conformance suites on PostgreSQL, whose search
// (ILIKE, a cast for numbers), row locks and key sequences differ from
// SQLite's.
func TestPostgres(t *testing.T) {
	if os.Getenv(postgresURL) == "" {
		t.Skipf("set %s to run the PostgreSQL tests", postgresURL)
	}
	t.Run("Behavioural", func(t *testing.T) {
		drivertest.RunBehaviouralSuite(t, func(t *testing.T) driver.IDriver[drivertest.TestModel] {
			conn := openPostgres(t)
			testModels(t, conn)
			return laraveldriver.New[drivertest.TestModel]().On(conn)
		})
	})
	t.Run("Scoped", func(t *testing.T) {
		drivertest.RunScopedSuite(t, func(t *testing.T) (scoped, all driver.IDriver[drivertest.TestModel]) {
			conn := openPostgres(t)
			testModels(t, conn)
			return laraveldriver.New[drivertest.TestModel]().On(conn).WithQuery(inScope),
				laraveldriver.New[drivertest.TestModel]().On(conn)
		})
	})
	t.Run("UpsertAdvancesTheSequence", func(t *testing.T) {
		t.Parallel()
		conn := openPostgres(t)
		testModels(t, conn)
		d := laraveldriver.New[drivertest.TestModel]().On(conn)
		ctx := context.Background()
		first, err := d.Create(ctx, &drivertest.TestModel{Name: "first"})
		must(t, err)
		if _, err := d.Upsert(ctx, &drivertest.TestModel{ID: 500, Name: "imported"}); err != nil {
			t.Fatalf("Upsert with a new ID: %v", err)
		}
		// An upsert with an ID below the sequence's position doesn't move
		// it back.
		must(t, d.Delete(ctx, first[0]))
		if _, err := d.Upsert(ctx, &drivertest.TestModel{ID: first[0].ID, Name: "restored"}); err != nil {
			t.Fatalf("Upsert with an old ID: %v", err)
		}
		next, err := d.Create(ctx, &drivertest.TestModel{Name: "next"})
		if err != nil {
			t.Fatalf("Create after the upserts collided: %v", err)
		}
		if next[0].ID != 501 {
			t.Errorf("the record created after ID 500 got ID %d, want 501", next[0].ID)
		}
	})
}
