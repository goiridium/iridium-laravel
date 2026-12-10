> Research report behind [INTEGRATION-PLAN.md](../INTEGRATION-PLAN.md), 2026-12-09: runtime services and tooling: events, processes, jobs, notifications, logging, CLI, settings, migrations, testing, lifecycle. Read-only research
> against go.laravel.com v0.3.0 and Iridium v0.3.0-alpha.5. Where this report and the plan differ, the plan is right
> (its §13 lists where).

# Iridium inside Laravel: runtime services and tooling (§1–§11)

**Path shorthand:**
- `L/` = $GOMODCACHE/go.laravel.com@v0.3.0
- `I/` = $GOMODCACHE/github.com/goiridium/iridium@v0.3.0-alpha.5
- `P/` = iridium-laravel
- `D/` = P/demo


**Source check:** goiridium/iridium is at tag v0.3.0-alpha.5. Its tree is clean, with no later commits. Every Iridium file cited below is byte-identical between the two trees (`diff -q`), so nothing I rely on differs [source].

**Headlines**
1. **Slow shutdowns.** Laravel has no public "server stopping" signal. An open admin tab holds every shutdown, and every air rebuild, for 20 s (§11).
2. **Workers can't reach browsers.** `queue:work` is a separate process, so broker sends from jobs, workflows and queued listeners reach no browser. One small relay hook in core fixes this and covers several instances too (§2).
3. **Opt-in live updates.** Any `Updated[T]` listener makes every `Save` of T take a transaction and a row lock, so live updates must be opt-in per model (§1).
4. **Tests can't see the test database.** Under `RefreshDatabase`, Iridium's own GORM pool can't see it (§9).
5. **Env mapping is wrong.** `APP_ENV=testing` and `staging` run Iridium as production (§7).

## 1. Model and domain events → live updates
**What Laravel offers**
- **Model events** [source]:
  - `model.Created[T]{Model T}`, `model.Updated[T]{Model T; Changes []Change}` and `model.Deleted[T]{Model T}` (L/model/events.go:13-57).
  - Create, Save and Delete dispatch them (L/model/write.go:55, 405, 442).
- **Listeners** [source]:
  - `func Listen[E any](handle func(ctx context.Context, event E) error) Listener` (L/listen.go:42).
  - Inside a transaction, listeners wait for the commit (L/event/event.go:194-237).
  - An interface-typed listener receives every event that implements the interface (event.go:95-104; L/docs/events.md 97-118).
- **Ordering** [source]:
  - Package listeners run before the app's (L/package.go:212).
  - The first error stops the rest (event.go:257-272).
  - A package can't set `ContinueOnError`, because `Listener`'s method is unexported (L/listen.go:20-22).
- **Cost** [source]:
  - `Save` runs `db.Transaction` plus `LockForUpdate().First` whenever `HasListeners(ctx, Updated[T]{})` is true (L/model/write.go:287-297).
  - Laravel's own catch-all listener (search sync) avoids this with `internal/hooks.OnlyEvents`, which packages can't import (L/search/sync.go:46-83).

**What Iridium offers**
- Broker methods: `UpdateByFEID(feID string)`, `UpdateByFEIDPrefix(prefix string)`, `RecordChanged(feID, recordID string, opts ...RecordAdvisory)`, `RecordDeleted(feID, recordID string, opts ...RecordAdvisory)` and `ForPanel(panelPath string) *Broker` (I/network/sse/sse.go:181-648) [source].
- Pages opt in with `Table(d).ID("x").Live()` and `Form(d).IDPrefix("x").WarnOnRecordChange()` (I/AGENTS.md, "Live updates from background code") [docs].

