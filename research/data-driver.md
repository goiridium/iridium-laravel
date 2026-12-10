> Research report behind [INTEGRATION-PLAN.md](../INTEGRATION-PLAN.md), 2026-12-09: a Laravel model driver for Iridium. Read-only research
> against go.laravel.com v0.3.0 and Iridium v0.3.0-alpha.5. Where this report and the plan differ, the plan is right
> (its §13 lists where).

# Laravel model driver for Iridium: findings

**Path shorthand:**
- **IR** = `$GOMODCACHE/github.com/goiridium/iridium@v0.3.0-alpha.5`
- **LV** = `$GOMODCACHE/go.laravel.com@v0.3.0`
- **PL** = `iridium-laravel`

**Version check:** every IR file cited here is byte-identical in `goiridium/iridium`, whose HEAD is tagged v0.3.0-alpha.5. Nothing I rely on differs between the two [source: cmp, git describe].

**Tagging:** citations given as file:line are [source] unless marked otherwise.

**Bottom line:** a native `laraveldriver` can live in the plugin with no change to Iridium core. Every Iridium HTTP path hands drivers the request's context, and Laravel scopes that context before routing, in Bare and Web alike. Three things are hard:
1. **Unknown names panic.** Laravel panics on an unknown column or relation, so the driver must check every name first.
2. **Upsert.** `model.Upsert` returns no IDs, runs no hooks and ignores any scope.
3. **Saving owned relations.** Laravel's writers are generic in the related type R, so the app has to register R.

GORM can become opt-in. The `user.IUser` lookups need either a connection the plugin captures, or a small optional context interface in core.

## 1. Method by method

**Driver type:** `type Driver[T any] struct{…}` with `func New[T any]() *Driver[T]`. A pointer is comparable, which the record memo requires (IR/core/driver/record_memo.go:58). Laravel builders are copy-on-write (LV/model/query.go:85-90; LV/db/query.go:201), so one base builder can be shared safely.

| Need | Laravel calls | Verdict |
|---|---|---|
| Default exact filter | Map the field to its column (§3). Convert `Values` the way gormdriver's `filterValues` does, then `WhereIn(col, vals)`. Refuse unknown, time and relation fields with an error before touching the builder, because `field()` panics (LV/model/model.go:452-458). | feasible |
| `WithFilter` | Apply the callback through `Scope`, which wraps its conditions in parentheses (model/query.go:510-518). | feasible |
| Search: case-insensitive LIKE over several columns | A `WhereGroup` of `OrWhereRaw(sql, "%"+esc(v)+"%", "\\")`, with `sql` per dialect: Postgres `CAST(col AS TEXT) ILIKE ? ESCAPE ?`, MySQL `lower(col) like lower(?) escape ?`, SQLite `col like ? escape ?`, quoted with `Dialect.Quote`. This copies Laravel's own search package (LV/search/query.go:491-560). `WhereLike` won't do: it has no ESCAPE on SQLite or MySQL (LV/db/query.go:887-915), so `%` and `_` can't match literally. | workaround |
| Sort | `OrderByDirection(col, db.Asc/db.Desc)` (model/clauses.go:178; db/query.go:1222-1229), plus a key tie-breaker in the last sort's direction, as gormdriver does (driver.go:913-937). | feasible |
| Offset/limit and total | `Count(ctx) (int, error)`, then `Offset`/`Limit`/`Get`. `Paginate` doesn't fit: it takes page numbers (model/paginate.go:15), and Iridium sends arbitrary windows (IR/core/context/ctxdriver/column.go:35-50). | feasible |
| FindByID | `With(rels…).Find(ctx, id)`. String keys are parsed, and bad text gives `*db.NotFoundError` (query.go:604-610; route.go:99-107). Wrap that with `driver.ErrNotFound`. | feasible |
| FindByIDs / LookupDriver | Parse each id with `core.SetIDOf` and drop failures. Then `WhereIn(key, keys).Get`, and reorder and dedupe in Go. `LookupDriver()` returns d (IR/core/driver/interfaces.go:39-56). | feasible |
| Create | `db.Transaction` around `model.Create(ctx, m)` for each item (LV/model/write.go:48-70). Hooks and events run. | feasible |
| Update (all columns vs some) | In one transaction: (1) look the record up in scope with `LockForUpdate().Find`, giving ErrNotFound if it's absent; (2) call `model.Update(ctx, &stored, values)` with every column of the item except the key and created_at; Laravel writes only the columns that changed (write.go:313-327); (3) save owned relations; (4) reload with `With`. | feasible. The driver must enforce the scope itself, because Save, Update and Delete write by key alone (write.go:272-299, 431-457). |
| Upsert | `model.Upsert` gives no IDs, runs no hooks and ignores any scope (write.go:680-711; [docs] models.md 896-913). Instead, per item: zero key → Create. Key in scope → the Update path. Key exists only outside the scope → ErrNotFound. Otherwise → Create with the explicit key; `create` keeps a non-zero ID (write.go:248-263). | workaround |
| Delete and bulk delete | Reject zero keys and empty input, as gormdriver does (driver.go:772-809). Then in a transaction: scoped `WhereIn(keys).LockForUpdate().Get`, and `model.Delete` on each row, so hooks, events and search sync run. Skip missing and out-of-scope rows silently, as gormdriver does. | feasible. One statement per row; bulk selections are already capped (IR action_resolvers.go:279-281). |
| Load relations | `With(snake_case paths)`, after checking that each segment is a `model`-tagged field. `With` panics otherwise (model/load.go:56-64). | feasible |
| Save owned relations (`driver.WithRelations`) | Many-to-many: `model.Sync[T, any](ctx, &m, rel, keys)` should work, because keys are compared with `keyString` (attach.go:120, 210-249; relation.go:680-700) [inferred]. Editing a belongs_to row, or has_one/has_many rows, needs `model.Update[R]`, `model.Delete[R]` and `model.CreateRelated[T,R]` (write.go:103). Laravel exports only reflection-based reads (reflected.go:16-81). | blocked without R. Workaround: register R with `Saves[R]`. |
| Transactions | `db.Transaction(ctx, fn)`. A nested call becomes a savepoint (db/tx.go:46). | feasible |
| `CheckFilter` | Reflection only; no database needed. | feasible |

