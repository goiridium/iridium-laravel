package laraveldriver_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/goiridium/iridium/core/driver"
	"github.com/goiridium/iridium/core/driver/drivertest"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/model"

	"github.com/goiridium/iridium-laravel/laraveldriver"
)

// openSQLite opens a database of its own for one test: a file, since an
// in-memory SQLite pool has one connection, and a query outside a test's
// transaction would wait on it forever.
func openSQLite(t *testing.T) *db.DB {
	t.Helper()
	conn, err := db.Open(db.Config{URL: "sqlite:" + filepath.Join(t.TempDir(), "test.sqlite")}, sqlite.Driver)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// createTable creates a table with Laravel's schema builder.
func createTable(t *testing.T, conn *db.DB, table string, define func(*db.Blueprint)) {
	t.Helper()
	if err := conn.Schema().Create(context.Background(), table, define); err != nil {
		t.Fatalf("creating %s: %v", table, err)
	}
}

// testModels creates drivertest.TestModel's table.
func testModels(t *testing.T, conn *db.DB) {
	createTable(t, conn, "test_models", func(b *db.Blueprint) {
		b.ID()
		b.String("name")
		b.String("status")
		b.Integer("score")
		b.String("country_code")
		b.Boolean("active")
		b.String("nickname").Nullable()
		b.Timestamp("archived_at").Nullable()
		b.Timestamp("created_at").Nullable()
	})
}

func inScope(q *model.Builder[drivertest.TestModel]) *model.Builder[drivertest.TestModel] {
	return q.WhereEq("status", drivertest.ScopeStatus)
}

// TestBehaviouralSuite holds the driver to Iridium's driver contract, the
// one its built-in drivers pass.
func TestBehaviouralSuite(t *testing.T) {
	drivertest.RunBehaviouralSuite(t, func(t *testing.T) driver.IDriver[drivertest.TestModel] {
		conn := openSQLite(t)
		testModels(t, conn)
		return laraveldriver.New[drivertest.TestModel]().On(conn)
	})
}

// TestScopedSuite holds a driver with a scope (WithQuery) to it: its reads,
// writes and deletes stay within the scope.
func TestScopedSuite(t *testing.T) {
	drivertest.RunScopedSuite(t, func(t *testing.T) (scoped, all driver.IDriver[drivertest.TestModel]) {
		conn := openSQLite(t)
		testModels(t, conn)
		return laraveldriver.New[drivertest.TestModel]().On(conn).WithQuery(inScope),
			laraveldriver.New[drivertest.TestModel]().On(conn)
	})
}

// TestFastDeleteScopedSuite holds WithFastDelete's one-statement delete to
// the same scope as the default.
func TestFastDeleteScopedSuite(t *testing.T) {
	drivertest.RunScopedSuite(t, func(t *testing.T) (scoped, all driver.IDriver[drivertest.TestModel]) {
		conn := openSQLite(t)
		testModels(t, conn)
		return laraveldriver.New[drivertest.TestModel]().On(conn).WithQuery(inScope).WithFastDelete(),
			laraveldriver.New[drivertest.TestModel]().On(conn)
	})
}