**Design (plugin)**
```go
func Live[T any](feids ...string) []laravel.Listener                        // Created/Updated/Deleted → UpdateByFEID(Prefix)
func Track[T any](recordFEID string, key func(T) string) []laravel.Listener // → RecordChanged/RecordDeleted
type Refresher interface{ IridiumRefresh() []string }                       // domain events, caught by one interface listener
func Refresh(ctx context.Context, feids ...string) error                    // raw writes; uses db.AfterCommit (L/db/tx.go:426)
```
- **Panel scope.** Send through `ForPanel`; otherwise every panel's users receive the event (sse.go:176-180) [source].
- **Errors.** Listeners return nil and report failures with `laravel.Report(ctx, err)` (L/report.go:22), so the app's own listeners still run [inferred].
- **Cost of `Live[T]`.** It brings the lock above to every `Save` of T. Hot models should use `Refresh` instead. An upstream `Saved[T]` event without the before-image would remove the cost [inferred].
- **Iridium's own writes.** Iridium's GORM writes raise no Laravel events until the Laravel model driver exists [inferred].

**Lands:** plugin; workers need §2. **Priority:** must. **Effort:** S.

## 2. Several processes and instances
**Today**
- The broker lives inside one process: `var GlobalBroker *Broker`, created when the first panel registers (I/network/sse/sse.go:129; I/core/panel/panel_resolvable.go:634-650) [source].
- Even a single server runs a separate `queue:work` (L/docs/queues.md 60-66; `dev:queue` in D/package.json) [docs/source].

**Laravel's transports**
- **Reverb** [docs]:
  - Broadcast events declare `BroadcastOn() []broadcast.Channel`, and browsers need Echo/pusher-js (L/docs/broadcasting.md).
  - Local `reverb:start` "does not scale across multiple servers" (L/docs/websockets.md 236-240).
  - Iridium's browser side is htmx over EventSource, so Reverb would mean JS in core plus a second channel-auth path. I reject it as Iridium's transport [inferred].
- **Redis pub/sub** [source/docs]:
  - `redis.From(ctx) Client` is a go-redis `UniversalClient`, with `Publish` and `Subscribe` (L/redis/redis.go:50, 223).
  - Messages sent during a reconnect are lost (L/docs/redis.md 278-331).

**Core change (S, framework-neutral)**

Every send funnels into the unexported `send` (sse.go:717-757) [source], so the hook goes there:
```go
type Envelope struct{ Content, Key string; UserID uint; SessionID *string; Panel string }
func (b *Broker) Relay(fn func(Envelope)) // called for every local send
func (b *Broker) Deliver(e Envelope)      // a message from another process; never relayed again
func (b *Broker) Resync()                 // reuses "iridium-resync" (I/network/sse/queue.go:13-20)
```
The relay must sit behind a pointer, because `ForPanel` copies the struct (sse.go:181-188) [source].

**Plugin (M)**
- **`RelayRedis(connection string)`:**
  - Publishes each envelope with a per-process origin ID.
  - Only processes that serve streams subscribe (§11). They skip their own origin and call `Resync` after a reconnect.
- **`RelayDatabase()`:** an outbox table (§8), polled about once a second by a server-only tick (`Tick.When`, L/ticks.go:92-119).
- **No sticky sessions needed.** Each instance serves its own streams [inferred].

**Priority:** should; it becomes a must once §3 and §4 ship.

## 3. Jobs, workflows and tasks from bulk actions
**What Laravel offers** [source]
- **Queue:** `queue.Dispatch(ctx context.Context, job any) (JobID, error)` and `queue.NewBatch(jobs ...any) *PendingBatch` (L/queue/context.go:36, 81).
- **Batches:**
  - `Then/Catch/Finally(callbacks ...any)`, `Dispatch(ctx) (BatchID, error)` and `(*Batch).Progress() int` (L/queue/batch.go:51-185).
  - `queue.FindBatch(ctx, id BatchID) (*Batch, bool, error)` (context.go:219).
- **Job middleware:**
  - `type Middleware func(ctx context.Context, next func(ctx context.Context) error) error`, attached through `Middleware() []queue.Middleware` (L/queue/job.go:180-189).
  - `queue.AttemptOf(ctx).Batch() BatchID` (L/queue/attempt.go:125-152).