**Proposed API (plugin, new package `laraveldriver`):**
```go
func New[T any]() *Driver[T]
func (d *Driver[T]) On(conn *db.DB) *Driver[T]
func (d *Driver[T]) WithQuery(scope func(*model.Builder[T]) *model.Builder[T]) *Driver[T]
func (d *Driver[T]) WithQueryContext(scope func(context.Context, *model.Builder[T]) *model.Builder[T]) *Driver[T]
func (d *Driver[T]) WithFilter(name string, fn func(*model.Builder[T], driver.Filter) *model.Builder[T]) *Driver[T]
func (d *Driver[T]) WithSearch(fn func(*model.Builder[T], driver.Search) *model.Builder[T]) *Driver[T]
func (d *Driver[T]) WithSort(name string, fn func(*model.Builder[T], driver.Sort) *model.Builder[T]) *Driver[T]
func (d *Driver[T]) Saves[R any](relation string) *Driver[T] // Go 1.27 generic method, as LV relation.go:783 uses
func (d *Driver[T]) WithAfterSave(fn func(*T)) *Driver[T]
```

**Effort:** query and CRUD M; relation saving M; tests M; L overall.

**Risks:**
- Any name the driver forgets to check becomes a 500. Turning a panic into an error at each method's entry is a cheap safety net.
- On Postgres, an Upsert that inserts an explicit ID doesn't advance the sequence. gormdriver's ON CONFLICT path has the same problem [inferred].
- Laravel is pre-1.0 (v0.3.0), so its API may change.

## 2. Context

**Drivers already get the request's context** on every HTTP path:
- table queries: table_resolvers.go:185 and 197;
- form submit: form_submit.go:382, 450 and 452;
- actions: action_resolvers.go:288 and 301;
- inline select column: select_column_resolvable.go:186;
- `GetModelFromRequest`: driver/helpers.go:48.

Iridium never replaces that context: outside tests there is no `WithContext(context.Background())` anywhere (grep).

**Laravel scopes every request before routing:**
1. `Kernel.ServeHTTP` calls `k.request` (LV/web/kernel.go:133), which runs `setContext(hr, k.Scope(r))` (kernel.go:346-350).
2. `Scope` is `app.requestContext` (laravel.go:613): `db.TrackWrites` plus `scope.With(requestScope)` (scope.go:46-58).
3. `Router.Handle` wraps the handler in `web.WrapHandler` (routing/router.go:152-160), which streams `handler.ServeHTTP(w, r.Request)` with that same request (web/standard.go:17-24).

