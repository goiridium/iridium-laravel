# Iridium for Laravel (Go): integration plan

Status: plan, 2026-12-09, against `go.laravel.com` v0.3.0 and Iridium v0.3.0-alpha.5 (Go 1.27). It is for whoever
builds the plugin, person or agent. The phases are in order, and each one says what it needs and when it is done. The
four research reports behind it are in [`research/`](research/); where a report and this plan differ, the plan is
right (§13 lists where).

Since then the plugin has moved to `go.laravel.com` v0.7.0 and Iridium v0.4.1-alpha.3. Paths and line numbers below
are still those of the versions above; a passage that a later version changed says so.

**Markings**

- **[V]** verified for this plan: read in the source, or run in the demo.
- **[R]** reported, with file and line, by one of the research passes; read but not checked again. `[R auth §5]` points
  to §5 of `research/auth.md`.
- **[D]** stated in Laravel's or Iridium's documentation.
- **[S]** suspected: design reasoning, not yet tested.

**Effort:** S is up to a day, M a few days, L a week or more.

**Paths:** `L/` is `$(go env GOMODCACHE)/go.laravel.com@v0.3.0/`; Laravel's docs ship inside it, under `L/docs/`. `I/` is
`$(go env GOMODCACHE)/github.com/goiridium/iridium@v0.3.0-alpha.5/`, identical to the goiridium/iridium checkout at that
tag. `P/` is this repo.

## 1. Goal

A Laravel for Go app adds Iridium admin panels as one entry in `laravel.Options.Packages`, and the panels behave like
part of the app:

- **One sign-in.** Laravel's session says who the user is, with no second login. The plugin brings the sign-in page,
  so apps don't have to write a login first.
- **The app's models through Laravel's ORM**, on one connection pool, so the app's hooks, events, scopes and timestamps
  apply to admin edits too.
- **Laravel's rules and policies** decide what admins may submit and do.
- **Files on Laravel's disks**, local or S3.
- **Live tables** that refresh whenever a record changes, including changes made by queue workers.
- **Laravel's conventions:** settings from `.env`, `iridium:` commands, migrations, `laraveltest` tests and an agent
  skill.

Out of scope:
- an Inertia or React admin;
- Reverb as Iridium's transport, since Iridium is htmx over SSE [R runtime §2];
- more than one Iridium app per process, because Iridium keeps process globals (F7);
- translating Laravel's validation messages, since Laravel has no localisation [R validation §4].

## 2. Rules for the work

1. **Iridium core never imports Laravel.** A core change is a hook that any host framework could use. Each one goes
   through goiridium/iridium as `I/MAINTAINING.md` says:
   - an issue first;
   - one change per commit, with a regression test;
   - MIGRATING.md for anything breaking;
   - AGENTS.md kept true.

   Product decisions are the owner's (§9).
2. **The plugin never waits on core.** Every core change in §7 has a fallback the plugin can ship first.
3. **Laravel's package rules** [D `L/docs/packages.md`]:
   - `Register` may run more than once on the same value, and must set up the same way each time.
   - Command and tick names start with the package's name (`iridium:`).
   - Packages test with `laraveltest`.
4. **Go and templ only.** Iridium's AGENTS.md rules out hand-written JavaScript, CSS in Go strings and raw HTML;
   custom markup goes in templ components. That holds for the demo and the plugin alike, and the plugin may ship templ
   components of its own (the owner, 2026-12-09), styled with Iridium's existing assets.
5. **Read before starting:** `I/AGENTS.md`, `I/MAINTAINING.md`, `L/docs/packages.md`, `demo/AGENTS.md` and the skills in
   `demo/.agents/skills/`.

## 3. Where it stands

**Verified in the demo [V].** The spike (`P/plugin.go`, `demo/`) mounts Iridium on Laravel's router and works end to end:
- Laravel serves `/admin`, the assets and the SSE stream, and `route:list` shows them.
- Iridium's sign-in works against Laravel's `users` table, because Laravel's bcrypt hashes verify in Iridium.
- Iridium edits a Laravel-migrated `posts` table through GORM, and Laravel reads the rows back. Since Phase 1 it
  does so through `laraveldriver`, without GORM.
- A Laravel handler's `model.Create` plus `sse.GlobalBroker.UpdateByFEID` refreshed an open Iridium table.
- Laravel's `TrimStrings` and `ConvertEmptyStrings` don't touch Iridium's input, and `SecurityHeaders` adds no duplicate
  headers.
- In the Web group, Iridium's cookies still work, and `auth.ID(ctx.GetRequest().Context())` returns Laravel's user
  inside Iridium callbacks.

**Repo state.** Nothing is committed yet. Two README claims were wrong and are corrected along with this plan:
- Database rules don't need the Web group.
- `Timeout(0)` lifts nothing (see D4).

**Phase 0 is built (2026-12-09), not yet committed.** `go test -race ./...` passes, and so does
`scripts/check-serve.sh` against the demo binary: no Iridium notice in `./app list`, the notice logged once by the
server, a stream open past 35 s, a stalled JSON body cut off at 30 s, and a stop in under a second with a stream open.
Signing in and editing posts work in the Web group. Phase 0 says what building it turned up.

**Phase 1 is built (2026-12-09), not yet committed.** `laraveldriver` passes both drivertest suites with `-race` on
SQLite and on a local PostgreSQL 14, along with relationship, hook, context and upsert tests of its own. The demo opens
no GORM pool: its post resource runs on `laraveldriver`, and signing in, listing, searching, sorting, creating and
editing posts all work in the browser. `demo/tests/feature/admin_test.go`, under `RefreshDatabase`, signs in, creates
a post with the panel's form and finds it with `model.Query`. Phase 1 says what building it turned up.