- **Workflows:**
  - `workflow.Attribute(name, value string) *PendingStart` → `(*PendingStart).Start(ctx, workflow any) (RunID, error)` (L/workflow/start.go:54, 153).
  - `workflow.Find(ctx, id RunID) (RunInfo, bool, error)` (start.go:407), where `RunInfo.Attributes` is a `map[string]string` (info.go:35).
  - Events: `RunCompleted`, `RunFailed` and `RunCancelled` (L/workflow/events.go:5-32).
- **Other:** `laravel.Background(ctx, work func(ctx context.Context) error)` (L/background.go:39); package registration through `app.Jobs` (L/package.go:280) and `app.Workflows` (L/workflows.go:24).

**What Iridium offers** [source]
- `tableactions.NewBulkAction[T](name string)` (I/core/table/tableactions/table_actions.go:33), then `.Callback(fn func(ctx *ctxtable.TableBulkAction[T]) error)` (I/core/action/actions/action_resolvable.go:117).
- The context offers `GetModels() []T` and `RefreshTable()` (I/core/context/ctxtable/table_bulk_action.go:15-27) and `GetRequest() *http.Request` (I/core/context/ctxbase/context.go:33).
- Iridium has no progress component.

**Bridge**
- The kernel sets Laravel's scope on the raw request in every route group (L/web/kernel.go:292-352). That is why `auth.ID` worked in the spike (P/README.md:67).
- So `queue.Dispatch`, `workflow.Start` and `laravel.Background` work from `ctx.GetRequest().Context()` [inferred].

**Design (plugin)**
```go
type Done struct{ UserID uint; Title string; Refresh []string }
func DispatchBatch(ctx context.Context, name string, jobs []any, done Done) (queue.BatchID, error)
func StartWorkflow(ctx context.Context, wf any, done Done) (workflow.RunID, error)
func Progress(feids ...string) queue.Middleware
```
- **`DispatchBatch`** attaches the plugin's `Then`/`Catch` callback types, registered with `app.Jobs`. They notify `done.UserID` (§4) and refresh the FEIDs.
- **`StartWorkflow`** stores `Done` as workflow attributes. Plugin listeners on the `Run*` events read them back with `workflow.Find`.
- **`Progress`** refreshes a live "tasks" table after each job.
- **Payloads and feedback.** Jobs carry IDs, not models. The action shows a "Queued N" toast in the request.

**Lands:** plugin; needs §2 and §4. **Priority:** should. **Effort:** M.

## 4. Notifications
**What Laravel offers**
- Mail, SMS, Slack and package channels. There is no database channel or table (L/docs/notifications.md 18-25) [docs].
- A package channel is `func NewChannel[N any, R comparable, M any](name string, route func(notifiable N) R, send func(ctx context.Context, route R, message M) error) Channel` (L/notification/channel.go:57) [source].
- Queued deliveries JSON-encode the route and message, and the worker finds the channel by name (channel.go:36-100) [source].
- Registration: `app.NotificationChannels(...)` (L/package.go:343) [source].

**What Iridium offers** [source]

`PersistedCentre` (I/core/notification/persisted.go:97-108):
```go
Persist(value *Notification, recipient user.IUser) error
PersistAll(value *Notification, recipients ...user.IUser) error
List(userID uint, limit int) ([]PersistedModel, error)
Count(userID uint) (int64, error)
UnreadCount(userID uint) (int64, error)
MarkRead(userID uint, id string) error
MarkAllRead(userID uint) error
Delete(userID uint, id string) error
DeleteAll(userID uint) error
Get(userID uint, id string) (PersistedModel, error)
```
- **Constructor:** `NewPersistedCentre[T PersistedModel](store PersistedStore[T], factory func() T) PersistedCentre` (:118). The store takes no ctx (:82-93).
- **Globals:** `SetPersistedCentre` (:280) and `(*Notification).Persist(recipients ...user.IUser) error` (:297).
- **Toasts:** `(*Notification).SendTo(recipients ...user.IUser)` (I/core/notification/notification.go:62).
- **Behaviour:**
  - The centre reads only `GetID()` from recipients (persisted.go:127-145).
  - `NewApp` drops a centre installed by the previous app (I/core/iridium/app.go:38-43).