Bare and Web differ only in middleware, so both get the scope. `db.From(r.Context())` and `model.Query[T]().Get(r.Context())` therefore work inside Iridium handlers.

One side effect [inferred]: Iridium runs as the response stream, after Laravel's middleware has returned. A middleware's "after" logic, such as a transaction, would not cover Iridium's writes.

**Gaps:**
- `FormSubmit.requestContext()` falls back to `context.Background()` when there is no request (form_submit.go:485-490).
- drivertest uses `context.Background()` throughout (drivertest/helpers.go:156).
- Laravel panics on such a context (db/context.go:29-43), and so does `stampTime`, which calls `db.From` (model.go:552-554).

**Rules for the driver (plugin):**
- When `On(conn)` is set, bind with `ctx = conn.Within(ctx).Context(ctx)` (db/context.go:68-89).
- Never use `Builder.On`: it replaces a transaction carried in ctx (model/query.go:66-83). On SQLite the query then waits on its own transaction's write lock.
- When ctx carries no app and no connection, return an error. `scope.Find` is internal, so the probe has to recover from `db.From`'s panic.
- Upstream (flag only): a `db.From` that doesn't panic.

**Core change:** none needed.

## 3. Field to column

**Exported Laravel helpers:**
- `db.Fields(t reflect.Type) []db.Field`, with `Field{Column string; Index []int}`. It skips `db:"-"` and `model`-tagged fields, flattens anonymous embeds, and prefixes `db:",embed"` columns (db/scan.go:17-22, 41-133).
- `db.ColumnName(name string) string`: snake_case (scan.go:135-137).
- `db.TableName(name string) string`: plural snake_case (schema_blueprint.go:1190-1193). A `TableName() string` method overrides it (model.go:232-234).
- `model.KeyField(t reflect.Type) (reflect.StructField, error)` (reflected.go:16).

**Building the map:** build a Go path → column map once per T by walking `Index`. Skip the names of anonymous fields, so promoted fields keep their short names. Accept raw column names too, as gormdriver does. Each relation segment's name is `db.ColumnName(fieldName)` (relation.go:18, 151), so `Customer.Country` becomes `With("customer.country")`.

**Relationship kinds per Iridium feature:**
- **Select of a related record:** a plain foreign-key field ([docs] IR/AGENTS.md:442), so no relation is needed. Showing `Book.Title` needs `Book *Book \`model:"belongs_to"\``.
- **Relation columns** ([docs] AGENTS.md:384-386): belongs_to, has_one and has_one_through, each a single `*Struct`. Iridium's paths follow pointers (core/field/fieldutil/model_path.go:139-147). morph_to holds an interface, which Iridium can't walk [inferred].
- **Repeaters:** has_many (`[]Line`), saved through `Saves[Line]`.

**Model constraints:**
- A field named `ID` is required (model.go:265-267).
- belongs_to and has_one must be `*Struct`; has_many and belongs_to_many must be `[]Struct` (relation.go:271-297).
- Any struct or slice field without a `model` tag is treated as a column (scan.go:84-87). GORM-tagged relations, such as drivertest's `User TestUser`, therefore need retagging.

## 4. Model behaviour

**What `model.Create`, `Update` and `Delete` run** ([docs] models.md 1208-1366):
- Hooks: `Creating(ctx) error`, `Updating(ctx, db.Values) error` (the receiver still holds the old row) and `Deleting(ctx) error` (hooks.go:25, 47, 54).
- Events after commit: `Created`, `Updated` (with `Changes`) and `Deleted`.
- UTC timestamps truncated to the database's precision (model.go:552-554), and UUID/ULID keys.
- `db.JSON[T]` columns and Valuer/Scanner types.
- Search-index sync ([docs] search.md "Keeping the index in sync").

`model.Upsert`, `InsertMany`, and `Update`/`Delete` on a query skip hooks and events, so the driver must avoid them.

**What Iridium forms run into:**
- `db:",default"` leaves zero values out of inserts ([docs] models.md 204-221). A switch left off on create gets the database default, not false. Use a pointer field.
- `model.Unique` is a validation rule (rule.go:43), and Iridium forms never run it. The driver can turn `db.IsUniqueViolation` (db.go:894) into a readable error instead.
- With only a bound connection, events reach no listener (write.go:898-904), so the conformance tests see no index sync.