**Phase 2 is built (2026-12-09), not yet committed.** It needs core hooks C1–C3, built on the local Iridium branch
`claude/laravel-hooks` (the plugin's `go.work` uses it). The demo signs in on the plugin's own page: the browser
signs in there, lands back on the page it asked for, and the user menu's "Log out" ends the Laravel session.
`internal/signintest` covers every "done when" item and each option, and `internal/ownsessiontest` covers `Users`;
mutating the user check on logout, the return-page check, throttling, the per-registration settings or the
provider lookup each fails a test. Phase 2 says what building it turned up.

**Phase 3 is built (2026-12-10), not yet committed.** `Allows`, `For`, `Page`, `Record`, `Row`, `Bulk` and
`ConfirmPassword` are in the plugin, with unit tests. The demo has a Post policy (admins, authors, unverified users),
a row scope, row and bulk deletes, and a Delete button that asks for the password; `demo/tests/feature` tests each
rule, and removing any one check fails a test. C4 is not built. Phase 3 says what building it turned up.

**Phase 4 is built (2026-12-10), not yet committed.** C10 (`Relay`, `Deliver`, `Resync`) is on the local Iridium
branch. The plugin has `Live`, `Track`, `Refresher`, `Refresh` and `RelayDatabase`. `demo/tests/e2e` starts the demo
as two servers, a queue worker and commands on one SQLite file, and watches a real event stream on the first server:
an Iridium delete on the second server, a queued job and a one-off command each reach it. Turning off the relay, the
servers' poll, the workers' flush or the commands' immediate write each fails it. `RelayRedis` is not built. Phase 4
says what building it turned up.

**Phase 5 is built (2026-12-10), not yet committed.** C5 (a form `Validate` hook and `FieldErrors`) and C6
(`ctxrules.Context`) are on the local Iridium branch, with tests. `laravelrules` has `ValidateWith` with `Map`,
`Prepare` and `Authorize`, and `Check`. The demo's Post form and its new `POST /posts` handler check one
`posts.StorePost`, whose `Unique` title ignores the post being edited, and a Write page checks several posts at once
with `StorePosts`. `demo/tests/feature` shows each message on its field and a row's on its row; dropping the hook,
the record, the row index or the Write page's check each fails a test. Phase 5 says what building it turned up.

**Phase 6 is built (2026-12-10), not yet committed.** C7 (`files.ContextBinder`, `files.FileStater`) and C9
(`files.SweepTemp`) are on the local Iridium branch, with tests; C8 is not built. `laravelfiles` has `Disk`, `TempOn`,
`URL`, `ColumnURL` and `DisplayURL`, and the plugin adds a signed file route and an hourly sweep. The demo's Post has an
image on the `public` disk, shown in the table and the form, and deleted with its post. Its tests pass on the public
disk and, with `POST_IMAGES_DISK=s3`, on S3; `iridiumtest.NewFakeS3` stands in for a bucket when `AWS_BUCKET` is unset.
Phase 6 says what building it turned up.

**Phase 7 is built (2026-12-10), not yet committed.** C15 (the inbox's store gets the request's context) is on the
local Iridium branch, with a test. `p.Notifications()` keeps the inbox in `iridium_notifications` and registers the
`iridium` notification channel (`Message`); `DispatchBatch`, `StartWorkflow` and `Progress` tell a `Done`'s user how
queued work ended; `Active`, `Feature` and `Cached` serve Iridium's callbacks. The demo's posts table has a bulk
Publish that runs as a batch; tests cover it on the sync queue and on the database queue with a worker. Phase 7 says
what building it turned up.

**Phase 8 is built (2026-12-10), not yet committed.** C11 is on the local Iridium branch, with a test: Iridium's
`Recovery` hands panics to `middleware.OnPanic`'s report, and `sse.send` logs through Iridium's logger. The plugin
reports Iridium's panics to Laravel as `*web.PanicError` (D10), and adds a span per Iridium route to Laravel's trace.

**Phase 9 is built (2026-12-10), not yet committed.** It needs no core change: C12 is not needed. `laravel
iridium:install` and `laravel iridium:make-resource` are the plugin's commands, and `go run
github.com/goiridium/iridium-laravel/cmd/iridium-laravel install` does an application's first install, before the
plugin is listed. `internal/scaffold` installs into a new application and makes a resource there, then builds and vets
it with Iridium's real alias generator. The `iridium-admin-panels` skill is in the demo, and each mount that serves a
top-level path has a route name such as `iridium.admin`. `demo/tests/e2e` has Playwright specs for the sign-in round
trip, a Laravel command's write reaching two users' tables, and a queued bulk action's toasts and inbox count. Turning
off the relay or the inbox, or keeping Laravel's session on logout, each fails a spec. Phase 9 says what building it
turned up.

**Ported to Iridium #89 and #90 (2026-12-14), not yet compiled.** The core hooks moved from the local branch
`claude/laravel-hooks` to [goiridium/iridium#89](https://github.com/goiridium/iridium/pull/89), reworked into
Iridium's design, and [#90](https://github.com/goiridium/iridium/pull/90); `go.work` points at a checkout of them.
The plugin is ported on `claude/iridium-core-redesign`, unbuilt and untested while the machine is busy:
- Sign-in is a `guard.Guard` (`SignInWithLaravel`) or `sessionguard` over a `user.Provider` (`Users`); user IDs
  are strings, Laravel's `AuthIdentifier` (Q5 resolved).
- No Iridium globals: the plugin reaches its app (`app.Context`, `app.Broker()`, `app.Middleware`); helpers outside
  a request reach the one app the process serves.
- `config.ParseEnv` maps Laravel's environment; `config.ErrorReporter` sends Iridium's errors and panics to Laravel
  (D10).
- `laravelfiles` is a context-taking `files.FilePondDriver` (C7, C9); the relay runs on the app's broker (C10); the
  inbox stores by text user ID in the caller's context (C15).
- `laravelrules.For` checks through field rules (C6), the form struct filled once per request with each field's own
  decoding (`ctxrules.Value`), and `Rest` as the form's `BeforeAction`. C5 was dropped. Fields are found by their Go
  path through any layout (`ctxrules.PathOf`, Iridium v0.4.0-alpha.2). A submit runs every rule once. A live check runs
  the rules of the fields the user has changed (`validation.Input.Filter`, Laravel v0.4.0), their database rules
  included, where Q12 wanted those on submit only.
- `Allows`, `For`, `Page`, `Record`, `Row`, `Bulk` and `Feature` answer with Iridium's `(auth.Response, error)`,
  keeping a Laravel denial's message and status (C4's aim); an ability that fails is the error.
- Callbacks and the flag and cache helpers return `(value, error)` (#90), and a builder returns `iridium.NewApp`'s
  error.

**Defects found since:**

| # | Defect | Basis | Fixed in |
|---|---|---|---|
| D1 | `Register` builds Iridium on every call. `laraveltest` calls it twice per client (through `laravel.Migrations` and through `New`), so each test client rebuilds the app, opens another pool and swaps Iridium's globals | [V `L/laravel.go:882-922`; a build-twice test in the spike] | Phase 0, done |
| D2 | `APP_ENV=testing` and `staging` run Iridium as production, with Secure cookies and login throttling: `ParseEnv` knows neither, and the plugin keeps the default | [V `I/config/env.go:18-34`, `P/plugin.go:202`] | Phase 0, done |
| D3 | An open admin tab holds every server stop for `SERVER_SHUTDOWN_TIMEOUT` (20 s by default). Nothing closes Iridium's broker under Laravel, and the demo's `air` waits the same on each rebuild | [V `L/serve.go:50-52,102-118`, `I/core/iridium/iridium.go:101-127`; R runtime §11] | Phase 0, done |
| D4 | `Timeout(0)` does nothing. Laravel's route timeout stops counting when the handler returns its response, and a raw handler's work runs later, as that response's stream. Laravel's server also sets no read or write timeout, so Iridium's requests have no deadline at all (v0.4.0 ends a body that stops arriving for 60 s). Iridium's own server gives them a 30 s read timeout | [V `L/web/web.go:126-188`, `L/web/standard.go:17-24`, `L/serve.go:77-85`, `I/config/config.go:457-462`] | Phase 0, done |
| D5 | The plugin's SQLite pool lacks Laravel's `_txlock=immediate`, `_timezone=UTC`, `_dqs=0` and WAL. Its deferred transactions, upgrading their lock next to Laravel's immediate ones, can fail with SQLITE_BUSY | mismatch [V `L/db/sqlite/sqlite.go:48-67`, `P/plugin.go:236`]; failure [S] | Phase 0, done |
| D6 | In the Web group, every `/static/...` request loads and saves Laravel's session and becomes Laravel's "previous URL" | [V `L/middleware/session.go:50-72`] | Phase 0, done |
| D7 | Web group: Iridium's cookies reach it only because Laravel leaves the raw `Cookie` header alone. That behaviour is undocumented | [V `L/web/request.go:610-622`; R auth §5] | Phase 0, done |
| D8 | Iridium's `TimeZone` defaults to `time.Local`, and its `RootFileStoragePath` to `./storage/files` from the working directory. Laravel uses UTC and paths under `BasePath` | [R runtime §7] | Phase 0, done |
| D9 | Under `RefreshDatabase`, Iridium's separate GORM pool can't see the test database | [R runtime §9] | Phase 1, done |
| D10 | Iridium's own recovery logs its panics, so they never reach Laravel's error reporting | [R runtime §5] | Phase 8, done |

**Also found by the spike, and fixed in Phase 0:**

- **Timestamps.** GORM wrote local time (`... -0500 EST`); Laravel writes UTC. The plugin sets GORM's `NowFunc` to UTC,
  and Laravel's SQLite driver sets `_time_format=sqlite`. Rows written before the fix keep the old format.
- **`/favicon.ico`.** Iridium up to `v0.4.0-alpha.2` always registered it and answered 404 without one, hiding Laravel's
  `public/favicon.ico`. It isn't mounted unless `.Favicon()` is called.
- **Trailing slashes.** Laravel trims them before the handler sees the path, so ServeMux redirected `/static/assets/`
  to itself. Static prefixes are mounted only as `{path...}`.

## 4. Facts the design rests on

- **F1. Laravel scopes every request before routing, in the Bare group too.** So `db.From(r.Context())`, `auth.ID`,
  `queue.Dispatch` and `model.Query[T]().Get(ctx)` all work inside Iridium's callbacks through
  `ctx.GetRequest().Context()` [V `L/web/kernel.go:343-350`, `L/laravel.go:613`].
- **F2. A raw route runs after Laravel's middleware has returned.** `Router.Handle` wraps the mux in `web.WrapHandler`,
  whose response is a stream written after the middleware chain [V `L/web/standard.go:9-24`]. So:
  - Iridium can read Laravel's session and user, but anything it writes to them is lost, because `StartSession` has
    already saved [V `L/middleware/session.go:55-70`]. Login, logout, flash messages and intended URLs must happen in
    Laravel handlers.
  - Laravel's route timeout never reaches Iridium (D4). Its body limits do: the kernel wraps `hr.Body` before routing
    and reads the route's limits through a pointer [V `L/web/kernel.go:318-341`, `L/web/body.go:479-501`].
  - A middleware's "after" work, such as a transaction, doesn't cover Iridium's writes [R driver §2].
- **F3. `Register` runs for every command, plus once more inside `laravel.Migrations`.** The router, and with it every
  routes callback, is built once per `laravel.New`, in every process: server, worker and command alike
  [V `L/laravel.go:500-506,882-922`]. The kind of process (`HostServer`, `HostWorker`, `HostCommand`) is known only to
  code running inside it, through `laravel.CurrentHost(ctx)` [V `L/ticks.go:19-75`].
- **F4. No package hook runs when shutdown starts.** `RunOnShutdown` ticks run only after in-flight requests finish
  [V `L/ticks.go:107-110,225-240`].
  - But net/http stores the `*http.Server` in every request's context under `http.ServerContextKey`, and Laravel's
    request scope builds on that context rather than replacing it [V `L/web/kernel.go:343-359`, `L/scope.go:46-58`].
  - `RegisterOnShutdown` on that server is exactly how Iridium's own server closes its broker
    [V `I/core/iridium/iridium.go:101-127`].
- **F5. Laravel's ORM** [V]:
  - `model.Update` writes only the columns that changed (`L/model/write.go:313-327`).
  - `model.Upsert` returns a row count with no IDs, and runs no hooks (`write.go:680-690`).
  - An unknown column name panics (`L/model/model.go:450-458`).
  - There are no global scopes, only local `func(*model.Builder[T]) *model.Builder[T]` scopes.
  - `db.Fields`, `db.ColumnName`, `db.TableName` and `model.KeyField` are exported (`L/db/scan.go:41,135`,
    `L/db/schema_blueprint.go:1192`).
- **F6. Any `Updated[T]` listener makes every `Save` of T slower.** Each save then runs in a transaction, with a locking
  read first [V `L/model/write.go:285-298`]. So live-update listeners must be opt-in for each model.
- **F7. Iridium's state belongs to the process:** `config.Config`, `auth.Store`, the GORM registry,
  `sse.GlobalBroker`, `user.UserFactory`, the notification centre and the logger [R runtime §9; V for the first five].
  - So there is one Iridium app per process.
  - Tests that touch it can't run in parallel.
- **F8. Iridium's driver interface already receives each request's context**, on every HTTP path
  [V `I/core/driver/interfaces.go`; R driver §2]. A Laravel model driver needs no core change.
- **F9. Iridium's user lookups take no context** (`GetByID(uint)`, `GetByIdentifier(string)`). So a user type can't
  look itself up through Laravel's `model` package [V].
- **F10. Queue workers are separate processes**, so broker sends made there reach no browser. That covers jobs, queued
  listeners and notification deliveries [R runtime §2; D `L/docs/queues.md`].
- **F11. Go 1.27 has generic methods, and Laravel uses them** (`func (b *Builder[T]) WhereHas[R any]`,
  `L/model/relation.go:783`). So the plugin can offer `p.SignInWithLaravel[U]()` and `d.Saves[R]()` [V].
- **F12. Laravel for Go is pre-1.0, with breaking changes in each release.** Its upgrade notes are in
  `L/docs/upgrade.md`, and the skeleton ships an `upgrading-laravel-go` agent skill [V `demo/.agents/skills/`].
- **F13. Laravel's database drivers open a configured pool without connecting** (`db.Driver.Open(cfg)`), and
  `sqlite.Driver` and `postgres.Driver` are exported [V `L/db/db.go:88-94`]. A GORM pool can therefore use exactly
  Laravel's settings.

## 5. Design at a glance

- **`Register` declares; the build happens once.**
  - On every call, `Register` reads the settings and declares routes, middleware changes, listeners, commands, ticks
    and migrations, the same each time.
  - The Iridium app is built once per process, on the first call, so the build's error can be returned. The build does
    no I/O.
  - Later calls mount the same mux.
- **Two sign-in modes.**
  - *Shared* (decided, Web group): Laravel is the authority. On each request, Iridium asks a resolver who the user is
    (core change C1). Guests sign in on the plugin's own sign-in page, a real Laravel route that can write Laravel's
    session, and come back. Apps with their own Laravel login can use it instead. Logout goes through a signed Laravel
    route.
  - *Own session* (Bare group, today's default): Iridium's login page and session, checked against Laravel's users
    table. It stays as an option once shared sign-in lands.
- **A Laravel model driver by default, GORM opt-in.**
  - `laraveldriver.New[T]()` uses the request's connection. That gives one pool, the test transaction, and the app's
    hooks, events and scopes.
  - GORM stays available for apps with existing GORM resources, configured like Laravel's own connection.
- **Live updates from anywhere.**
  - Opt-in listeners turn Laravel's model events into Iridium refreshes.
  - A relay carries broker sends from workers, and from other servers, to the processes holding the streams.
- **Laravel does the cross-cutting work:**
  - validation, through the app's own Laravel form structs;
  - policies, through helpers that fit Iridium's access callbacks;
  - disks, through a file driver;
  - notifications, through an `iridium` channel;
  - logs and errors, through an slog adapter and a panic hook.

**Package layout.** The module is `github.com/goiridium/iridium-laravel`:

| Package | Holds | Phase |
|---|---|---|
| `iridiumlaravel` (root) | the Laravel package, settings bridge, sign-in, live updates, authorization helpers, notification channel | 0–8 |
| `laraveldriver` | `driver.IDriver[T]` over `go.laravel.com/model` | 1 |
| `laravelrules` | form-level `ValidateWith`, field rule helpers | 5 |
| `laravelfiles` | a `FilePondDriver` over `*storage.Disk`, URL helpers, the file proxy | 6 |
| `iridiumtest` | `laraveltest` helpers: the test database (`RefreshDatabase`), sign-in, CSRF token | 0–2 |
| `migrations` | `migrations.All` for the plugin's own tables | 4, 7 |
| `skill/` | the agent skill that the install command copies into apps | 9 |
| `resources/failed_job_resource` | an admin page of the queue's failed jobs, with retry and delete | after 9 |
| `resources/workflow_run_resource` | an admin page of the app's workflow runs, with retry and cancel | after 9 |

The `laravel` prefix keeps these names clear of Iridium's own `driver`, `rules` and `files` packages.

## 6. Phases

| Phase | What | Needs | Effort | Runs alongside |
|---|---|---|---|---|
| 0 | Make the spike safe | nothing | M | — |
| 1 | Laravel model driver | nothing (C2 for the demo's user lookups) | L | 2, 3 |
| 2 | Shared sign-in, with the plugin's own sign-in page | C1 | M–L plugin + M core | 1, 3 |
| 3 | Authorization | nothing (C4 optional) | S–M | 1, 2 |
| 4 | Live updates across processes | C10, or its fallback | M | 5, 6 |
| 5 | Validation | C5, C6 | M | 4, 6 |
| 6 | Files | C7, C8, C9 | M–L | 4, 5 |
| 7 | Notifications, jobs, flags, cache | Phase 4 | M | 8 |
| 8 | Logging, errors, tracing | C11 | S | 7 |
| 9 | Developer experience | C12, or its fallback | M | after 1 |

Draft the core issues (§7) during Phase 0, for the owner to file. The owner can then decide on them while the
plugin-only phases run.

### Phase 0: make the spike safe

Goal: the spike becomes a tested package that behaves well in every Laravel process. Each item is S.

**Status, 2026-12-09:** items 2 to 10 are done. Item 1 waits on the owner: the commit, and turning CI on.

1. **Baseline.**
   - The owner commits the spike.
   - A root `LICENSE.md` (MIT, as Iridium's). `demo/LICENSE.md` is the Laravel skeleton's own and stays. Done.
   - CI (`.github/workflows/ci.yml`) runs gofmt, `go vet` and `go test -race` for the root module and `demo/`, then
     the serve checks against the demo binary. A weekly run repeats it on the newest Laravel for Go and Iridium
     (§12). Like Iridium's CI, it stays off until the variable `IRIDIUM_CI_ENABLED` is `true`. While Iridium is
     private, the secret `GOIRIDIUM_TOKEN` must be able to read it. Done.
2. **Lifecycle (D1).** Done (`build.go`).
   - Every `Register` call runs the settings checks and the declarations: the routes, the cookie exceptions, and,
     from the plugin that built the app, the startup-log tick (item 6).
   - Once per process: the Iridium build, behind a package-level `sync.Once`. The first call returns the build's
     error. Later calls, from this `Plugin` value or another, mount the first build, since Iridium allows one app per
     process (F7).
   - The build opens no network connection, so `./app list` never waits on the database for Iridium. A package test
     checks it (§11). GORM's SQLite dialector does read the file's SQLite version, which creates a missing file
     [V `gorm.io/driver/sqlite@v1.6.0/sqlite.go:59-62`].
3. **Shutdown (D3).** Done (`serve.go`).
   - Each request's server, from `r.Context().Value(http.ServerContextKey)`, gets `sse.GlobalBroker.Close` through
     `RegisterOnShutdown`, once per server (F4).
   - With a stream open, SIGTERM now stops the demo at once (20 s before). No signal watcher is needed.
4. **Request bounds (D4).** Done.
   - `Timeout(0)` is gone. A stream stays open past 35 s without it.
   - A request with a body gets Iridium's read deadline (`cfg.GetReadTimeout()`, 30 s by default) through
     `http.NewResponseController(w).SetReadDeadline`, as Iridium's own server does. net/http lifts the deadline
     itself once the body has been read (`connReader.startBackgroundRead`), so a stream or a slow handler isn't cut
     off, and nothing needs to wrap the body. A request without a body gets no deadline.
   - Laravel's limits on these routes are Iridium's own caps: `Uploads` = `MaxMultiPartFormSizeBytes`, and `Body` =
     10 MiB, the cap `ParseRequestForm` applies to URL-encoded bodies [V `I/network/helpers/form.go:41-60`]. Since
     v0.6.0 Laravel applies `Uploads` only to a form it parses itself, so the plugin holds a multipart form's `Body` to
     that limit (`limitUploads`).
   - **Gap, closed by Laravel v0.4.0: a form body can stall before routing.** Laravel's global `SpoofMethods` reads up to 64 KiB of every
     URL-encoded or multipart POST before routing, with no deadline [V `L/middleware/spoofing.go:17,53-64`]. A
     stalled form then holds its connection until the client leaves, on Laravel's routes as on Iridium's. The plugin
     can't set a deadline that early: Laravel's middleware sees no `http.ResponseWriter`, and a standard middleware
     wrapped by `web` writes to a recorder [V `L/web/standard.go:47-70`]. Only Laravel can close it (§8, ask 10).
     v0.4.0 waits for those bytes for `SERVER_BODY_TIMEOUT` (60 s) in all, then answers 408, and the serve check
     stalls a form to see it. After routing, that limit is for each pause, so Iridium's deadline still bounds a body
     that trickles in (`TestABodyThatTricklesInIsCutOff`).
5. **Settings bridge (D2, D8).** Done (`settings.go`). Each value is filled only where the app left Iridium's default:
   - **Keys and name:** HKDF keys from `APP_KEY`, and `APP_NAME`.
   - **Environment:** `local` → development; `testing` → test; `staging` and `production` → production (Q26). Any
     other value goes through Iridium's `ParseEnv`, with a warning when Iridium doesn't know it.
   - **Time and storage:** `TimeZone` = UTC; relative `RootFileStoragePath` and `RootFileTempStoragePath` under
     `cfg.App.BasePath` (Q27).
   - **Log level:** from Laravel's log settings (item 6).
   - **Cookies: left alone.** Iridium's defaults are stricter than Laravel's (SameSite Strict, not Lax), and a
     `SESSION_PATH` other than `/` would hide Iridium's cookies from its own paths. Iridium already sets `Secure`
     outside development.
   - **Proxies: not copied.** A middleware on Iridium's routes hands Iridium Laravel's client address, `r.IP()`, as
     `RemoteAddr`. Laravel works that address out from its trusted proxies but leaves `RemoteAddr` alone
     [V `L/web/proxy.go:71`]. Iridium's login throttling, the one place core reads the peer address
     [V `I/core/auth/throttle/throttle.go:264-271`], then counts visitors rather than the proxy, behind `*` too. So
     C13 is dropped.
6. **Logging.** Done (`logging.go`). An slog adapter for Iridium's `logger.ILogger` is installed before the build,
   unless the app has set a logger of its own:
   - It formats with `fmt.Sprintf` and logs through `slog.Default()`'s handler.
   - Each record's caller is Iridium's logger package, so one override covers all of Iridium:
     `LOG_LEVEL=info,iridium/core/logger=debug`. Laravel matches an override against the caller's import path, or
     its trailing segments [V `L/log.go:517-527`]. `github.com/goiridium/iridium=debug`, the example this plan first
     gave, matches nothing.
   - Iridium's own level comes from that override, or else from the lowest of Laravel's channel levels, because
     Iridium drops messages below its level before the adapter sees them.
   - **Startup messages are held.** Laravel builds its logger after packages register [V `L/laravel.go:452-456`],
     and only `App.Run` makes it the default [V `L/command.go:78`]. So the adapter holds what Iridium logs during the
     build, up to 100 records, and a tick logs them when the process starts. Ticks run only in servers, workers and
     long-running commands [V `L/ticks.go:22-28`], so `./app list` shows nothing of Iridium's, and the server logs
     the development notice once, through Laravel's log.
7. **Web group hygiene (D6, D7).** Done (`plugin.go`, `serve.go`).
   - `/static/...` is always mounted in the Bare group.
   - Iridium's cookies are added to `EncryptCookies.Except` in every stack, from `Registrar.Middleware`:
     `<prefix>session`, `<prefix>csrf`, `<prefix>anon-id` and `iridium-locale` [R auth §5].
   - `CookieNames(cfg)` is exported for apps that `Replace` that middleware themselves.
   - One warning is logged when a request's raw header carries one of Iridium's cookies but Laravel's view of the
     cookies lacks it. That means the exceptions were lost, and Iridium is relying on the raw header alone (Q10).
8. **GORM's pool, while GORM is on (D5).** Done (`gorm.go`).
   - Laravel's own driver for the URL's scheme opens the `*sql.DB` (SQLite or Postgres, with `WriteURL`,
     `MaxConnections`, `MaxLifetime` and `Init`), and GORM's dialector takes it. Both pools then share Laravel's
     settings, with no parameters copied (F13). Other schemes need `GORMDialector`, an option of `WithGORM` since
     Phase 1, which also made the pool opt-in.
   - `DisableAutomaticPing` is set, and GORM's `NowFunc` is UTC.
9. **Tests.** Done.
   - `iridiumtest.New(t, options)` sets `APP_ENV=testing` and `DATABASE_URL`, adds `sqlite.Driver`, and runs
     `migrate` once. There is one SQLite file per test binary, not one per test: Iridium is built once per process
     (item 2), so its pool stays on the first database it opens. Tests share its rows, leave out `RefreshDatabase`,
     and call `iridiumtest.Cleanup()` from `TestMain`. `RefreshDatabase`'s in-memory database stays invisible to a
     second pool until Phase 1 (Q28). Phase 1 replaced the file with `RefreshDatabase` (its item 6).
   - Package tests on `laraveltest`: the panel and its assets in both route groups; every registration, from any
     `Plugin`, mounts the same app; Iridium's cookies pass `EncryptCookies`; `/static` skips the session; Iridium
     sees the visitor behind a trusted proxy, and the peer otherwise; the build opens no database connection.
   - Unit tests: the environment mapping, the settings bridge, log levels and overrides, the held startup log, the
     cookie exceptions, the read deadline over real TCP, mount paths and keys.
   - `scripts/check-serve.sh` runs the process checks against the built demo binary (§11).
   - Each guard was checked by taking it out: without the cookie exceptions, the static split, the client address,
     the read deadline or `DisableAutomaticPing`, a test fails. Taking out a wrapper that lifted the deadline after
     the body failed none. That is how net/http's own lifting showed up, and the wrapper is gone.
10. **Core issue drafts.** Done: [`core-issues/`](core-issues/) has C1, C2, C5, C7 and C10 for the owner to review
    and file.

**Done when:**
- CI is green. Waiting on the owner (item 1).
- `./app list` succeeds with `DATABASE_URL` pointing at an unreachable Postgres. Done, as a package test: the demo
  registers only the SQLite driver, and Laravel refuses a scheme it has no driver for.
- Stopping the server with an admin tab open takes under 2 s. Done.
- Tests cover mounting, both route groups and the settings bridge. Done.

### Phase 1: Laravel model driver

Goal: Iridium reads and writes the app's models through Laravel's ORM. That means one pool, the test transaction, and
the app's hooks, events and scopes. GORM becomes opt-in. Effort: L. Needs no core change. Details in
[`research/data-driver.md`](research/data-driver.md).

```go
package laraveldriver

func New[T any]() *Driver[T]
func (d *Driver[T]) On(conn *db.DB) *Driver[T] // for tests and background code
func (d *Driver[T]) WithQuery(scope func(*model.Builder[T]) *model.Builder[T]) *Driver[T]
func (d *Driver[T]) WithQueryContext(scope func(context.Context, *model.Builder[T]) *model.Builder[T]) *Driver[T]
func (d *Driver[T]) WithFilter(name string, fn func(*model.Builder[T], driver.Filter) *model.Builder[T]) *Driver[T]
func (d *Driver[T]) WithSearch(name string, fn func(*model.Builder[T], driver.Search) *model.Builder[T]) *Driver[T]
func (d *Driver[T]) WithSort(name string, fn func(*model.Builder[T], driver.Sort) *model.Builder[T]) *Driver[T]
func (d *Driver[T]) Saves[R any](relation string, visible ...func(context.Context, *model.Builder[R]) *model.Builder[R]) *Driver[T] // owned relations it may write (F11)
func (d *Driver[T]) WithAfterSave(fn func(*T)) *Driver[T]
func (d *Driver[T]) WithFastDelete() *Driver[T] // Q17's opt-in
```

Apps reuse their Laravel scopes as they are: `laraveldriver.New[models.Post]().WithQuery(models.Published)`.

| Method | Laravel calls | Note |
|---|---|---|
| Query | the scope; filters (`WhereIn`); search; sort with a key tie-breaker; `Count`, then `Offset`/`Limit`/`Get` | `Paginate` takes page numbers, but Iridium asks for any window |
| FindByID, FindByIDs | `With(rels…).Find`; `WhereIn(key).Get`, then reorder and dedupe in Go | wrap `*db.NotFoundError` as `driver.ErrNotFound` |
| Create | `model.Create` for each item, in `db.Transaction` | hooks and events run |
| Update | in one transaction: a scoped `LockForUpdate().Find`; `model.Update` with every column except the key and `created_at` (Laravel writes only the changed ones, Q15); owned relations; reload | the driver enforces the scope itself, because Laravel writes by key alone |
| Upsert | for each item: zero key → Create; key in scope → Update; key outside the scope → ErrNotFound; otherwise Create with that key | `model.Upsert` returns no IDs, runs no hooks and ignores scopes (F5). Postgres sequences: Q16 |
| Delete | a scoped `WhereIn(keys).LockForUpdate().Get`, then `model.Delete` for each row (Q17) | hooks and events run for each row; missing rows are skipped, as in gormdriver |
| Relations | `With(snake_case paths)`, after checking that each segment is a `model`-tagged field | `With` panics otherwise |

**Rules for the driver:**
- **Names.** Check every name before it reaches a builder: columns, relations, sorts and filters. Laravel panics on
  unknown names (F5). As a safety net, also recover panics at each method's entry and return them as errors. Filters on
  relation fields are refused, as in gormdriver (Q18).
- **Search** uses a raw `LIKE … ESCAPE` per dialect, as Laravel's own search package does: Postgres
  `CAST(col AS TEXT) ILIKE`, MySQL `lower(col) like lower(?)`, SQLite `like`. `WhereLike` has no ESCAPE on SQLite or
  MySQL [R].
- **Connection.**
  - The request's context is the default.
  - With `On(conn)`, bind through `conn.Within(ctx).Context(ctx)`. Never use `Builder.On`: it drops a transaction
    carried in the context [R].
  - Return an error, not a panic, when the context carries neither an app scope nor a connection.
- **Models.**
  - Every model needs a field named `ID`.
  - belongs_to and has_one fields are `*Struct`; has_many and belongs_to_many are `[]Struct`, all `model`-tagged.
  - `db:",default"` leaves zero values out of inserts, so a switch left off on create gets the column's default. Use a
    pointer field there [R driver §3-4].
- **What's lost against GORM** [R]:
  - soft deletes (Laravel has none);
  - automatic association saving (only relations registered with `Saves[R]` are saved);
  - after-hooks (use events instead);
  - `serializer:json` (use `db.JSON[T]`).

**Tasks:**
1. The driver, as the table describes. M. Done (`laraveldriver/driver.go`, `write.go`, `meta.go`). What building it
   turned up, and where it differs from the sketch above:
   - `WithSearch` takes a field's name, as gormdriver's does. A search matches a row when any of its fields does, so
     a custom search of one field (through a relationship, say) runs alongside the default search of the others.
   - `WithQuery` and `WithQueryContext` stack, each scope wrapped in parentheses by `Builder.Scope`. Options change
     the driver in place, under a lock, and each call copies them once at its start.
   - Update reloads each record inside its transaction, within the scopes. An edit that would move the record out of
     them is `ErrNotFound`, and its transaction rolls back.
   - `WithFastDelete()` is Q17's opt-in: one `DELETE` by query, with no hooks or events.
   - Q16: an upsert that creates a record with its own integer key on Postgres runs
     `setval(seq, greatest(key, nextval(seq) - 1))` in its transaction, so the sequence moves past the key and never
     back.
   - Panics from Laravel become errors at each method's entry; a `runtime.Error` still panics. A context with no
     app scope, on a driver without `On`, is an error.
2. **Owned relations through `Saves[R]`** (Q14). M. Done (`laraveldriver/relations.go`):
   - many-to-many, done 2026-12-16 (Q19): the record is linked to the records its list holds, through `model.AttachTo`
     and `model.DetachFrom`, so the join rows that stay keep their own columns. Not through `model.Sync`, which links
     an ID of no record when the join table has no foreign keys. An optional scope (`visible`) limits what the driver
     reads into the list, what can be linked, and what a save unlinks;
   - a nil list empties a relationship only if the record was read with it, as `model.Model` remembers. Before, a form
     whose own `FillModel` left out a has_many deleted its rows;
   - has_one and has_many rows through `model.Update[R]`, `model.Delete[R]` and `model.CreateRelated[T,R]`. A row
     with the key of a row not under the record is `ErrNotFound`;
   - belongs_to as well: the related row's edits are written while the record still points at it, and a changed key
     wins over a related row still loaded;
   - an edit that names a relationship not registered with `Saves` leaves it alone and logs one warning per
     relationship. belongs_to is exempt, since a form edits its key column.
3. **Conformance.** M. Done (`laraveldriver/*_test.go`).
   - Run `drivertest.RunBehaviouralSuite` and `RunScopedSuite` on a SQLite file. Don't use `:memory:`: its pool has one
     connection, so a stray query hangs. Both pass, and on PostgreSQL too when `LARAVELDRIVER_POSTGRES_URL` names a
     server: each test creates and drops a database of its own there. CI runs them on a `postgres:16-alpine` service,
     as Iridium's CI does; that is untried until the owner turns CI on.
   - Add relation tests of the plugin's own, because drivertest's relation models are GORM-shaped. Done: loading and
     saving each kind, hooks and events, refused names, custom filters, searches and sorts on Laravel queries,
     contexts and transactions, panics, and upserts with IDs.
   - Expect to fix: `%`, `_` and `!` in search; refused filters returning errors; upsert IDs and scope; FindByIDs
     order. All covered. Taking out LIKE escaping, the scope on Update's lookup, `model.Relate` in has_many saves or
     the sequence advance each fails a test.
   - drivertest calls itself "not public API", so pin the Iridium version. `go.mod` pins it.
4. **GORM opt-in** (Q20). S. Done (`plugin.go`, `build.go`).
   - Add `WithGORM()`, which takes in `GORMDialector`. It is `WithGORM(opts ...GORMOption)`, and `GORMDialector` is
     now an option rather than a method.
   - Without it, the plugin opens no GORM pool and doesn't call `SetGlobalDB`.
5. **The demo moves to `laraveldriver`.** Done. The post resource runs on it, and `gorm.io/gorm` is only an
   indirect requirement of the demo.
   - Its `User` lookups need C2.
   - The fallback is to capture `app.Context(context.Background())` from the app's `Options.Services` builder
     [R driver §8]. The demo does: `services.New` sets `models.AppContext`. That is right for one app per process.
     In tests it is the last app built, so a test that signs in mustn't run alongside other tests' clients until C2.
6. **`iridiumtest.New` drops the temporary file.** Iridium now sees `RefreshDatabase`'s transaction (D9). Done:
   `iridiumtest.New` adds `RefreshDatabase`, and `DatabaseURL` and `Cleanup` are gone. `RefreshDatabase` runs every
   query, the app's included, in the test's transaction, so `laraveldriver` panels and the demo's user lookups see
   the test's rows.
7. **Later, only if Q21 says yes:** `WithSearchEngine()` over `search.Query[T]`. It takes keys from the engine, then runs
   the scoped SQL.

**Done when:**
- Both drivertest suites pass on SQLite, and on Postgres in CI if that can be set up. Done on SQLite and on a local
  PostgreSQL 14; CI has the Postgres service, untried until CI is on.
- The demo runs without GORM. Done: `scripts/check-serve.sh` passes against the rebuilt binary, and the panel works
  in the browser.
- A `laraveltest` test using `RefreshDatabase` creates a post through Iridium and finds it with `model.Query`. Done:
  `demo/tests/feature/admin_test.go` signs in and submits the panel's own create form over HTTP. It fails with a
  wrong password, an empty title or a wrong title.

### Phase 2: shared sign-in

Goal: one sign-in. Laravel's session decides who the user is, and Iridium never signs anyone in or out itself.

**Why a resolver, not the `LoginAs` call the spike proposed (decided, Q1):**
- **`LoginAs` can't stay in sync.** Iridium can't write Laravel's session (F2). So an Iridium logout couldn't end
  Laravel's session, and a sync from Laravel would sign the user straight back in.
- **A resolver has nothing to sync.** It reads Laravel's user on each request. Laravel's logout, password changes and
  user filters therefore apply on the next request [R auth §1; S].

**Core, C1 (M).** `UserResolver`, `LoginURL` and `LogoutURL` on `IridiumConfig`, honoured everywhere Iridium reads its
session cookie today. The CSRF token and anonymous IDs rotate when the resolved user changes. Details are in §7.

**Plugin (M):**
1. **`p.SignInWithLaravel[U auth.Authenticatable](opts ...SignInOption)`** forces the Web group and sets the three
   hooks.
   - **The resolver** calls `auth.ID(r.Context())` (which never panics [V]), then `auth.User[U]`, recovering that
     call's panic on a type mismatch.
   - **What it returns:**
     - the model itself, when `*U` implements `user.IUser`, so `ctx.UserAs[*models.User]()` keeps working;
     - otherwise a `User[U]` wrapper, whose `GetID` is `AuthIdentifier()`, any key type (Q5, resolved by #89's string IDs).
   - **Startup checks:**
     - `auth.Session[U]` is in the Web stack;
     - with `VerifiedEmail()`, `U` implements `MustVerifyEmail`;
     - with `UseAppLogin()`, a route named `login` exists (`urls.Has`), since without one Laravel answers guests with
       401 [R].
2. **The plugin's own sign-in page (the default; decided, Q7).** An app needs no login of its own.
   - **Where it lives:** at each panel's `/login`, as Laravel Web-group routes rather than raw ones. Laravel's router is
     an `http.ServeMux` underneath, so `GET /admin/login` wins over the `/admin/{path...}` mount
     [V `L/routing/table.go:98-116`].
   - **`GET`** renders a templ page from the plugin, styled with Iridium's assets to match Iridium's own login, and
     carrying Laravel's CSRF token. (Templ files in plugins are fine: the owner, 2026-12-09.)
   - **`POST`** is a Laravel handler, so unlike Iridium's raw routes it can write Laravel's session (F2). It:
     1. validates the form with Laravel;
     2. throttles with Laravel's `rate`, by email and IP;
     3. checks the password through the app's user provider;
     4. calls `auth.Login(r, &user, remember)`, as the spike's `/spike/laravel-login` route already does [V]. Since
        v0.6.0 that is `auth.LoginWithTwoFactor`, which has a user with two-factor authentication on enter a code on
        the app's page first;
     5. redirects to `?to=` if that is a local path under a mount, and otherwise to the panel.
   - **`LoginURL`** points here. With `NameAsLogin()`, the route is also named `login`, so Laravel's own
     `auth.Authenticate` middleware sends the app's guests there too.
   - Guests on htmx requests get an `HX-Redirect`, with `HX-Current-Url` as `to` (part of C1).
   - A signed-in Laravel user whom the resolver refuses gets a 403, not another trip to the sign-in page, which would
     loop.
3. **The app's own login (`UseAppLogin()`),** for apps that have one. A bounce route, `GET /_iridium/login?to=…`, sits
   outside the mounts, behind `auth.Authenticate{}`, and uses public API only [R auth §2]:
   1. Laravel remembers the bounce as the intended URL and sends the guest to `login`.
   2. The app's login handler ends with `auth.RedirectIntendedRoute`.
   3. The bounce redirects to `to`, but only if it is a local path under a mount.
4. **Logout.**
   - `LogoutURL` returns a `urls.TemporarySignedRoute` bound to the user's ID.
   - Its Laravel handler checks the signature and `auth.ID`, then calls `auth.Logout`. That rotates the remember token
     and invalidates the session [R].
5. **`VerifiedEmail()` option.** Unverified users count as guests. The sign-in page sends them to the app's
   `verification.notice` route, or tells them to verify their email if there is none. With `UseAppLogin()`, the bounce
   adds `auth.RequireVerifiedEmail{}`.
6. **Passwords** [R auth §6]:
   - The adapter is not a `PasswordHashUpdater`. Laravel signs the hash into each session, so a rehash signs the user
     out on their other devices. And if Laravel's bcrypt cost differs from Iridium's, each would keep rehashing the
     other's hashes.
   - Admin forms set passwords with `hash.Make`.
   - The signed-in user's own password is changed only in a Laravel handler.
7. **Throttling.**
   - The plugin's sign-in page throttles itself with Laravel's `rate`: `Attempt` before the password check, so
     attempts sent at once can't slip past the limit, and `Clear` after a sign-in, as Laravel's docs have done since
     laravel/go-framework#653. The key ignores case and accents. Those counts live in Laravel's cache, so they hold
     across servers. With `UseAppLogin()`, throttling is the app's login handler's job. `ConfirmPassword` counts the
     same way.
   - Since v0.6.0 `auth.Validate` counts attempts too, five a minute, and starts over after a right password. The page
     keeps a count of its own all the same: a user `Only` refuses would otherwise never reach the limit with the right
     password, which tells it from a wrong one. An IPv6 client counts as its /64 network, as in Laravel since v0.5.0.
   - Keep any group-wide `Throttle` middleware off Iridium's mounts, because htmx and SSE traffic would use up the
     allowance.
8. **The demo** switches to shared sign-in on the plugin's page, and drops Iridium's login page. The skeleton has no
   login of its own [V].

**Own-session mode (Bare group), kept as an option (Q8):**

9. `p.Users[U](users auth.Users[U], identifier func(*U) string)`: an `IUser` over Laravel's user provider, with lookups
   that take a context (needs C2) [S].
10. Iridium's login page returns the user to a local `?return=` path (C3).

**For the docs:**
- Laravel's 400-day remember-me cookie restores admin sessions too (Q6).
- `SESSION_LIFETIME` (120 minutes idle) replaces Iridium's 8-hour `SessionMaxAge` [R/D].
- Open SSE streams outlive a Laravel logout until the browser's next request to a panel, which ends them (Q9).
- Rotating `APP_KEY` signs everyone out of own-session mode, because Iridium has no equivalent of `APP_PREVIOUS_KEYS`
  [S].

**Fallback before C1.** An `AuthMiddleware` that resolves Laravel's user into `ctxkeys.User` is enough for a prototype.
It doesn't ship, though: outside the auth tier, and for the SSE stream's identity, Iridium still honours its own
session cookie.

**Done when** (all done, 2026-12-09):
- One sign-in serves both the app and the panels.
- After a Laravel logout, the next Iridium request is a guest.
- A new app gets sign-in without writing a login of its own.
- A guest's htmx request lands on the sign-in page and comes back to the same page.
- The CSRF token changes when the user does.
- In tests, `laraveltest`'s `ActingAs` signs a client in to Iridium as well.

**What building it turned up:**
- **Generic methods.** Go 1.27 has them, so `p.SignInWithLaravel[U]()` and `p.Users[U]()` are written as planned.
- **One app, several plugins.** The first registration installs Iridium's three hooks for the process. Each
  registration's mounts carry its own sign-in settings in the request's context, and the hooks apply those, so
  tests can use different options side by side. Sign-in tests still need a package of their own
  (`internal/signintest`, `internal/ownsessiontest`): a process's app either resolves users or keeps sessions.
- **Two options were added.** `Only(ability)` admits only the users a Laravel ability allows. A refused password
  fails like a wrong one, and a refused user already signed in to the app gets 403 with the form to switch
  accounts. `SignInLimit(rate.Limit)` replaces the default of 5 failures a minute; since Laravel v0.6.0, whose
  own limit always applies, it adds to it.
- **Startup checks.** `Register` returns an error for these mistakes: `VerifiedEmail` without `MustVerifyEmail`;
  `Only` for another user type; the Bare group; `NameAsLogin` with `UseAppLogin`; `Users` with
  `SignInWithLaravel`. A package can't see the final web stack, because the app's middleware applies after
  packages. So a missing `auth.Session[U]` shows on the first request, as a 500 whose error names the fix, and so
  does `UseAppLogin` without a `login` route.
- **Signed links cover the host.** Inside a request, Laravel signs links with the request's host, so the logout link
  works on any host the app answers to. A link made outside a request carries APP_URL's host.
- **Laravel's CSRF check passes same-origin requests.** A request whose `Sec-Fetch-Site` header is same-origin passes
  without a token. A refused request gets 403 and `X-CSRF-Error: token-mismatch`, not 419.
- **C3's return page comes from `r.RequestURI`.** `http.StripPrefix` leaves the request line alone, so the return page
  is the browser's own URL however the middleware is mounted. `?return=` is left off for the panel's root. Four
  existing Iridium tests now expect it in their redirects.

### Phase 3: authorization

Goal: Laravel policies decide what admins see and do. Effort: S–M. Needs no core change.

1. **Helpers** [R auth §4]:

   ```go
   func Allows[U any, A ~func(context.Context, *U) error](ctx ctxbase.CustomContext, ability A) bool
   func For[C ctxbase.CustomContext, U any, A ~func(context.Context, *U) error](ability A) func(C) bool
   func Record[T core.Model, U any, A ~func(context.Context, *U) error](ability func(*T) A) func(*ctxpanel.PanelPageRecord[T]) bool
   func Row[T core.Model, U any, A ~func(context.Context, *U) error](ability func(*T) A) func(*ctxtable.TableRowAction[T]) bool
   func Bulk[T core.Model, U any, A ~func(context.Context, *U) error](ability func(*T) A) func(*ctxtable.TableBulkAction[T]) bool
   ```

   - `Allows` passes `ctx.User()` and the request's context to `auth.Allows`, so it works in both sign-in modes.
   - Errors and panics count as denials, and are logged.
   - Usage: `edit.CanAccess(iridiumlaravel.Record(policies.UpdatePost))`.
2. **Where each ability goes:**

   | Ability | Iridium callback |
   |---|---|
   | viewAny | `CanAccess` on the resource or table page |
   | create | `CanAccess` on the form page |
   | view, update | `CanAccess` on the record page, through `Record` |
   | delete | `Can` on the record page's header action, or on the row action through `Row` |
   | bulk | `Can` on the bulk action, through `Bulk`. Its button stays visible, and the route refuses |

3. **Row visibility.**
   - With `laraveldriver`, use `WithQueryContext`.
   - On GORM, use a per-request `DriverFn` that returns a new `gormdriver.New[T]().WithGlobalQuery(...)`, because
     `WithGlobalQuery` changes its receiver [R].
   - Give the same driver to the model's tables, forms and actions.
4. **`ConfirmPassword[U]`.** A password field in an action's modal, checked with `hash.Check` and rate-limited per user.
   Remembering the confirmation for a while would need an Iridium cookie, since Laravel's session can't be written (F2)
   [S].
5. **C4, optional.** `CanAccessErr` keeps a denial's status, so `DenyAsNotFound` answers 404 rather than 403.

**Known costs and limits:**
- A row action's `Can` runs for every rendered row, so an ability that queries the database costs one query per row.
- Don't use Iridium's `gate` or `policy` packages: they are unsupported during the alpha [R `I/AGENTS.md`].

**Done when:** a Post policy in the demo (viewAny, update, delete) hides and refuses the right things, tested through
`iridiumtest`. Done, 2026-12-10, through the demo's own `laraveltest` client.

**What building it turned up:**
- **`Page` was added.** It is `For[*ctxpanel.PanelPage]`, the context of every `CanAccess` but a record page's, so the
  common case needs no type argument.
- **`Bulk` refuses an empty selection.** A bulk action's route can be posted with no IDs; its ability is about records,
  so with none there is nothing it allowed.
- **A field that isn't on the model works.** `ConfirmPassword` is an input named `current_password` on a form over
  any model: Iridium validates it, saves nothing from it, and doesn't echo the typed password back. It takes the
  hash from Iridium's `GetPasswordHash`, so it works in both sign-in modes.
- **Laravel's limiter keeps a lockout.** Once `rate.Hit` reaches a limit, `rate.Check` refuses even with a higher
  limit until the lockout ends.
- **Authorship needs no Iridium hook.** The demo's `Post.Creating` model hook takes `auth.ID(ctx)` as the author,
  since laraveldriver runs Laravel's hooks on the request's context. An edit keeps the author: the form's model
  starts from the stored record.
- **Row visibility** uses laraveldriver's `WithQueryContext` with a Laravel scope (`models.VisibleTo`). A record
  outside the scope answers 404, as `DenyAsNotFound` would.
- **C4 is not built.** Every denial answers 403, and the denial's message is not shown.

### Phase 4: live updates across processes

Goal: an open table refreshes whenever its records change. The change can come from an Iridium form, a Laravel handler,
a job or another server. Effort: M.

1. **Listeners** [R runtime §1]:

   ```go
   func Live[T any](feids ...string) []laravel.Listener                        // Created/Updated/Deleted[T] → UpdateByFEID(Prefix)
   func Track[T any](recordFEID string, key func(T) string) []laravel.Listener // → RecordChanged/RecordDeleted
   type Refresher interface{ IridiumRefresh() []string }                       // domain events, caught by one interface listener
   func Refresh(ctx context.Context, feids ...string) error                    // raw writes; sends after commit (db.AfterCommit)
   ```

   - Send through `ForPanel`; otherwise every panel's users receive the event.
   - Listeners return nil and report failures with `laravel.Report`. Laravel stops at a listener's first error, so this
     keeps the app's own listeners running.
   - `Live[T]` is opt-in for each model because of F6 (Q25). Busy models use `Refresh` instead.
2. **Core relay, C10.** Every broker send goes through the broker's unexported `send`, so one hook there also carries
   toasts and notifications:

   ```go
   type Envelope struct{ Content, Key string; UserID uint; SessionID *string; Panel string }
   func (b *Broker) Relay(fn func(Envelope)) // called for every local send
   func (b *Broker) Deliver(e Envelope)      // a message from another process; never relayed again
   func (b *Broker) Resync()                 // tells every stream to reload
   ```

3. **Transports in the plugin** (Q23):
   - **`RelayDatabase()`:**
     - an outbox table (a plugin migration);
     - polled about once a second by a tick that runs only on `HostServer`;
     - rows older than a minute are pruned;
     - it works anywhere the app has a database.
   - **`RelayRedis(connection)`:**
     - each process publishes with its own origin ID;
     - servers subscribe and skip their own origin;
     - after a reconnect they call `Resync`, because pub/sub loses the messages sent during one [R; D `L/docs/redis.md`].
   - Only serving processes subscribe or poll. Workers and commands only publish.
4. **Fallback before C10.** The plugin's own helpers (`Live`, `Track`, `Refresh`, the notification channel) publish
   *intents*, such as "refresh FEID x" or "toast user y", over the same transports, and serving processes apply them.
   Direct `sse.GlobalBroker` calls made in workers are still lost [S].
5. **Docs:** SSE streams count against Laravel's `SERVER_MAX_CONNECTIONS`, next to Iridium's own `Streams.Max`.

**Done when:**
- A job's `model.Update` refreshes a table open on the server.
- Two demo servers on one database see each other's changes.

Both done, 2026-12-10, in `demo/tests/e2e`, with real processes and a real event stream.

**What building it turned up:**
- **No intents were needed (item 4).** C10 was built first, so the plugin relays the broker's own messages: toasts and
  notifications from workers travel too.
- **One FEID syntax covers panels and prefixes.** An FEID holds only letters, digits, `-` and `_`, so `"/admin/posts"`
  scopes to a panel and `"posts-*"` names a prefix, in `Live`, `Track`, `Refresh` and a `Refresher`'s list, without
  `LiveIn`-style variants. Without a panel an update reaches every panel's signed-in streams.
- **Track leaves out Iridium's own updates.** An Iridium form already warns the other editors of a record it saves,
  with its own copy's ID so that copy ignores it. A plain warning from the same write would warn the editor who saved,
  so the plugin marks the requests it serves and `Track` skips updates made in them. Deletes are always sent: Iridium
  sends none.
- **One-off commands run no ticks.** The relay's buffer would die with them, so where `laravel.CurrentHost` reports no
  host, the plugin's own sends write at once; `Refresh(ctx)` writes what a command sent the broker directly.
- **A row whose ID was taken before another's can commit after it.** A poll reads 32 rows back from the last ID it
  saw and skips the ones it delivered; a server starts reading where the table ended at its first poll.
- **The relay coalesces refreshes** the way a stream's queue does, and keeps at most 1,000 waiting messages; past
  that it drops the oldest and the servers resync. A server whose last poll was over a minute ago resyncs too.
- **A row holds at most 100 messages and 65,535 bytes,** all that a text column holds on MySQL and MariaDB: about 60
  toasts, since each carries its HTML. A larger message goes in a row of its own. A database that refuses that row but
  takes another can't hold the message, so the relay drops and reports it, and the servers resync.
- **A row is JSON in ASCII,** with every other character escaped: a MySQL table that isn't in `utf8mb4` refuses an
  emoji, and the row would hold up every later one. A message too large that way goes in UTF-8, which can be a third of
  the size. Five of MySQL's character sets (`sjis`, `ucs2`, `utf16`, `utf16le`, `utf32`) take more than a byte for some
  of ASCII, so a full row doesn't fit there and still holds up the rest, unless the table is converted to `utf8mb4`.
- **Toasts and notifications sit in the table for a minute**, which the docs say.
- **`RelayRedis` is not built.** Q23 chose the outbox as the first transport, and it works wherever the app has a
  database. Redis can follow when an app needs lower latency: `Relay`, `Deliver` and `Resync` are all it needs.

### Phase 5: validation

Goal: Laravel's rules decide what an admin may submit, and their messages land on the right fields. Effort: M. Needs C5
and C6. Details in [`research/validation-files.md`](research/validation-files.md).

1. **Form level (primary, Q3).** `laravelrules.ValidateWith[M, F](opts...)` runs the app's own Laravel form struct `F`
   when the form is submitted:
   1. Copy `FormModel()` into `F` by Go field name, or through `Map(func(m *M, f *F))`.
   2. `Prepare` sets unexported fields, such as the record for `model.Unique[T]().Ignore(record)`.
   3. Build `Data` from the typed values, written in Laravel's text forms (RFC 3339, `2006-01-02`), not from
      Iridium's raw state.
   4. Run `validation.Validator{}.Validate(reqCtx, Input{Target: &f, Data: data})`.
   5. Map each error key to Iridium's path through `F`'s json tags, so `items.0.name` becomes `Items[0].Name`. Keys
      that match no field become a form-level message.

   Notes:
   - Only forms with `Rules() validation.Rules` work: `Rules(*web.Request)` needs Laravel's unexported resolver [R].
   - The `Authorize()` option calls the form's `Authorize`. It is off by default, because `Authorize` methods read the
     app's route parameters, which Iridium's routes don't have [R].
2. **Field level (secondary, for live feedback).** `Rules(rs ...validation.Rule) *rules.Rule`, and
   `Check[T](rs ...validation.Rule)` for `.ValidateFn` [R]:
   - Convert Iridium's values to the model field's type first; otherwise `Max(10)` on "5" counts characters.
   - Set `Path` to the snake_case column, because `model.Unique` and `Exists` read the column from it.
   - Cross-field rules, `Each` and `When` aren't supported: they panic outside `validation.For`.
3. **C6: `ctxrules.Context(ICtxRule) context.Context`**, so rules reach the request's context by contract. It works
   today by type-asserting `GetRequest()`, as core's i18n already does [R].
4. **Database rules** (`Unique`, `Exists`, `Password`) work in both route groups (F1). Only `auth.CurrentPassword` needs
   the Web group [R]. They run on submit only, because each live pass would query again (Q12).
5. **UI hints stay with Iridium.** Builder methods such as `.Required()` and `.MaxLength()` still give the hints, and
   Laravel is the authority on submit. Appendix B maps Laravel's rules to Iridium's builders.
6. **Messages.** Laravel's are English and name the field ("The title field is required."), while Iridium's are
   localised. Set Laravel's labels to match Iridium's (Q11).

**Done when:**
- The demo's Post form validates through a shared `StorePost` struct, including a `Unique` rule that ignores the record
  being edited.
- Each message lands on its field, and an error in a repeater lands on the right row.

Both done, 2026-12-10, in `demo/tests/feature/validation_test.go`.

**What building it turned up:**
- **C5's messages need a field to land on.** The hook returns `form.FieldErrors` keyed by Go path; Iridium puts each
  message on the field at that path, or the nearest field above it (a row's message on the row). Messages no field
  owns, and messages for fields Iridium already passed, stop the submit as a toast, so nothing fails silently.
- **`Data` only says what is present.** Laravel's rules read their values from the bound struct, so `ValidateWith`
  builds `Data` by encoding the struct as JSON: every field is present as the model has it, and numbers lose nothing.
- **Laravel takes no label map.** Its messages name a field by the form struct's `.Label(...)`, and a row's field by
  its key (`posts.1.title`) unless it has one. The demo's `StorePost` labels its fields as the panel does, which the
  docs advise; `Check` passes Iridium's label itself.
- **`Check` takes the field's name** (`Check[models.Post]("Title", ...)`): a rule's context doesn't say which field
  it checks. The name gives the Go type to read the value as, and the column `Unique` reads. A string-only `Rules`
  was dropped: every Iridium form has a model, so `Check` always applies.
- **`Check` can't hold database rules for submit (Q12).** Laravel's rules carry no mark that says they query, and a
  rule's context doesn't say whether the user is typing or submitting. Its docs send `Unique` and `Exists` to the form
  struct, where `ValidateWith` runs them on submit only.
- **`Authorize()` needs Laravel's request.** The plugin's mounts keep it in the context (`WebRequest`), and
  `WithWebRequest` puts it there for code that calls Iridium another way.
- **A form without a driver** (`form.New[Drafts](nil)`) validates the same way, which the Write page shows: its action
  writes the posts in one transaction.

### Phase 6: files

Goal: uploads land on the app's Laravel disks and display from them. Effort: M–L.

1. **`laravelfiles.Disk(name)`**, a `files.FilePondDriver` over `*storage.Disk` [R validation §6]:
   - It uses the disk's `WriteStream`, `Move` (server-side on S3), `Delete`, `Files` with `Stat`, and `ReadStream` with
     `http.ServeContent`.
   - IDs of the form `<uuid>.<ext>`, stored at `{dir}/{id}`, make each lookup a single operation.
   - Model columns hold the disk path, as Laravel apps do (Q13).
2. **Core, C7:**
   - `files.ContextBinder`: core binds the request's context at each driver call. Disks from `storage.Use` need it.
   - `files.FileStater`: a one-file lookup, instead of listing a whole directory on every render. That listing is an
     S3 LIST on every request.

   Fallback: disks built with `storage.New` in `Register`, which have no URL generator and no cancellation, and the
   listing cost stays.
3. **Showing files.** `ColumnURL[T]` and `DisplayURL[T]` choose the right URL for the disk:
   - `URL` for public disks;
   - `TemporaryURL` for private local disks;
   - for S3 when Iridium's CSP is on, a proxy route, `GET {mount}/files/{disk}/{key...}` (`web.DiskFile`, after an
     access check). Iridium's CSP fixes `img-src 'self' data:` today; C8 makes it configurable [R].
4. **Temporary uploads stay Iridium's** [R]:
   - On one server they live on local disk; with several servers, under a prefix on the target disk (Q4).
   - Sweep them with an `iridium:temp-sweep` tick on `HostServer`. C9 exports the one-shot sweep; without it the plugin
     copies about 20 lines.
   - Don't use Iridium's `StartJanitor`, and never start the sweep in `Register`.

**Done when:**
- The demo's Post has an image field stored on Laravel's `public` disk and shown in both the table and the form.
- Its temporary files are swept.
- The same works on S3, behind an environment flag in CI.

All three done, 2026-12-10: `demo/tests/feature/images_test.go`, `laravelfiles`' tests and the plugin's
`files_test.go`. The flag is `POST_IMAGES_DISK=s3`, with `AWS_BUCKET` and the rest for a real bucket.

**What building it turned up:**
- **Columns hold the file's name, not its whole disk path (Q13, changed).** Iridium's upload route refuses a file
  reference that isn't a single path segment, and its checks compare the record's value with that reference. So the
  column holds `<id>.<ext>`, and the path on the disk is the field's directory and that name:
  `laravelfiles.Path("posts", post.Image)`, which the demo's `Post.ImagePath()` wraps. Holding whole paths would need
  a core change to the upload route's checks; nothing else needed one.
- **Files are named as Laravel's `store` names them:** a random ID and the upload's extension. The original name is
  dropped: keeping it would take a second object per file.
- **C7 binds once per request.** Every use of a driver in a request goes through the resolved upload field, so core
  binds the request's context where the field resolves. Lookups (`files.StoredFiles`) replace the directory listings
  everywhere except `StorageMaxDirSize`, which needs the whole directory.
- **Uploads wait on Laravel's private `local` disk**, then move to the field's disk on save. `TempOn` names a disk the
  servers share; with S3 on both sides the move is a copy inside S3.
- **The file route is `/_iridium/files/{disk}/{path...}`, named `iridium.files`,** not `{mount}/files/...`, where a
  resource named "files" would collide. It serves only files `laravelfiles` named, on disks a driver uses, at signed
  links. Links last to the end of the next hour, so a page repeats them and browsers cache the files; inside a request
  Laravel signs with the request's host, so a link works on the host that served the page.
- **`URL` picks by the disk's config:** a public local disk's URL; a signed temporary URL for a private disk Laravel
  serves; a bucket's URL or a presigned one; and the file route for a local disk Laravel doesn't serve, and for buckets
  while Iridium's CSP is on. C8 is not needed.
- **S3 runs in every test run,** on `iridiumtest.NewFakeS3`: an in-memory bucket answering Laravel's S3 requests,
  exported so apps can test their own S3 disks.
- **The sweep tick (`iridium-temp-sweep`) runs hourly in servers** and sweeps Iridium's local temp directory and the
  drivers' temp disks. Iridium's `StartJanitor` isn't used. C9's sweep also removes emptied draft directories.
- **The file route and the sweep tick are registered once per Laravel app,** by whichever plugin registers first.
  Keyed on the plugin that built the process's Iridium app, a test process's later apps got neither.

### Phase 7: notifications, jobs, flags, cache

Effort: M. Needs Phase 4.

1. **Notifications** [R runtime §4]. Iridium's persisted centre is the inbox, because Laravel has no database channel
   [V `L/docs/notifications.md`]. `p.Notifications()`:
   - installs the centre in every process;
   - adds the `iridium_notifications` table to `migrations.All` (Q24);
   - registers a Laravel channel:

   ```go
   type Message struct{ Title, Description, Type string; Toast, Inbox bool }
   func NotificationChannel() notification.Channel // "iridium": routes any notifiable that is a user.IUser by its ID
   ```

   Deliveries run in workers, so toasts need Phase 4.
2. **Bulk actions on the queue** [R runtime §3]:

   ```go
   type Done struct{ UserID uint; Title string; Refresh []string }
   func DispatchBatch(ctx context.Context, name string, jobs []any, done Done) (queue.BatchID, error)
   func StartWorkflow(ctx context.Context, wf any, done Done) (workflow.RunID, error)
   func Progress(feids ...string) queue.Middleware
   ```

   - Jobs carry IDs, not models.
   - The action shows a "Queued N" toast.
   - On completion, `done.UserID` is notified and the FEIDs refresh (Q29).
3. **Flags and cache** (could):
   - `Active[V](r, flag)` for `Can` and `CanAccess`, not just `HiddenFn`.
   - `Cached[T](r, key, ttl, fn)` for widget data, because widget callbacks can't return errors.

**Done when:** a bulk "publish" in the demo runs as a batch. When it finishes, the admin gets an inbox notification and
a refreshed table.

Done, 2026-12-10: `demo/tests/feature/publish_test.go` and `internal/inboxtest`, whose app has the inbox (a process
serves one Iridium app).

**What building it turned up:**
- **The inbox needed a core hook, C15.** Iridium's `PersistedStore` takes no context, but Laravel's database is reached
  through one. C15 mirrors C7: `notification.StoreBinder` and `ContextBinder`, `notification.Bind`, which the panel's
  inbox routes, its bell and persisted actions call with the request's context, and
  `Notification.PersistContext(ctx, ...)`. Iridium's own `Persist` has no context and fails on the plugin's store, with
  an error that names `PersistContext`.
- **The table is the plugin's migration,** registered with `app.Migrations` as the relay's is, not added to the app's
  `migrations.All`. `Notifications()` must be on the plugin that builds the app.
- **`Message` validates itself** (Laravel calls `Validate` before sending or queueing): a title, a type Iridium knows,
  and the inbox, a toast or both. A notifiable whose `AuthIdentifier` isn't a number is skipped.
- **A recipient is known only by ID,** which is all the inbox and toasts read. Toasts render in the app's locale and
  position, not the user's: looking the user up would take a lookup per delivery.
- **Toasts go over the user's event stream, not the response,** including the "Publishing N posts" toast a bulk action
  sends; from a worker they need `RelayDatabase`.
- **`Done` has `Failed`,** the title for a failure; the default names the batch or workflow. The error itself stays
  out of the message: Laravel reports it.
- **Laravel's sync queue runs a batch inside `DispatchBatch`** and returns a failed job's error from it; the callbacks
  run either way. On a real queue nothing happens until a worker runs, and the callbacks travel with the batch: the
  plugin registers them with `app.Jobs`.
- **Workflows keep `Done` as a run attribute**, read back by listeners on `RunCompleted`, `RunFailed` and
  `RunCancelled`. Laravel's table holds an attribute to 255 characters, so a longer `Done` goes in the run's hidden
  context values, and the attribute says so: what a run's steps start inherits its context, but not its attributes.
- **A selection keeps only the rows the user can see:** the driver's scope drops the others from `ctx.Models`, so
  publishing another author's draft is a no-op, not a 403. Publishing their published post is refused.
- **The demo's `Done` has no `Refresh`:** `Live[Post]` refreshes the table as each post is saved.
- **Flags and the cache take Iridium's context.** `Active` turns errors and panics (an unregistered flag) into "off";
  `Feature[C]` is a gate. Laravel counts a request with no Laravel user as a guest's, so under `Users` the panels'
  flags need `ForGuests`. `Cached` is `cache.Remember` that reports errors and returns the zero value.

### Phase 8: logging, errors, tracing

Effort: S. Needs C11.

1. **Panics (C11).**
   - Core adds `middleware.OnPanic func(r *http.Request, value any, stack []byte)`, which Iridium's `Recovery` calls.
     The plugin sets it to `laravel.Report(r.Context(), &web.PanicError{…})`.
   - `sse.send`'s `log.Printf` goes through Iridium's logger, and so reaches the slog adapter.
2. **Tracing** (could). Laravel names every admin page's server span `GET /admin/{path...}`. Wrap the mux to start a
   child span named by Iridium's own pattern (`mux.Handler(r)`), skipping SSE.

Both done, 2026-12-10: `observe_test.go` and `network/middleware/panic_report_test.go` in core.

**What building it turned up:**
- **`OnPanic` is a setter, `middleware.OnPanic(report)`,** not a variable: it is read on every panic, so an atomic
  pointer keeps setting it race-free. A report replaces `Recovery`'s log line rather than adding to it, since Laravel's
  reporter logs the error itself; a report that panics is logged with the panic it was given.
- **Laravel's `AssertReported` sees the panic's value:** `web.PanicError` unwraps to it when it is an error.
- **`mux.Handler(r)` can't name a panel's pages.** A panel serves its pages from nested muxes, so Iridium's own mux
  knows only the panel's catch-all. The plugin already observes every pattern Iridium registers, nested ones included;
  a mux built from those names the request. A route the app registered on Iridium's mux itself, before the plugin
  observes it, is named by that mux. Without a recording span in the request (tracing off) nothing is matched.

### Phase 9: developer experience

Effort: M. Starts after Phase 1.

1. **`./app iridium:install`** (names: Q22):
   - writes `iridium/panels/app.go` and an admin panel, as `iridium init` does;
   - adds the package to `bootstrap/app.go` by editing its syntax tree, as `make:job` does;
   - copies the agent skill;
   - prints the next steps.
2. **`./app iridium:make-resource Post`:**
   - writes the four files `make:resource` writes;
   - adds the resource to the panel's items;
   - runs `go generate` on the new package.

   It needs C12 (the generator as a library), or else runs `go tool iridium make:resource`. That fallback needs the Go
   toolchain, which is fine for a development command.
3. **The `iridium-admin-panels` agent skill:** a `SKILL.md` plus a line in AGENTS.md, next to Laravel's skills in
   `.agents/skills/`. It covers resources, drivers, the sign-in modes, policies, live updates and testing, and points to
   Iridium's AGENTS.md.
4. **Route names on the mounts** (for example `iridium.admin`), so `urls.Route` can link to a panel.
5. **Demo end-to-end tests with Playwright.** Copy Iridium's setup, with one server, port and SQLite file per worker.
   They cover a live refresh from a Laravel write, a bulk action's toast, the inbox count and the login round trip.

All done, 2026-12-10: `internal/scaffold`, `commands_test.go`, `TestMountsAreNamedForLinks` and `demo/tests/e2e/*.spec.ts`.

**What building it turned up:**
- **`iridium:install` can't do an application's first install.** A package's commands exist only once the package is
  listed in `bootstrap/app.go`, and listing it needs the panels the install writes. A small command,
  `cmd/iridium-laravel`, does the first install through `go run`; `laravel iridium:install --skill` later brings the
  skill up to date after an upgrade, without touching the panels. Laravel's docs run commands as `laravel <command>`, so the plugin's messages do
  too.
- **The plugin writes its own resource templates, so C12 is not needed.** Iridium's `make:resource` writes a slice
  driver, which a Laravel application doesn't want; the plugin's templates use `laraveldriver` and run Iridium's
  alias generator through `go generate`, as Iridium's do. It writes two files and `go generate` a third, not four.
- **The install signs users in with Laravel only when it can.** `SignInWithLaravel[models.User]()` compiles only when
  `models.User` has `auth.Authenticatable`'s methods on its value; otherwise the install says what to add.
- **A mount named like the plugin's own routes gets no name.** A panel at `/files`, `/login` or `/logout` would take
  `iridium.files`, `iridium.login` or `iridium.logout`, which the plugin's routes already have.
- **One server per test, not per worker.** Resetting a running server's database would reset the relay table under
  the server's cursor, and its browsers would miss updates until the IDs caught up. A server migrates, seeds and starts in
  well under a second, so each test gets its own.
- **The specs share `demo/tests/e2e` with Phase 4's Go relay test**, with their own `package.json`; the demo's
  `go.mod` ignores `tests/e2e/node_modules`.
- **`scripts/check-serve.sh` stalled its body on `/admin/login`,** which since Phase 2 is the plugin's sign-in page, a
  Laravel route that Iridium's read timeout doesn't cover, so the check failed. It stalls on an Iridium form action now,
  cut off at 30 s. The sign-in page, like every Laravel route, waits on Laravel's server, which has no read timeout
  (§8, ask 10). It has one since v0.4.0, and the check stalls the sign-in form again.
- **Iridium's `core/iridium` tests can kill themselves under a full parallel run.** `serveInBackground`
  (`port_test.go`) sends its process a SIGTERM once something answers on the port it watches, and another test binary
  may be the one answering; with no handler registered the signal ends the binary ("signal: terminated"). The package
  passes on its own. The hooks don't touch it.

## 7. Iridium core changes

Every change here is framework-neutral, and each goes through an issue first (§2).

Every hook the plugin needs is in [goiridium/iridium#89](https://github.com/goiridium/iridium/pull/89), reworked
from these drafts, and [#90](https://github.com/goiridium/iridium/pull/90) builds on it. The table keeps each draft
and says where it went; the details below are the drafts as first written.

| # | Change | Size | Needed by | Now |
|---|---|---|---|---|
| C1 | External sign-in: `UserResolver`, `LoginURL` and `LogoutURL` on `IridiumConfig`; `ErrExternalAuth`; the CSRF token and anonymous IDs rotate when the resolved user changes | M | Phase 2 | #89, as `IridiumConfig.Guard` (`guard.Guard`: `User`, `LoginURL`, `Logout`) |
| C2 | `user.ContextLookup` (`GetByIDContext`, `GetByIdentifierContext`) and `SessionUserContext`; the four call sites pass the request's context | S | own-session mode without GORM | #89, as `user.Provider` (`FindByID(ctx, id)`, `FindByIdentifier`) for `sessionguard`; IDs are strings |
| C3 | The login page honours a local `?return=` | S | own-session mode | #89, through `LoginURL`'s `returnTo` |
| C4 | `CanAccessErr` keeps a denial's status | S | Phase 3 (optional) | #89's `auth.Response` (`Deny`, `DenyAsNotFound`, `DenyWithStatus`) |
| C5 | A form `Validate(fn)` hook and `FieldErrors`, run after `FormModel()` and before the action | S–M | Phase 5 | Dropped: field rules (C6), the form struct checked once per request, and `BeforeAction` |
| C6 | `ctxrules.Context(ICtxRule) context.Context` | S | Phase 5 | #89: rules get `*ctxform.Field` (`FieldPath()`), messages through `rules.Message` |
| C7 | `files.ContextBinder` and `files.FileStater` | M | Phase 6 | #89: `files.FilePondDriver` takes a context and an owner, `StatStorageFile` included |
| C8 | Configurable extra `img-src` sources in the CSP | S | Phase 6 (S3) | not needed: the plugin's file route |
| C9 | An exported one-shot `SweepTemp(olderThan)` | S | Phase 6 | #89 |
| C10 | `Broker.Relay`, `Deliver` and `Resync` | S | Phase 4 | #89, on the app's broker (`app.Broker()`), with `Close` |
| C11 | `middleware.OnPanic`; `sse.send` logs through `logger` | S | Phase 8 | #89, as `config.ErrorReporter` (callbacks' errors too; `report.Panic`) |
| C12 | Not needed. It was `make:resource`'s generator as a library; the plugin writes its own `laraveldriver` templates and runs the alias generator through `go generate` (Phase 9) | – | – | – |
| C13 | Dropped. It was a `ClientAddress` hook for login throttling behind `*` proxies; the plugin hands Iridium Laravel's client address instead (Phase 0, item 5) | – | – | – |
| C14 | A broker call that closes one user's streams | S | Q9 | waits on Q9 |
| C15 | `notification.StoreBinder`, `ContextBinder`, `Bind` and `Notification.PersistContext`; the inbox routes, the bell and persisted actions bind the request's context | S | Phase 7 | #89: the store's methods and `Persist(ctx, ...)` take the context |
| C16 | `ctxrules.PathOf` finds a field by its Go path, through layouts; `ctxrules.ErrNoField` | S | Phase 5 | Iridium v0.4.0-alpha.2 |

**C1 in detail** [R auth §1]:
- **`RequireUserAccount`, when a resolver is set:**
  - A user goes into `ctxkeys.User`.
  - A guest is sent to `LoginURL(r, page)`: by `HX-Redirect` for htmx requests, with `page` taken from
    `HX-Current-Url`.
  - A resolver error answers 500.
  - `<panel>/login` redirects to `LoginURL`.
- **The resolver replaces the session cookie.** `ctx.User()`, `SessionVars.User()` and the SSE identity check fall back
  to the resolver, and `<prefix>session` is never read while a resolver is set.
- **`LoginUser` and `LogoutUser`.** `LoginUser` returns `ErrExternalAuth`. `LogoutUser` clears Iridium's own state and
  redirects to `LogoutURL`.
- **Rotation on identity change.** Keep the user's ID next to the CSRF token. When it changes:
  - send a new token in `X-CSRF-Token`, which the client already picks up;
  - issue new anonymous and form-binding IDs;
  - clear the htmx session.
- **Risk:** missing one of the places that read `<prefix>session`: `cookie.go:195,242`, `context.go:71`,
  `session/session.go:29`, `require_authentication.go:65` and `refresh_session.go:53` [R].

## 8. Upstream Laravel asks

These are flagged only. The owner decides whether to raise them with Laravel.

1. A package-safe way to add `EncryptCookies` exceptions that survives an app's `m.Replace`.
2. A documented promise that standard handlers see the raw `Cookie` header (D7), or a way for them to read and write
   Laravel's session.
3. An exported intended-URL setter, and a user lookup through the app's `Users` provider.
4. A `db.From` that reports a missing scope instead of panicking, such as `db.Lookup(ctx) (*db.DB, bool)`.
5. Exported rule metadata (`Name`, `Params`), so Iridium's UI hints could come from Laravel's rules.
6. Exported relation writes that don't need the related type, which would remove `Saves[R]`.
7. A `Saved[T]` event without the row as it was before the save, so live updates don't make each save take a lock
   (F6).
8. An exported `RuleResolver`, for `Rules(*web.Request)` forms.
9. A public "server stopping" signal for packages. Not needed: `RegisterOnShutdown` holds up (Phase 0, item 3).
10. **Done in v0.4.0** (`SERVER_BODY_TIMEOUT`). A server read timeout, such as a `SERVER_READ_TIMEOUT` behind `http.Server.ReadTimeout`. Laravel's server sets
    none, and `SpoofMethods` reads up to 64 KiB of each form body before routing, so a stalled form holds its
    connection on every route (Phase 0, item 4). net/http lifts that timeout once a body has been read, so streams
    are unaffected.
11. A logger packages can use from `Register`, or a hook that runs once a process starts serving. The plugin holds
    Iridium's startup messages and logs them from a tick instead (Phase 0, item 6).

## 9. Decisions for the owner

**Decided** by the owner on 2026-12-09:

| # | Decision |
|---|---|
| Q1 | Shared sign-in goes through a resolver (C1), not the `LoginAs` call the spike proposed. `LoginAs` can't sign anyone out of Laravel |
| Q2 | Core hooks are welcome, decided one issue at a time. C1, C5, C7 and C10 matter most |
| Q3 | Validation runs the app's own Laravel form structs first (form-level `ValidateWith`); field-level helpers come second |
| Q4 | One server and local or public disks first; the relay and S3 right after |
| Q5 | Resolved: Iridium's user IDs are strings since #89, so the plugin's user ID is Laravel's `AuthIdentifier` as is, UUID and ULID keys included |
| Q7 | The plugin ships its own sign-in page, so apps don't have to write a login. Templ files in plugins are fine |
| Q19 | On 2026-12-16: a many-to-many field holds the related records, known by their IDs, as in `gormdriver`. Iridium has no field that picks them yet, so a form uses a repeater with a select of `ID`, or a select it fills and saves itself (README) |

**These have a default.** Work goes ahead with it unless the owner says otherwise:

| # | Question | Default |
|---|---|---|
| Q6 | Laravel's 400-day remember-me also restores admin sessions. Accept it, or force a fresh sign-in after N hours? | Accept, and document it |
| Q8 | Keep own-session mode? | Yes, as an option. Once Phase 2 lands, shared sign-in on the plugin's page becomes the default |
| Q9 | Must a Laravel logout close open streams at once (C14)? | No; the browser's next request to a panel ends them |
| Q10 | Rely on the raw `Cookie` header, with the `Except` list as a safeguard? | Yes, with the self-check |
| Q11 | Laravel's English messages next to Iridium's localised ones? | Accept, and match the labels |
| Q12 | Database rules on submit only? | Yes |
| Q13 | Model columns hold Laravel disk paths, or Iridium file IDs? | Disk paths, as Laravel apps do |
| Q14 | Register owned relation types (`Saves[R]`)? | Yes, and ask upstream (§8, item 6) |
| Q15 | Update with `model.Update` (changed columns) or `model.Save` (all columns)? | `model.Update` |
| Q16 | A Postgres upsert with an explicit ID doesn't advance the sequence. Advance it, or refuse? | Advance it, in the same transaction |
| Q17 | Bulk delete with one `model.Delete` per row (hooks and events)? | Yes; a fast delete by query as an opt-in |
| Q18 | Filters on relation fields through `WhereRelation`? | Not in v1 (gormdriver refuses them too) |
| Q20 | GORM off by default in the next plugin release? This breaks the spike's demo | Yes, while pre-1.0 |
| Q21 | A search-engine mode for tables? | Later |
| Q22 | Command names: `iridium:make-resource` (Laravel's package-prefix rule) or `make:iridium-resource`? | `iridium:make-resource` |
| Q23 | First relay transport: the database outbox, or Redis? | The outbox |
| Q24 | Notifications table: `iridium_notifications`, or GORM's default `database_notifications`? | `iridium_notifications` |
| Q25 | Live updates per model by hand (`Live[T]`), or generated by the make command? | By hand |
| Q26 | Staging maps to production, so its cookies are Secure. Does any staging site run on plain HTTP? | Assume not; `Config().CookieSecure` overrides |
| Q27 | Environment variables for Iridium's locale and time zone? | No; set them in code (Laravel has neither) |
| Q28 | Iridium tests on a SQLite file until Phase 1 lands? | Yes |
| Q29 | Progress UI: a live "tasks" table, or notifications at start and finish? | Notifications |

## 10. Risks

| Risk | Mitigation |
|---|---|
| Laravel for Go is pre-1.0, so each release can break the plugin (F12) | Pin exact versions; run scheduled CI against Laravel's newest release; upgrade with `docs/upgrade.md` and the `upgrading-laravel-go` skill |
| Iridium is alpha, so core changes may be refused or reshaped | Every core change has a fallback (§7) |
| The plugin relies on two things Laravel's code does but its docs don't promise: the raw `Cookie` header reaching a standard handler (D7), and the app scope on that handler's request (F1). The second is implied: `L/docs/handlers.md` puts standard handlers behind `auth.Authenticate`. Running after middleware (F2) is documented, in `WrapHandler` | Tests that pin each one, so an upgrade that changes them fails CI; upstream asks §8, items 1–2 |
| drivertest isn't public API | Pin it; ask the owner to keep it stable or make it public |
| One Iridium app per process (F7) | Document it; tests that touch Iridium don't run in parallel |
| Open redirects through `?to=` and `?return=` | Accept only local paths under a mount, with tests |
| Query cost: `Can` on every row, database rules on every pass, `Updated[T]` listeners locking each save, S3 listings | Document it; database rules on submit only; `Live[T]` opt-in; `FileStater` (C7) |
| SSE streams count against `SERVER_MAX_CONNECTIONS` | Document it, alongside Iridium's `Streams.Max` |
| Two SQLite pools while GORM is on | Phase 0, item 8; then GORM opt-in in Phase 1 |

## 11. Test plan

- **Unit, in the root package:**
  - existing tests: mount paths, key derivation, missing settings;
  - new: environment mapping, the settings bridge, cookie names.
- **Package tests, with `laraveltest` and `iridiumtest` (`New`, `SignIn`, `CSRF`):**
  - calling `Register` twice declares the same routes;
  - every mount answers;
  - Web group: cookies survive `EncryptCookies`, `/static` skips the session, and Iridium's CSRF check holds;
  - sign-in: the resolver, the bounce, the signed logout and CSRF rotation;
  - the authorization helpers;
  - validation path mapping;
  - the notification channel.
- **Driver conformance:** the drivertest suites on SQLite, plus Postgres in CI with a service container.
- **Process tests, against the built demo binary (`scripts/check-serve.sh`):**
  - `./app list` shows none of Iridium's notices, and the server logs them once;
  - a stream outlives 30 s;
  - a form that stops arriving is cut off by Laravel's `SERVER_BODY_TIMEOUT`;
  - SIGTERM with an open stream exits within 2 s;
  - later: a worker's change reaches the server through the relay.
- **The build opens no connection:** a package test builds Iridium in a child process, on a Postgres URL naming a
  local listener that counts connections.
- **End to end, with Playwright on the demo:** a live refresh, a bulk action's toast, the inbox count and the login
  round trip.
- Everything runs with `-race`.

## 12. Release and compatibility

- **Versions.**
  - Tag `v0.1.0-alpha.1` after Phase 0, and ship each later phase as the next alpha.
  - Stay below v1 while Laravel for Go and Iridium do.
- **Compatibility.** The README carries a table matching each plugin version to its `go.laravel.com` and Iridium
  versions. A weekly CI job builds and tests against the newest releases of both, so breaks show up before users hit
  them.
- **Breaking changes.** The plugin keeps its own MIGRATING.md for them, in Iridium's format.
- **The demo** stays the stock skeleton plus the plugin. Upgrading it with Laravel's upgrade skill then exercises the
  same path users take.

## 13. Corrections to the research reports

Where the reports in `research/` say otherwise, this plan is right:

1. **Route timeout.** Runtime §7 and §11 assume Laravel's route timeout covers Iridium's paths, and suggest lifting it
   only for SSE. It never applies to a raw handler (D4). The real gap is the opposite: there is no deadline at all.
2. **Stop hook.** Runtime §11 says packages get no stop hook, and proposes a signal watcher. `RegisterOnShutdown`, on the
   server found in the request's context, is simpler (Phase 0, item 3), and it held up: no watcher is needed.
3. **Where to build.** Runtime §11 builds Iridium in the routes callback. This plan builds on `Register`'s first call
   instead, so the build's error can be returned. Both run in every process (F3).
4. **SQLite parameters.** The data driver report (§8) suggests copying Laravel's SQLite parameters into the plugin's
   DSN. Opening the pool through Laravel's own driver gets them all without copying (Phase 0, item 8).
5. **Cookie settings.** Runtime §7 copies Laravel's session cookie path, domain, SameSite and HttpOnly into Iridium.
   That would weaken Iridium's stricter defaults, and a non-root `SESSION_PATH` would hide Iridium's cookies from its
   own paths. The plugin leaves them alone (Phase 0, item 5).
6. **Proxies.** Runtime §7 copies `m.Proxies` into `TrustedProxies`, which can't express `*` without C13. Handing
   Iridium Laravel's client address covers every case, and C13 is dropped (Phase 0, item 5).
7. **Log overrides.** Runtime §5 says `LOG_LEVEL` overrides are keyed by package prefix. Laravel matches the caller's
   whole import path, or its trailing segments [V `L/log.go:517-527`], so the override for Iridium is
   `iridium/core/logger=debug` (Phase 0, item 6).

## Appendix A: the plugin's API, as built

As of 2026-12-10, every phase done (`go doc` has the details):

```go
package iridiumlaravel

func New(build Builder) *Plugin
func (p *Plugin) Config() *iconfig.IridiumConfig
func (p *Plugin) InGroup(g Group) *Plugin // Bare (default) or Web
func (p *Plugin) Without(m ...web.Middleware) *Plugin
func (p *Plugin) Favicon() *Plugin
func (p *Plugin) WithGORM(opts ...GORMOption) *Plugin                                                 // Phase 1; GORMDialector
func (p *Plugin) SignInWithLaravel[U auth.Authenticatable](opts ...SignInOption) *Plugin              // Phase 2, C1
func (p *Plugin) Users[U auth.Authenticatable](users auth.Users[U], identifier func(*U) string) *Plugin // own session, C2
func (p *Plugin) RelayDatabase() *Plugin                                                              // Phase 4, C10
func (p *Plugin) Notifications() *Plugin                                                              // Phase 7, C15
func (p *Plugin) App() *iridium.IridiumApp
func (p *Plugin) DB() *gorm.DB // Iridium's GORM pool; nil without GORM
func (p *Plugin) Mounts() []string
func CookieNames(cfg *iconfig.IridiumConfig) []string // Phase 0
func WebRequest(ctx context.Context) (*web.Request, bool)

// Phase 2: UseAppLogin, Only, VerifiedEmail, NameAsLogin, SignInLimit; User[U]
// Phase 3: Allows, For, Page, Record, Row, Bulk, ConfirmPassword
// Phase 4: Live, Track, Refresher, Refresh
// Phase 7: Message, NotificationChannel, NotificationsTable, Done, DispatchBatch, StartWorkflow, Progress,
//          Active, Feature, Cached
// Phase 9: the commands iridium:install and iridium:make-resource; route names iridium.<path> on the mounts
```

Subpackages: `laraveldriver` (Phase 1), `laravelrules` (Phase 5: `ValidateWith`, `Map`, `Prepare`, `Authorize`,
`Check`), `laravelfiles` (Phase 6: `Disk`, `TempOn`, `Path`, `ColumnURL`, `DisplayURL`, `Serve`, `Sweep`) and
`iridiumtest` (`New`, `NewFakeS3`). The relay's and the inbox's migrations are the plugin's own, registered by
`RelayDatabase` and `Notifications`; `RelayRedis` isn't built. `cmd/iridium-laravel` does an application's first
install.

Since 2026-12-16, on `go.laravel.com` v0.4.0, two ready-made admin pages: `resources/failed_job_resource` (`New`,
`ShowPayload`, `Live`) and `resources/workflow_run_resource` (`New`, `Workflows`, `ShowData`). Each is a package of its
own, so an app compiles only the ones it adds to a panel.

## Appendix B: Laravel rules and their Iridium counterparts

Condensed from [`research/validation-files.md`](research/validation-files.md) §2, which gives the file references.

- "Either" means the two behave the same, so the Iridium builder alone will do.
- "Laravel" means Iridium has no faithful equivalent.

| Laravel rule | Iridium builder | Run with |
|---|---|---|
| `Required` | `.Required()` | either: whitespace-only fails in both |
| `Min`, `Max`, `Between`, `Size` on text | `.MinLength`, `.MaxLength`, `.Length` | either: both count runes |
| the same on numbers | `.Number()` or `.Integer()`, with `.MinValue`, `.MaxValue` | either |
| the same on lists | `rules.ArrayCount`, `ArrayMinCount`, `ArrayMaxCount` | either |
| `Max` on files (KB) | `.FileRules(rules.MaxFileSize(kb*1024))` | Iridium; note bytes, not KB |
| `Numeric`, `Integer` | `.Number()`, `.Integer()` | either |
| `Decimal`, `DecimalBetween` | `rules.Decimals(max)`, maximum places only | Laravel when there is a minimum |
| `MultipleOf` | `.NumericStep(n)`, which counts from the minimum | either |
| `GT`, `GTE`, `LT`, `LTE`, `Different`, `Confirmed` against another field | none | Laravel, form level |
| `Digits` | `rules.Digits` | either; `DigitsBetween` and the like: Laravel |
| `Alpha`, `AlphaNum`, `AlphaDash` | ASCII-only in Iridium | Laravel (it accepts Unicode letters) |
| `In`, `NotIn` | select or radio options, `rules.In` | either; enums as text |
| `Email` | `.Email()` for the input type | Laravel (it differs on Unicode, international domains and IP literals) |
| `URL`, `Regex` | `.URL()`, `rules.Regex` (`.Pattern()` matches the whole value) | either |
| `IPv4`, `IPv6`, `UUID`, `ULID`, `Base64`, `Timezone` | none | Laravel |
| `Date`, `After`, `Before` against constants | a time field with `.MinDate`, `.MaxDate` and `.DateAfter` | either; against another field: form level |
| `File`, `Image`, `Mimes`, `Extensions` | `.FileRules(rules.AllowedMIMETypes, AllowedExtensions)` | Iridium, which checks the content type on upload |
| `Unique`, `Exists` | none | Laravel, through the field helper or at form level |
| `Password`, `CurrentPassword` | `.Password()` for the input type | Laravel; `CurrentPassword` needs the Web group |
| `Filled`, `Present`, `Missing`, `When`, `Each` | `RequiredFn`, `rules.Conditional` in part | Laravel, form level |