**Design**

Keep Iridium's centre as the inbox, since Laravel has nothing to back one. Add a Laravel channel that feeds it:
```go
type Message struct{ Title, Description, Type string; Toast, Inbox bool }
func NotificationChannel() notification.Channel // NewChannel("iridium", user.IUser.GetID, send)
```
- **Routing.** Any notifiable that implements `user.IUser` routes by its ID.
- **Sending.** `send` loads the user with `user.UserFactory().GetByID(id)` (I/core/auth/user/user_resolver.go:5-20), then calls `Persist` and/or `SendTo`.
- **Processes.** Deliveries run in workers, so the plugin must set the centre in every process, and toasts need §2 [inferred].
- **Table.** It comes from a migration (§8).

**Lands:** plugin. **Priority:** should. **Effort:** S–M.

## 5. Logging, errors and tracing
**What Laravel offers** [source]
- **Logger.** `laravel.Run` installs the default slog logger (L/docs/lifecycle.md 36-52).
- **Levels.**
  - `LOG_LEVEL="info,sms=debug"` fills `Log.Level slog.Level` and `Log.Levels map[string]slog.Level`, keyed by package prefix (L/config/log.go:13-20, 67).
  - Laravel matches those prefixes against `record.PC` (L/log.go ~490-500).
- **Errors.** `web.RequestID(ctx)` (L/web/kernel.go:393); `laravel.Report(ctx, err)`; `web.PanicError{Value any; Stack []byte}` (L/web/error.go:218-226).
- **Tracing.**
  - The server span covers Iridium's raw routes, but it is renamed to the route pattern, so every page shows as `GET /admin/{path...}` (L/web/tracing.go:34-48).
  - Child spans: `tracing.Start(ctx context.Context, name string, args ...any) (context.Context, Span)` (L/tracing/tracing.go:45-56).

**What Iridium offers**
- `ILogger{Debug, Info, Warn, Error(msg string, args ...any)}` is printf-style with no ctx. It is set with `logger.SetLogger(l ILogger)`, and `SetLevel` filters before the logger is called (I/core/logger/logging.go:15-105; I/MIGRATING.md, "Boot, config, logging and CLI") [source/docs].
- **Panics.** `middleware.Recovery` logs panics and has no hook (I/network/middleware/panic_catch.go:14-36), so Laravel's recover never sees them (L/web/web.go:76-80) [source].
- **Stray logging.** `sse.send` logs through `log.Printf` (sse.go:727) [source].

**Design**
- **Plugin slog adapter (must, S).**
  - Format with `fmt.Sprintf(msg, args...)`, and take the PC from `runtime.Callers` past Iridium's logger frames, so `github.com/goiridium/iridium=debug` works.
  - Derive Iridium's level from `Log.Level` and `Log.Levels`.
  - Install it before the build. Iridium's dev warning is a `logger.Warn` (I/core/iridium/app.go:69-78), so it becomes a filterable log line instead of noise in every command [source].
- **Core panic hook (should, S).**
  - Add `middleware.OnPanic func(r *http.Request, value any, stack []byte)`, called by `Recovery`. The plugin sets it to `laravel.Report(r.Context(), &web.PanicError{Value: v, Stack: s})`.
  - Also route `sse.send`'s output through `logger`.
- **Plugin tracing (could, S).** Wrap the mux: `_, pattern := mux.Handler(r)`, then `tracing.Start`. Skip SSE.