**Lost compared with GORM:**
- No soft deletes. `SoftDeletes()` only adds the column (schema_blueprint.go:419-421), and Laravel has no global scopes (grep).
- Associations are no longer saved automatically; only relations registered with `Saves[R]` are.
- No after-hooks; use events and listeners instead.
- `serializer:json` becomes `db.JSON[T]` or a Valuer type. The `FormKeyValue` advice in AGENTS.md:436 is GORM-only.
- `WithAfterSave` has to be re-implemented.

**Gain:** Laravel listeners fire on admin edits. A plugin listener calling `sse.GlobalBroker.UpdateByFEID` could also refresh `Live()` tables (S).

## 5. Scoping

Laravel has no global scopes. What it offers:
- local scopes, `func(*model.Builder[T]) *model.Builder[T]`, applied with `.Scope` ([docs] models.md 526-567);
- a `scope=` option on relation tags (relation.go:100-112);
- `SearchIndexed`, which applies to search only.

So `WithQuery` takes Laravel's own scope type, and apps reuse their scopes as they are:

```go
laraveldriver.New[models.Post]().WithQuery(models.Published)
laraveldriver.New[models.Order]().WithQueryContext(
    func(ctx context.Context, q *model.Builder[models.Order]) *model.Builder[models.Order] {
        return q.WhereEq("team_id", teamOf(ctx))
    })
```

`WithQueryContext` scopes per user while the driver stays static, so the filter check at route registration still runs (IR/core/table/table.go:37-50). `DriverFn` still works too. The scope covers reads and the lookups behind Update, Upsert and Delete. Create can't be scoped, the same as in gormdriver. Lands in the plugin; S on top of section 1.

## 6. Search engines

`search.Query[T]` fits only as an opt-in `WithSearchEngine()` (M, plugin):
- **Paging:** it has `Limit` and page-number `Paginate`, but no `Offset` (search/query.go:170, 281). Iridium sends arbitrary windows.
- **Filters:** only on fields tagged `search:"filterable"`. The only row scope is the model-wide `SearchIndexed` ([docs] search.md "Choosing which rows are searchable"). Per-request scopes and `WithFilter` builders can't be pushed down.
- **Fields:** it searches fields tagged `search:"text"`, not the table's `Searchable()` columns.
- **Context:** it panics without the app scope (search/search.go:274-281), so it can't run under drivertest.

A workable shape:
1. Get the matching keys with `Keys(ctx)`. Without a Limit, indexed engines return the first 1,000 (query.go:203-208).
2. Add `WhereIn(key, keys)` and apply the scope and filters in SQL.
3. Keep relevance order only when no sort is chosen.

The total is then capped at the number of keys. On the `database` engine this is the same as the driver's own LIKE search. The gain is typo tolerance and scale on Meilisearch, Typesense or Turbopuffer.

## 7. Conformance

**Factory:**
```go
func factory(t *testing.T) driver.IDriver[drivertest.TestModel] {
    conn, _ := db.Open(db.Config{URL: "sqlite:" + filepath.Join(t.TempDir(), "t.sqlite")}, sqlite.Driver)
    _ = conn.Schema().Create(context.Background(), "test_models", func(b *db.Blueprint) {
        b.ID() // + name, status, score, country_code, active, nullable nickname/archived_at, created_at
    })
    return laraveldriver.New[drivertest.TestModel]().On(conn)
}
```

**Fixture notes:**
- Signatures: `db.Open(cfg db.Config, drivers ...db.Driver) (*db.DB, error)` (db.go:327) and `(*DB).Schema().Create(ctx, table, func(*db.Blueprint)) error` (schema.go:29-35).
- On SQLite, `b.ID()` produces `primary key autoincrement` (schema_grammar.go:433), which the no-ID-reuse test needs (suite.go:972-991).
- Use a database file, not `sqlite::memory:`. The in-memory pool has one connection (db/sqlite/sqlite.go:79-87), so a stray query outside the transaction would hang forever under a Background context.
- **Scoped factory:** two drivers on one connection, one with `WithQuery(… WhereEq("status", drivertest.ScopeStatus))`.
- **Suites:** `RunBehaviouralSuite` (suite.go:24) and `RunScopedSuite` (delete_suite.go:24). Both use only `TestModel`. The relation test models are GORM-shaped and only gormdriver's tests use them, so the plugin needs relation tests of its own.