## 6. CLI and codegen
**What Iridium offers**
- `go tool iridium init|make:resource|make:agents|prune:aliases` (I/AGENTS.md 24-45) [docs].
- `cmd/iridium/cmd` exports only `InitCmd`, `CreateResourceCmd`, `PruneAliasesCmd` and `MakeAgentsCmd`, all `*cobra.Command` [source].
- **`make:resource`** [source]:
  - Usage: `make:resource ModelName [ModelPath] [ResourceName]`, with `--force` and `--dir` (default ./iridium).
  - It writes four files and prints with `fmt.Printf`.
  - It does not register the resource.
  - Each file starts with `//go:generate go run github.com/goiridium/iridium/cmd/alias ...` (I/cmd/iridium/cmd/create-resource.go:36-133, 242).
- `cmd/alias` is `package main`, so it can't be imported [source].
- The demo declares the tool and registers its resource by hand (D/go.mod:74; D/iridium/panels/admin_panel.go) [source].

**What Laravel offers**
- **Commands.** `Command{Name() string; Description() string; Run(ctx context.Context, c *console.Console) error}`, plus optional `Arguments() []Argument` and `Flags(*flag.FlagSet)` (L/command.go:334-363) [source].
- **Built-in makers.** Only `make:migration`, `make:command` and `make:job` exist. `make:job` (L/make_job.go:25-100; L/laravel_test.go:1055-1062) [source]:
  - takes a NAME and writes a snake_case file;
  - adds the job to `jobs.All` by editing the AST;
  - refuses to overwrite a file;
  - prints "Job created at `jobs/x.go`."
- **Naming.** Package commands start with the package name (L/docs/packages.md 480) [docs].

**Options**
1. **Execute `CreateResourceCmd`.** This puts cobra in every binary, and its output style is foreign to Laravel [inferred].
2. **Shell out to `go tool iridium`.** It needs the Go toolchain, which is fine for a dev-only command.
3. **Recommended: share the generator.**
   - **Core (S–M):** export the generator as a library, with cobra wrapping it:
     ```go
     type Resource struct{ Model, ModelPath, Name, Dir string; Force bool }
     func (r Resource) Files() (map[string][]byte, error)
     ```
   - **Plugin command (M):**
     - writes the files the way `make:job` does;
     - inserts `x_resource.New(gormdriver.New[models.X]())` into `PanelItems` by editing the AST;
     - runs `go generate` on the new package. That compiles the alias tool, so wrap it in `buildlock` on this machine.

**Dev loop**
- Air watches only `.go`, go.mod, go.sum and .env, and the demo has no `.templ` files (D/.air.toml) [source].
- Run `go generate` from the command and after model changes, not as an air `pre_cmd`.
- Add `templ` to `include_ext`, with `templ generate`, only once `.templ` files exist.

**Priority:** should. **Effort:** M.

## 7. Settings whose Laravel and Iridium values must agree
| Setting | Laravel | Iridium | Action |
|---|---|---|---|
| Env | `APP_ENV`: local, testing, staging or production; default production (L/config/config.go:156-166, 289) | `ParseEnv` knows dev/development/local, test, and production/prod/"" (I/config/env.go:22-32) | Unknown values stay Prod (P/plugin.go:202), so testing gets login throttling and Secure cookies (I/config/config.go:407-412). Map testing→EnvTest and staging→EnvProduction. Must, S [source] |
| Dev mode | `APP_DEBUG` | `IsDevelopment` | Tie it to APP_ENV only [inferred] |
| Keys | `APP_KEY`, `APP_PREVIOUS_KEYS` | AppKey, AppEncryptionKey | Already derived. Iridium has no previous keys, so rotating APP_KEY signs everyone out [inferred] |
| Cookies | `SESSION_PATH/DOMAIN/SAME_SITE/HTTP_ONLY`; `SECURE_COOKIE` defaults to auto; lifetime 120 min (L/config/config.go:301-313) | `CookiePath/Domain/Secure *bool/SameSite/HTTPOnly`; `SessionMaxAge` 8 h; prefix `ir-` (I/config/config.go:169-190) | Copy path, domain, SameSite and HttpOnly. Leave Secure nil, since Iridium has no "auto". Should, S |
| Proxies | `m.Proxies`: CIDRs or `*`. Laravel strips forwarded headers from untrusted peers and rewrites Host (L/web/proxy.go:70-129) | `TrustedProxies []netip.Prefix`, used only by login throttling (I/core/context/ctxbase/login_throttle.go:69) | Keep the `*laravel.Middleware` from `app.Middleware` and read `Proxies` in the routes callback. Package changes, then the app's, apply to that one value before the router is built (L/laravel.go:471, 506, 1000-1033) [source]. CIDRs map directly; `*` needs a core `ClientAddress func(*http.Request) string` hook (could) |
| Timezone | None; UTC (L/docs/time.md 50-52) | `TimeZone` defaults to `time.Local` | Set UTC. Must, S |
| Storage | Under `BasePath` | `RootFileStoragePath` is "./storage/files", relative to the working directory | Join it to `cfg.App.BasePath`. Should, S |
| Timeouts | No `ReadTimeout`; `ReadHeaderTimeout` 10 s (L/serve.go:77-85) | `ReadTimeout` 30 s, applied only by Iridium's own server (I/core/iridium/iridium.go:101-127) | `Timeout(0)` currently covers every Iridium path (P/plugin.go:163). Lift the timeout only for `GET /admin/ir/sse` (I/network/routes/routes.go:28). Must, S |
| Connections | `SERVER_MAX_CONNECTIONS` (L/config/config.go:186) | `sse.MaxStreams`, `MaxStreamsPerClient` (I/network/sse/limits.go) | SSE streams count against Laravel's cap. Document it |
| Log, locale | `LOG_LEVEL`; no locale setting | `InternalLogLevel`, `AppLocale` | See §5 and §10 |

## 8. Migrations
**What Laravel offers**
- `db.Migration{Name string; Run func(ctx context.Context) error; NoTransaction bool}` (L/db/migrate.go:28-44) and `app.Migrations(migrations ...db.Migration)` (L/package.go:153) [source].
- Convention: a `migrations.All` list with timestamped names. `RefreshDatabase` runs it as well (L/docs/packages.md 429-438) [docs].
- Schema builder: `schema.Create(ctx, name, func(t *schema.Blueprint))` (L/db/schema_blueprint.go) [source].

**What Iridium offers**

One table, for persisted notifications (I/core/notification/persisted.go:44-61):
- Columns [source]:
  - id (36 characters, primary key);
  - user_id, title, description and type (32 characters);
  - created_at, plus read_at (nullable, indexed);
  - actions (JSON).
- Composite index `idx_ir_notifications_user_created` [source].
- No `TableName` method, so GORM names the table `database_notifications` [inferred].
- GORM is used only in `gormdriver` and `gormstore` [source].

**Design**
- `iridiumlaravel/migrations.All` holds `2026_12_09_000000_create_iridium_notifications_table`. The model embeds `Record` and names the table `iridium_notifications`.
- It holds the outbox table too, when `RelayDatabase` is on (§2).
- Register these migrations only when their feature is enabled.

**Lands:** plugin. **Priority:** should. **Effort:** S.

## 9. Testing
**What Laravel offers**
- `laraveltest.New(t testing.TB, options laravel.Options, with ...Option) *Client` (L/laraveltest/laraveltest.go:74) runs in memory, with no socket (L/webtest) [source].
- Its defaults include a sync queue, discarded broadcasts and `APP_ENV=testing` (laraveltest.go:209-227) [source].
- `RefreshDatabase` wraps each test in one transaction that rolls back (L/laraveltest/database.go:24-61) [source]:
  - SQLite gets a fresh in-memory database for each client.
  - Postgres gets a derived database, `laravel_test_N`.
  - Other connections can't see uncommitted writes.
- Client methods: `Command(line string, options ...CommandOption)`, `Tick(name string) error` and `ActingAs[U auth.Authenticatable](user *U)` [source].
- The demo's tests already use RefreshDatabase with `APP_ENV=testing` (D/tests/tests.go) [source].