**Expected conflicts:**
- `context.Background()` everywhere, so the driver needs `On`.
- Literal `%`, `_` and `!`, and search on a number column (query_suite.go:145-182), all need the raw LIKE with ESCAPE.
- Refused filters must return an error, not panic (query_suite.go:120-139).
- Upsert IDs and scope (suite.go:234-302; scope_suite.go).
- FindByIDs order and de-duplication.
- MySQL's case-insensitive collations would break "ACTIVE matches nothing" (query_suite.go:67-96), though the suite only runs on SQLite.

**Risk:** drivertest describes itself as "not part of the public API" (drivertest/helpers.go:3).

## 8. The GORM path

Today the plugin opens GORM eagerly in `Register` and calls `gormdriver.SetGlobalDB` (PL/plugin.go:144-146, 208-224).

**Recommendations:**
- **Make GORM opt-in** (S, plugin): a `WithGORM()` option, or implied when `GORMDialector` is called. Opening it lazily doesn't work while panels call `gormdriver.New` at build time, because `New` panics without a database (IR gormdriver/registry.go:43-51).
- **If GORM stays, match Laravel's SQLite settings** (S, plugin). Laravel adds `_txlock=immediate`, `_timezone=UTC`, `_dqs=0` and WAL (LV/db/sqlite/sqlite.go:48-67). The plugin's DSN sets only busy_timeout, foreign_keys and `_time_format` (plugin.go:236). One pool with deferred transactions and one with immediate ones risks SQLITE_BUSY when a deferred one upgrades its lock [inferred].
- **Demo comment mismatch:** PL/demo/models/user_iridium.go:8-9 says GORM opens "on Laravel's pool". plugin.go:208-210 says it opens a pool of its own.

**`user.IUser` without GORM.** Its lookups take no context: `GetByID(id uint) (IUser, error)` and `GetByIdentifier(identifier string) (IUser, error)` (IR/core/auth/user/user.go:5-11). Every caller does have a request:
- `SessionUser`, called from ctxbase/context.go:75, session/session.go:33 and network/middleware/require_authentication.go:86;
- `checkCredentials` at ctxbase/cookie.go:128, which can reach the request through `c.Request`.

Two options:
- **A (plugin, S).** Wrap the mounted mux so the first request captures `db.From(r.Context())`. That happens before Iridium runs, so before any lookup. Expose `func (p *Plugin) Context(ctx context.Context) context.Context`. The catch: no app scope, so no events and no sticky reads.
  - **Variant:** the app's `Options.Services` builder receives `*laravel.App` after the database opens (laravel.go:669-672, 749). It could hand the plugin `app.Context(context.Background())` (laravel.go:714-721), which carries the full app scope.
- **B (core, S, framework-neutral; recommended).** An optional interface, checked by type assertion:
  ```go
  type ContextLookup interface {
      GetByIDContext(ctx context.Context, id uint) (IUser, error)
      GetByIdentifierContext(ctx context.Context, identifier string) (IUser, error)
  }
  func SessionUserContext(ctx context.Context, values map[any]any, now time.Time) (IUser, error)
  ```
  `SessionUser` keeps its signature and calls the new function with `context.Background()`. The four call sites pass the request's context. `PasswordHashUpdater` (user.go:38-40) and `PersistedStore` (core/notification/persisted.go:82-93) also take no context and would need the same treatment later.

## Open questions for the owner

1. Is registering related types (`Saves[R]`) acceptable, or should we ask upstream for an exported reflection-based write API?
2. Should Update write only changed columns with `model.Update` (recommended: exact `Updated.Changes`, search sync), or every column with `model.Save`, as gormdriver does?
3. When Upsert inserts an explicit ID on Postgres, should the driver advance the sequence (setval), or refuse?
4. Bulk delete: one `model.Delete` per row by default (hooks and events), with an opt-in fast delete by query?
5. Support filters on relation fields through the non-generic `WhereRelation(rel, col, "=", v)` (relation.go:834), or keep gormdriver's refusal?
6. How should Iridium forms edit many-to-many relations? AGENTS.md doesn't say what lands in a `[]Tag` field.
7. Is option B for `user.IUser` acceptable in Iridium core, or should the plugin rely on capturing the connection?
8. Should GORM default to off in the next plugin release? That breaks the current demo.
9. Is a search-engine mode for tables wanted at all?