**What Iridium offers**
- Tests run against the mux with httptest, setting `AppEnv = config.EnvTest` and signing in through a `signedInAs` middleware on `ctxkeys.User` (I/AGENTS.md, "Testing your app") [docs].
- The Playwright template (I/playwright.config.ts; I/test/e2e/fixtures.ts) [source]:
  - builds the server once;
  - gives each worker its own server, port and database;
  - calls `POST /e2e/reset` before each test.

**Blockers**
1. **Iridium's GORM pool sees the wrong database.** The pool (P/plugin.go:211-224) sees an empty in-memory SQLite. On Postgres it would use DATABASE_URL, not the test copy [inferred].
   - **For now:** Iridium tests use a temporary SQLite file plus `Command("migrate")`.
   - **Real fix:** a Laravel model driver on `db.From(ctx)`. `(*db.DB).Pool()` alone only removes the second pool; its queries don't join the test transaction (L/db/db.go:450-455) [source].
2. **`Register` runs twice per client.** It runs through `laravel.Migrations` and again through `New` (L/laravel.go:882-922) [source].
3. **Iridium keeps process globals.** `iridium.App`, `config.Config`, `sse.GlobalBroker`, `auth.Store` and `logger.Log` rule out `t.Parallel` [source].
4. **Sign-in and CSRF.** `ActingAs` signs the client into Laravel, not into Iridium's `ir-session`. That holds until sign-in is shared. Iridium's CSRF check also needs its token.

**Design: plugin package `iridiumtest` (must, M)**
- `New(t, options, with...)` sets up the database file, migrations and env mapping.
- `SignIn(c, u user.IUser)` signs a test client into Iridium.
- `CSRF(c) string` returns Iridium's token.

**Demo e2e (should, M)**
- Copy Iridium's Playwright setup. Each worker runs `demo migrate`, then `demo serve`, on a temporary SQLite and its own `SERVER_PORT`.
- Specs to cover:
  - a table refreshes after `/spike/touch`;
  - a bulk action shows its toast;
  - the inbox count updates.

## 10. Feature flags, cache, i18n, assets and views
**Feature flags (could, S)**
- Laravel (L/feature/feature.go:99; features.go:160-166, 318) [source/docs]:
  - `feature.Define[S Scope, V any](name string, resolve func(ctx context.Context, scope S) (V, error)) *Flag[S, V]`
  - `feature.Active[V any](ctx, flag *Flag[Global, V]) (bool, error)` and `feature.For(scope).Active(ctx, flag)`.
  - Values are memoised per request.
- Iridium's gates return a plain bool [source]:
  - `CanAccess(fn func(ctx *ctxpanel.PanelPage) bool)` (I/core/page/pages/table_page.go:81);
  - `Can(fn func(ctx RoutingContext) bool)` and `HiddenFn(fn func(ctx ButtonContext) bool)` (action_resolvable.go:188, 339).
- Plugin helper: `Active[V any](r *http.Request, flag *feature.Flag[feature.Global, V]) bool`. It reports errors and returns false.
- Gate with `Can` or `CanAccess`, not just `HiddenFn`.

**Cache for widget data (could, S)**
- Laravel: `cache.Remember[T any](ctx, key string, ttl time.Duration, fn func(ctx context.Context) (T, error)) (T, error)` and `cache.Flexible` (L/cache/context.go:171, 184) [source].
- Iridium's widget callbacks return no error, for example `ChartDataFn(fn func(Context) map[string]any)` (I/core/widget/chart/chart_widget_resolvable.go:46) [source].
- Plugin helper: `Cached[T](r *http.Request, key string, ttl time.Duration, fn) T`.

**i18n (could)**
- Laravel has no locale or translation layer [docs].
- Iridium's `middleware.Lang` takes the locale from a cookie, then from `user.LocaleProvider.GetLocale()` (I/network/middleware/lang.go:12-31) [source].
- There is nothing to align. The demo panel doesn't include `Lang` [source].

**Assets and Views: confirmed not needed**
- `app.Assets` serves files under `/vendor/<ns>/`, and `app.Views` holds html/template views for `vendor:publish` (L/package.go:186-195; L/vendor_publish.go) [source].
- Iridium renders templ and serves its own assets through `asset.RegisterRoutes` (I/core/asset/registry.go:361). The plugin already mounts those routes (P/plugin.go:255-287) [source].

## 11. Lifecycle
**Facts**
- **Register and New** [source]:
  - `Register` runs for every command, and again inside `laravel.Migrations` (L/package.go:47-49; L/laravel.go:882-922).
  - `New` builds the router, and so calls the routes callbacks, in every process (L/laravel.go:506).
  - The host kind exists only on runtime contexts, through `laravel.CurrentHost(ctx) (Host, bool)` (L/ticks.go:70).
- **Shutdown** [source/docs]:
  - `server.Shutdown` waits up to `SERVER_SHUTDOWN_TIMEOUT` (20 s), then cancels the requests (L/serve.go:57-126; L/docs/deployment.md, "Stopping gracefully").
  - Only Laravel's own `web.EventStream` watches `kernel.Stop` (L/web/stream.go:255-269). Packages get no stop hook.
  - Tick contexts aren't cancelled at stop either (L/ticks.go:205-214).
- **Iridium's streams** [source]:
  - A stream ends on `r.Context().Done()` or `Broker.Close()`.
  - Iridium's own server calls `Close` from `RegisterOnShutdown` (I/core/iridium/iridium.go:101-127), which never runs under Laravel.
- **Result** [inferred]:
  - An open tab delays every stop by 20 s.
  - The demo's air config has `kill_delay = "20s"` (D/.air.toml), so each rebuild waits that long too.

**Design (plugin)**
1. **Keep `Register` declarative.** It only reads config and declares routes, listeners, commands and migrations.
2. **Build in the routes callback.** It runs once per `New` and never under `laravel.Migrations`.
   - Build errors must surface as a panic or a route that answers 500, because the callback returns nothing.
   - Open GORM with `DisableAutomaticPing: true` (gorm@v1.31.2/gorm.go:49).
3. **Start serving-only work on the first request whose `CurrentHost` is `HostServer`:**
   - start the relay subscriber (§2);
   - start a `signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)` watcher that calls `sse.GlobalBroker.Close()`.

   Don't install the watcher in `Register`: a SIGINT handler there would stop Ctrl+C from killing ordinary commands and test binaries [inferred].
4. **Close the GORM pool** from a `RunOnShutdown` tick (could).
5. **Ask Laravel upstream** for a public stopping signal, for example `web.Stopping(ctx) <-chan struct{}`.

**Priority:** must for shutdown; should for the lazy build. **Effort:** S each.

**All core changes:**
- the `sse` relay (§2);
- `OnPanic`, plus `logger` in `send` (§5);
- the generator library (§6);
- optionally, `ClientAddress` (§7).

None of them imports Laravel.

## Open questions for the owner
1. **Command name:** `make:iridium-resource` (the user's suggestion) or `iridium:make-resource` (Laravel's package-prefix rule)?
2. **Relay default:** is Redis acceptable as the default, or should the database outbox come first?
3. **Table name:** `iridium_notifications`, or GORM's default `database_notifications`?
4. **Live updates:** explicit `Live[T]` per model, or should `make:iridium-resource` generate the listener?
5. **Staging cookies:** does any staging site run over plain HTTP? Staging maps to production, so cookies are Secure.
6. **Env vars:** should Iridium get `APP_LOCALE` and `APP_TIMEZONE` env vars, or be configured in code only?
7. **Test database:** accept file-SQLite Iridium tests until the Laravel model driver lands?
8. **Stop hook:** will you ask Laravel for a public stopping hook, or keep the signal watcher?
9. **Progress UI:** a live "Background tasks" table, or only start and finish notifications?

