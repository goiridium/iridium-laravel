# Iridium for Laravel (Go)

Serves [Iridium](https://goiridium.dev) admin panels inside a [Laravel for Go](https://github.com/laravel/go-framework)
app, as a Laravel package. Iridium core does not import Laravel; this module imports both.

Status: every phase of [the plan](INTEGRATION-PLAN.md) (0–9) is built, against `go.laravel.com v0.7.0` and
Iridium `v0.4.1-alpha.3`, whose [core changes](#iridium-core-changes) the plugin needs. Like Iridium, it is in alpha.

## Install

```sh
go get github.com/goiridium/iridium-laravel
go run github.com/goiridium/iridium-laravel/cmd/iridium-laravel install
go mod tidy
laravel iridium:make-resource Post
laravel serve   # then open /admin
```

`install` writes an admin panel at `/admin` (`iridium/panels`) with a user menu to log out, lists the plugin in
`bootstrap/app.go` by editing its syntax tree, and adds what a [coding agent](#building-with-agents) needs. When
`models.User` is a Laravel user (it has `auth.Authenticatable`'s methods), the panels sign users in with Laravel's
session. Every user who can sign in to the app can then open the panel: [`Only`](#signing-in) limits who may. `install`
keeps files that are there; `--force` writes them again. After upgrading the plugin, `laravel migrate` brings its own
tables up to date, and `laravel iridium:install --skill` writes the agents' files again and changes nothing else.

`iridium:make-resource Post` writes `iridium/resources/post_resource` (a table, forms and pages on
[`laraveldriver`](#models)), adds it to the admin panel's items, and runs `go generate` for the typed helpers Iridium's
alias generator writes (`--no-generate` leaves that to you). The table, forms and view page start with the model's
fields: strings and numbers as inputs, bools as switches, and times, keys and pointers shown but not edited. It leaves
out fields named like secrets (`Password`, `Token`, `Secret`), `json:"-"` fields, slices and relations. Saving a new
record goes back to the table, and saving an edit to the record's page.

By hand, the plugin is a package in `bootstrap/app.go`:

```go
var admin = iridiumlaravel.New(panels.NewAdminApp).SignInWithLaravel[models.User]()

laravel.Options{
	// ...
	Packages: []laravel.Package{admin},
}

// iridium/panels/app.go
func NewAdminApp(mux *http.ServeMux, cfg *config.IridiumConfig) (*iridium.IridiumApp, error) {
	app, err := iridium.NewApp(cfg)
	if err != nil {
		return nil, err
	}
	return app.RegisterPanels(NewAdminPanel(mux)), nil
}
```

## Building with agents

[AGENTS.md](AGENTS.md) takes a coding agent from an empty folder to a Laravel app with a gated, tested panel. To start
an app with one, give it the file's address:

> Read https://raw.githubusercontent.com/goiridium/iridium-laravel/main/AGENTS.md, then build a Laravel app with an
> admin panel for orders and customers.

`install` writes the same guide into the app as `iridium-laravel-agents.md`, and the `iridium-admin-panels` skill, with
every option of the plugin, into `.agents/skills/`. The app's `AGENTS.md` names both, so an agent working there finds
them.

## What the plugin does

Laravel registers its packages in every process: the server, workers, each command, and once more inside
`laravel.Migrations`. The plugin serves one Iridium app per process: the first `Register` builds it and every
`Register` mounts it.

Building:

1. fills in the Iridium settings the app left at their defaults, from Laravel's: `AppKey` and `AppEncryptionKey`
   (HKDF from `APP_KEY`, separate keys), `APP_NAME`, `APP_LOCALE`, the environment (Iridium's `config.ParseEnv`:
   `local` → development, `testing` → test, `staging` → staging, anything else → production), UTC, storage paths under
   Laravel's base path, and the log level. Cookie settings stay Iridium's, which are stricter than Laravel's;
2. with `WithGORM()` only, for panels still on Iridium's `gormdriver`: opens GORM on `DATABASE_URL` without
   connecting, through Laravel's own driver (SQLite or Postgres) so both pools share Laravel's settings; the
   builder passes `plugin.DB()` to `gormdriver.New`. Other databases need `WithGORM(iridiumlaravel.GORMDialector(...))`. Panels on
   [`laraveldriver`](#models) use Laravel's own pool;
3. calls the builder, then `Initialize`s Iridium on a mux of its own, watching the patterns it registers.

Mounting puts those patterns on Laravel's router (`/admin`, `/admin/{path...}`, `/static/assets/{path...}`,
`/static/registered/{path...}`):

- The routes are Bare by default; `SignInWithLaravel` and `InGroup(iridiumlaravel.Web)` put them in the Web group,
  with Laravel's session and signed-in user. Laravel's CSRF check is skipped there (Iridium has its own), and
  `Without(...)` skips more of the Web group's middleware. `/static/...` stays Bare either way.
- Each mount of a top-level path has a route name, so `urls.Route(ctx, "iridium.admin")` links to the panel at
  `/admin`.
- Iridium's cookies are added to `EncryptCookies.Except`, so Laravel neither drops nor encrypts them.
- Laravel's body limits become Iridium's own caps: 10 MiB, and `MaxMultiPartFormSizeBytes` for uploads.
- A request's whole body must arrive within Iridium's read timeout (30 s by default). Laravel's own limit,
  `SERVER_BODY_TIMEOUT`, ends a body that stops arriving for 60 s, and covers forms before routing. Event streams get
  no timeout.
- Iridium sees the visitor's address as Laravel works it out from its trusted proxies.
- Stopping the server closes Iridium's event streams, so an open admin tab doesn't hold up the stop.
- `/favicon.ico` is mounted only with `.Favicon()`, so Laravel's `public/favicon.ico` stays served.

In an Iridium callback, `ctx.GetRequest().Context()` is the Laravel request's context: pass it to `model`, `db`,
`queue` and `storage`. `iridiumlaravel.WebRequest(ctx)` gives the `*web.Request` itself, for Laravel APIs that take
one.

An app that replaces `EncryptCookies` keeps Iridium's cookies in its exceptions:

```go
m.Web.Replace(middleware.EncryptCookies{Except: iridiumlaravel.CookieNames(admin.Config())})
```

## Signing in

`SignInWithLaravel[models.User]()` shares Laravel's sign-in: whoever `auth.Session[U]` (in the web middleware) has
signed in is the panels' user, and Iridium keeps no session of its own. A Laravel logout, a changed password or a user
the app's `Users` provider no longer finds counts on the next request. The plugin serves a sign-in page at each panel's
`/login`, throttled with Laravel's rate limiter, and the user menu's "Log out" ends the Laravel session through a
signed link. Its options:

- `UseAppLogin()` signs users in on the app's own `login` route instead, returning them to their page.
- `Only(ability)` admits only the users a Laravel ability allows, such as admins.
- `VerifiedEmail()` admits only users who verified their email address.
- `NameAsLogin()` names the first panel's sign-in page `login`, so the app's own pages sign in there too.
- `SignInLimit(rate.PerHour(n))` limits the failed sign-ins an email address may have from one network, on top of
  Laravel's own five a minute, which the app's logins count towards too.

The page's "Remember me" is Laravel's: its cookie signs the user back in, to the app and the panels alike, for 400
days. `auth.Session[models.User]{RememberFor: 30 * 24 * time.Hour}` shortens that.

A user who turned on Laravel's [two-factor authentication](https://laravel.com/go/docs/two-factor-authentication)
enters their password on the panel's page and their code on the app's own, which Laravel requires: the route named
`two-factor.challenge`. Its handler ends with `auth.RedirectIntendedRoute`, as in Laravel's docs, and so returns them to
the panel. When a challenge expires, the docs' handler sends the user to the route named `login`, so an app without a
login of its own needs `NameAsLogin()`. The sign-in page shows the `status` message Laravel leaves for it.

The page is in the request's [language](https://laravel.com/go/docs/localization): its labels where Iridium has that
language, and its messages, most of them Laravel's own, as the app's `lang` files translate them.

The page dispatches the events Laravel's own `auth.Attempt` does, so an app that listens for
`auth.LoginFailed[models.User]` or `auth.LoginThrottled` hears of sign-ins on a panel too. `LoginFailed` names the user
only when the password was right and the panels turned them away; for a wrong password its `User` is nil, even if the
account exists.

When `*models.User` implements Iridium's `user.IUser`, `ctx.UserAs[*models.User]()` gives the Laravel user in Iridium's
callbacks; otherwise it is a `*iridiumlaravel.User[models.User]`.

Laravel's request guards sign users in to the panels too. An app behind a proxy that does single sign-on, say, can
take the proxy's user, and fall back to the session and the sign-in page for everyone else:

```go
m.Web.Append(auth.Session[models.User]{}, auth.Via(proxy.User).OrSession().Optional())
```

`proxy.User` must make sure the proxy sent the request, or whoever sets its header signs in as anyone they like. `Only`
and `VerifiedEmail` apply to these users as well. "Log out" can end only a Laravel session, so point such an app's user
menu at the proxy's own sign-out page instead.

`Users(users)` keeps Iridium's own sign-in and sessions, in the Bare group, for Laravel's users: signing in
to the panels doesn't sign in to the app. Iridium's sign-in asks for a password only, so it refuses users who turned on
two-factor authentication, as it does a wrong password, and the log says why.

## Authorization

Gate with Laravel abilities, such as the app's policies:

```go
ListPage(...).Authorize(iridiumlaravel.Page(policies.ViewAnyPost()))
EditPage(...).Authorize(iridiumlaravel.Record(policies.UpdatePost))
RowAction("Delete").Authorize(iridiumlaravel.Row(policies.DeletePost))
BulkAction("Publish").Authorize(iridiumlaravel.Bulk(policies.UpdatePost)) // every selected row must pass
```

Each answers with Iridium's `auth.Response`, keeping the denial's message and status: Laravel's `auth.Deny` is a 403,
`auth.DenyAsNotFound` a 404, and `auth.DenyWithStatus` its own status. An ability that fails (an error or a panic)
is the check's error: Iridium fails the request with it, and never allows it.

`For[C](ability)` fits any other callback, and `Allows(ctx, ability)` checks inline, returning `(auth.Response, error)`
as the checks do. `ConfirmPassword[T]()` is a
field for an action's modal form that accepts only the user's own password, checked with Laravel's `hash.Check` and
throttled in Laravel's cache, so a destructive action can ask for it first.

## Models

`laraveldriver` is an Iridium driver on Laravel's ORM (`go.laravel.com/model`). A panel's tables and forms then use
the app's own pool and transactions, and its models' hooks, events and scopes:

```go
posts := laraveldriver.New[models.Post]().
	WithQuery(models.Published).
	Saves[models.Comment]("Comments")

post_resource.New(posts)
```

`WithQuery` takes a Laravel scope, and every read, update and delete stays within it; `WithQueryContext` builds the
scope from the request, for example from `models.CurrentUser(ctx)`. `Saves` registers a relationship the post's form
edits.

- A model is a Laravel model: a struct with an `ID` field, whose relationships are `model`-tagged fields, with or
  without the `model.Model` embed. Iridium's names map to Laravel's: the field `CountryCode` is the column `country_code`, and `Author.Name` loads `author`.
- Queries run on the database the context carries: on a request, the app's, which Laravel sets on every request.
  `On(conn)` binds the driver for code outside one, and still joins a transaction the context carries.
- Filters, search and sorts on columns work as `gormdriver`'s do: a filter compares a field in its own type, and the
  search matches the rows where any searched column holds the text, ignoring case, with `%` and `_` taken literally.
  A field through a relationship needs a Laravel query of its own (`WithFilter`, `WithSearch`, `WithSort`); without
  one it is an error, as is an unknown name.
- Writes go through `model.Create`, `model.Update` (the columns that changed) and `model.Delete`, one transaction
  per call, so hooks and events run. An update or delete outside the driver's scopes is `driver.ErrNotFound`, and so
  is an edit that would move a record out of them. `WithFastDelete()` deletes with one statement instead, without
  hooks or events.
- Relationships are saved only when registered with `Saves`. An edit that names one that isn't registered leaves it
  alone, with one warning in the log.
- A form's list is the whole list: a has_many row that is gone from it is deleted, and a many-to-many record unlinked.
  So a form that edits a relationship and has its own `FillModel` must read the relationship there. If no list was
  read at all, the rows and links stay as they are, as long as the model embeds `model.Model`, which remembers what
  was read.
- On Postgres, an upsert that creates a record with its own ID moves the key's sequence past it.

### Many-to-many

`Saves` links a post to the tags its list holds, by their IDs. It never creates or changes the tags themselves:

```go
posts := laraveldriver.New[models.Post]().Saves[models.Tag]("Tags", visibleTags)

// visibleTags keeps the tags the signed-in user may see.
func visibleTags(ctx context.Context, q *model.Builder[models.Tag]) *model.Builder[models.Tag] {
	return q.Scope(models.TagsFor(models.CurrentUser(ctx)))
}
```

- Saving adds the join rows that are missing and deletes those that are gone. The others aren't written, so their
  extra columns keep their values; a new row gets the table's defaults.
- The scope is optional. With one, the panel's tables and forms hold only the tags it keeps, a user can't link any
  other, and the links to the others stay when they save. Without one, users can link any tag that exists.
- A refused link (a tag that doesn't exist, or that the scope leaves out) is `driver.ErrNotFound`, and the whole save is
  rolled back.
- A change of links alone fires no model event, so `Live` doesn't see it: `iridiumlaravel.Refresh(ctx, "posts")`
  refreshes a table that shows the tags.

Iridium has no field that picks related records yet. A repeater works with the `ctx.Save()` of any form. Each tag is a
row, and to swap one a user removes its row and adds another:

```go
FormRepeater("Tags").Deletable().Schema(
	FormSelect("ID").Label("Tag").Required().OptionsFn(tagOptions), // offers the tags visibleTags keeps
)
```

A single select of several tags is a field of the form's own, which fills it and saves what it holds. The links are
then a second save, so the post's other fields are already saved if it fails:

```go
Form(d).Schema(
	FormSelect("TagIDs").Label("Tags").Multiple().Nullable().OptionsFn(tagOptions).
		Relationship(field.Relationship{Name: "Tags"}), // reads the post with its tags, for FillState
).FillState(func(ctx *ctxform.FormSubmit[models.Post]) error {
	post, err := ctx.Record()
	if err != nil || post == nil { // nil on a create form
		return err
	}
	ids := make([]string, len(post.Tags))
	for i, tag := range post.Tags {
		ids[i] = strconv.FormatInt(tag.ID, 10)
	}
	return ctx.SetStateValue("TagIDs", formstate.Present(ids...))
}).Action(func(ctx *ctxform.FormSubmit[models.Post]) error {
	picked, _ := ctx.State().Get("TagIDs")
	post, err := ctx.Save()
	if err != nil {
		return err
	}
	post.Tags = nil
	for _, id := range picked.Values() {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil { // "" when none is picked
			post.Tags = append(post.Tags, models.Tag{ID: n})
		}
	}
	_, err = ctx.Driver.Update(driver.WithRelations(ctx.GetRequest().Context(), "Tags"), post)
	return err
})
```

## Validation

A form runs the same rules as the Laravel handler, from the handler's form struct (`laravelrules`):

```go
var storePost = laravelrules.For[models.Post, posts.StorePost](laravelrules.Prepare(editing))

Form(d).BeforeAction(storePost.Rest).Schema(
	FormInput("Title").Rules(storePost.Rule()),
	FormTextArea("Body").Rules(storePost.Rule()),
)
```

The submitted values are read into the model by Go path, each decoded by the Iridium field there
(`ctxrules.Value`: a time in the field's zone), copied into the form struct field by field of the same Go
name, and Laravel's validator runs its `Rules`. Each field's `Rule` shows the messages for its own Go path
(`items.1.name` is `Items[1].Name`). A submit runs every rule once, however many fields ask. On a form with live
fields, a change to one checks the fields the user has changed so far, and runs only their rules: another field's
`Unique` doesn't query each time. `Rest`, run before the action, halts the submit with the messages no field showed.

`Map` fills fields whose names differ, `Prepare` sets what the rules need besides the values (such as the record an
edit saves, so `Unique` ignores it), and `Authorize` runs the form struct's authorization, in `Rest` only. One field's
rules, without a form struct, are `FormInput("Title").Rules(laravelrules.Check[models.Post]("Title", rule.Max(255)))`.

## Files

`laravelfiles` stores Iridium's uploads on Laravel's disks, `s3` included:

```go
images := laravelfiles.Disk("public")
FormFileUpload("Image", images).Path("posts")
ImageColumn("Image").StateFn(laravelfiles.ColumnURL[models.Post](images, "posts"))
```

The column holds the file's name; its path on the disk is `laravelfiles.Path("posts", name)`. A file's URL is the
disk's own (public, signed or presigned) or, for a disk Laravel doesn't serve, the plugin's signed file route
(`iridium.files`). Uploads wait on Laravel's `local` disk, or on a disk several servers share with `TempOn("s3")`, and
an hourly tick deletes the abandoned ones.

## Live updates

```go
// listeners/listeners.go
var All = slices.Concat(
	[]laravel.Listener{laravel.Listen(HandleExample)},
	// Refresh Table(d).ID("posts").Live() whenever a post is saved or deleted.
	iridiumlaravel.Live[models.Post]("posts"),
	// Warn forms editing a post (Form(d).ID("post").WarnOnRecordChange()) that it changed.
	iridiumlaravel.Track[models.Post]("post", func(p models.Post) string { return strconv.FormatInt(p.ID, 10) }),
)
```

`Live` and `Track` listen for Laravel's model events in whichever process writes: a request, a job or a command. An
app's own event refreshes components by implementing `Refresher`, and `Refresh(ctx, "posts")` follows writes that fire
no model events, such as bulk queries. Iridium's broker reaches only the browsers connected to its own process;
`RelayDatabase()` carries updates, toasts and notifications from queue workers, commands and other servers through a
table in the app's database, which the plugin migrates.

## Notifications and queued work

`Notifications()` gives the panels Iridium's inbox, kept in `iridium_notifications`, and registers the `iridium`
notification channel, so Laravel code reaches a user's inbox and open pages with a `Message`:

```go
notification.Messages{Channels: []any{iridiumlaravel.Message{
	Title: "Your posts are live", Type: "success", Inbox: true, Toast: true,
}}}
```

Iridium code persists with `Notification.Persist(ctx, users...)`. Work a panel queues tells its user how it
ended:

```go
iridiumlaravel.DispatchBatch(ctx, "Publish posts", jobs, iridiumlaravel.Done{
	UserID: me.GetID(), Title: "Published 3 posts", Refresh: []string{"posts"},
})
```

`StartWorkflow` does the same for a workflow, and `Progress("posts")` as job middleware refreshes as each job lands.

## Failed jobs and workflow runs

Two ready-made sections manage what Laravel leaves to the command line. Add either to a panel:

```go
PanelItems(
	failed_job_resource.New(policies.ManageQueues()).NavGroup("System"),
	workflow_run_resource.New(policies.ManageQueues(),
		workflow_run_resource.Workflows(workflows.All...)). // the workflow filter's choices
		NavGroup("System"),
)
```

| Package | Shows | Does |
|---|---|---|
| `resources/failed_job_resource` | The jobs the queue gave up on, the latest first, with a search; a page for each with its whole error | Retries and deletes jobs, one at a time or the selected ones; deletes them all |
| `resources/workflow_run_resource` | The runs of the app's workflows, the newest first, filtered by status and workflow; a page for each with its steps | Retries a failed run from the step that failed; cancels an unfinished one, with a reason if you give it |

- **Access:** `New` takes the Laravel ability that lets a user in, and panics without one. Every page and action checks
  it: anyone else gets a 403, and no sidebar entry.
- **Personal data:** job payloads, and what a workflow was started with and returned, are left out.
  `failed_job_resource.ShowPayload(ability)` and `workflow_run_resource.ShowData(ability)` show them to the users a
  second ability allows. Errors and a run's attributes always show, and can hold personal data too.
- **Failed jobs** are all read at once, which is all Laravel's store offers, so keep the list short by scheduling
  `queue:flush --hours=48`. Add `failed_job_resource.Live()` to the app's listeners to refresh the open table when a job
  fails; from a worker, that takes [`RelayDatabase()`](#live-updates). A job of a cancelled batch can't be retried, since
  a worker would discard it.
- **Workflow runs** refresh every 10 seconds, and load more as the table scrolls, up to the newest 1,000 its filters
  match. Laravel can't count, search or sort them. They need its workflow tables, from a migration that returns
  `workflow.CreateTables(ctx)`.

## Feature flags and cache

`Feature[*ctxpanel.PanelPage](features.Reports)` gates a page while a Laravel feature flag is on, and `Active(ctx,
flag)` checks one inline. `Cached(ctx, key, ttl, fn)` is `cache.Remember` for widget callbacks. Both return their
errors, for the callback to return, and so does `Feature`: a flag it can't read fails the request.

## Logs, errors and tracing

Iridium logs through `slog`, so Laravel's log settings apply: `LOG_LEVEL=info,iridium/core/logger=debug` shows
Iridium's debug lines. What Iridium logs while the app is built, such as its development notice, is held and logged
once a server or worker starts, so commands like `./app list` stay quiet. What Iridium reports (its `ErrorReporter`: a callback's error, or a
panic it catches, as a `*web.PanicError`) goes to Laravel's error reporting, and with tracing on each Iridium request gets a span named by
Iridium's own route, under Laravel's span for the mount.

## Tests

`iridiumtest.New` is `laraveltest.New` with `APP_ENV=testing` and `laraveltest.RefreshDatabase`: each test gets a
migrated database, and every query, the app's included, runs in a transaction that rolls back when the test ends.
Panels on `laraveldriver` query the request's database, so they read and write the test's rows.

```go
func TestAdminsSeeThePosts(t *testing.T) {
	client := iridiumtest.New(t, bootstrap.Options())
	admin := client.Create(factories.User, func(u *models.User) { u.IsAdmin = true })
	client.NewBrowser().ActingAs(&admin).Get("/admin/post").AssertOK() // ActingAs signs in to the panels too
}
```

- Iridium's forms and actions post as htmx does: load the page, then post with `HX-Request: true` and the page's
  `X-CSRF-Token` response header. A form is posted to its page's path and `/form/action`, with every one of its fields
  and the page's hidden `_iridium_state` field; [AGENTS.md](AGENTS.md#8-test-it) has helpers for forms and actions, and
  the actions' addresses.
- Toasts and refreshes go over the user's event stream: `plugin.App().Broker().Relay(fn)` sees them. The response to
  an htmx request ends with the toasts it sent, too, encoded in a comment.
- `iridiumtest.NewFakeS3(t, bucket)` is an in-memory bucket; its `Env()` points the `s3` disk at it.
- Iridium is built once per process, from the first client's settings, and every client mounts that app: tests that
  need other plugin settings go in a package of their own. A GORM pool (`WithGORM`) can't see a test's transaction:
  test `gormdriver` panels with `laraveltest.New` on a migrated database file, without `RefreshDatabase`.

The plugin's own checks are `go test -race ./...` here and in `demo/`, and `scripts/check-serve.sh`, which serves
the built demo binary and checks what package tests can't: startup notices, a long event stream, a stalled form and
stopping with a stream open. Setting `LARAVELDRIVER_POSTGRES_URL` (such as
`postgres://postgres@localhost:5432/postgres`) also runs the driver's suites and the tests of long messages on
Postgres, in databases of their own: the driver's are dropped, and the other (`postgres_test_1`) stays for the next run.
`internal/scaffold`'s tests build an application the commands installed into.

`scripts/check-all.sh` runs all of them as CI does, leaving the demo's `.env`, database and binary alone. The test
bench in [`testbench/`](testbench/compose.yaml) runs it in Docker with a Postgres of its own, so nothing is skipped:

```sh
docker compose -f testbench/compose.yaml run --rm bench
```

`docker compose -f testbench/compose.yaml up -d postgres` starts the Postgres alone, at
`postgres://iridium:secret@127.0.0.1:5433/iridium_test?sslmode=disable`, for `LARAVELDRIVER_POSTGRES_URL`.

## Iridium core changes

The plugin needs Iridium `v0.4.1-alpha.3` or newer: its guards, per-app state, `auth.Response`, context-taking stores and
drivers ([goiridium/iridium#89](https://github.com/goiridium/iridium/pull/89)), callbacks that return errors
([goiridium/iridium#90](https://github.com/goiridium/iridium/pull/90)), and `ctxrules.PathOf`, which finds a field
by its Go path. [`core-issues/`](core-issues/) has the hooks the plugin asked for.

| # | Change | For |
|---|---|---|
| C1 | `config.IridiumConfig.Guard`: a `guard.Guard` finds the user and owns login and logout | `SignInWithLaravel` |
| C2 | `user.Provider` lookups take the request's context; user IDs are strings | `Users`, `SignInWithLaravel` |
| C3 | The login page honours a local `?return=` | sign-in returns to the page asked for |
| C6 | Rules get the field's context (`*ctxform.Field`, `FieldPath`) | `laravelrules` |
| C7 | The upload driver takes a context and an owner (`files.FilePondDriver`) | `laravelfiles` |
| C9 | `files.SweepTemp` | the upload sweep |
| C10 | The app's broker: `Relay`, `Deliver`, `Resync`, `Close` | `RelayDatabase` |
| C11 | `config.ErrorReporter`; SSE logs through Iridium's logger | Laravel's error reporting |
| C15 | The inbox's store takes the caller's context (`Persist(ctx, ...)`) | `Notifications` |
| C16 | `ctxrules.PathOf` finds a field by its Go path, through layouts; `ctxrules.ErrNoField` | `laravelrules` |

C5 (a form `Validate` hook and `FieldErrors`) was dropped: `laravelrules` checks through field rules instead.

## Known gaps

- **Laravel's `date.Date` doesn't work in a panel.** Iridium's tables and forms know `time.Time` only: a `date.Date`
  shows blank, and saving one fails. Use `time.Time` in the model, for a `date` column too.
- **Open event streams outlive a Laravel logout** until the browser next asks a panel for something: a second later
  its streams end, and reconnect as whoever is signed in then (plan, Q9).
- **The relay is the database only.** A Redis relay can follow when an app needs lower latency; toasts and
  notifications sit in the relay table for a minute.
- **On MySQL and MariaDB the relay can't carry a message over 64 KB,** as its table stores it; a toast takes about 1 KB
  there. It drops and reports a larger one, and the other servers' browsers reload what they show.

## Demo

`demo/` is the stock `laravel/go` skeleton with the plugin: a `Post` model with an owner, a policy, an image and a
Laravel handler; its resource on `laraveldriver`, with live updates, validation from the handler's form struct, row and
bulk actions (a bulk Publish runs as a queued batch), an inbox, and the failed jobs and workflow runs for its admins.
Run it:

```sh
cd demo
cp .env.example .env
# in .env: DATABASE_URL=sqlite:storage/database.sqlite, SERVER_PORT=8410
go build . && ./app key:generate
./app migrate && ./app db:seed && ./app serve
./app queue:work   # in another terminal: runs the bulk actions' jobs, and the seeded ones, where the drafts' fail
# http://localhost:8410/admin, seeded users test@example.com (admin) and author@example.com, password "password"
```

`demo/tests/feature` holds its feature tests, and `demo/tests/e2e` its end-to-end tests: a Go test that runs two
servers, a worker and commands on one database, and Playwright specs that give each test a server of its own:

```sh
cd demo/tests/e2e
npm install && npx playwright install chromium
npx playwright test
```

## What the spike showed

| Check | Result |
|---|---|
| Mount Iridium under Laravel's router | Works. `route.Handle("/admin/{path...}", mux)`; `route:list` shows the routes |
| Iridium assets | Served (`/static/assets/...`) |
| Sign in to Iridium against Laravel's `users` table | Works. Laravel's bcrypt hashes verify in Iridium |
| Iridium table/form on a Laravel model and migration | Works. GORM and Laravel agree on table name and snake_case columns |
| Laravel reads rows Iridium wrote | Works |
| Laravel global `TrimStrings` / `ConvertEmptyStrings` | Don't touch Iridium's input (they transform Laravel's parsed input only) |
| `SecurityHeaders` | No duplicates: Laravel keeps headers a response already sets |
| SSE live updates | A stream stayed open past 45 s. Laravel's route timeout never applies to a raw handler, which runs as the response stream after the timed part, so `Timeout(0)` changes nothing. A Laravel handler's `model.Create` + `sse.GlobalBroker.UpdateByFEID` refreshed the open Iridium table |
| Web group: Iridium's own cookies | Still work. `EncryptCookies` drops undecryptable cookies from Laravel's view only, not from the raw `*http.Request` |
| Web group: Laravel's signed-in user inside Iridium | Works. `auth.ID(ctx.GetRequest().Context())` in a page's `TitleFn` returned the Laravel user |

### Problems the spike found, and what the plugin does

- **GORM can't share Laravel's pool.** It is only reachable from a request or `App.Context`, after packages
  register, and `gormdriver.New` panics without a DB while panels are built. `laraveldriver` replaces GORM: it
  finds Laravel's pool through each call's context. `WithGORM` still opens a second pool for `gormdriver` panels,
  through Laravel's own driver so it has Laravel's settings; MySQL needs the `GORMDialector` option.
- **Timestamps.** GORM wrote local time (`... -0500 EST`); Laravel writes UTC. The plugin sets GORM's `NowFunc` to
  UTC, and Laravel's SQLite driver sets `_time_format=sqlite`. Rows written before the fix keep the old format.
- **`/favicon.ico`.** Iridium up to `v0.4.0-alpha.2` always registered it and answered 404 without one, hiding
  Laravel's `public/favicon.ico`. It isn't mounted unless `.Favicon()` is called.
- **Trailing slashes.** Laravel trims them before the handler sees the path, so ServeMux redirected
  `/static/assets/` to itself. Static prefixes are now mounted only as `{path...}`.
- **Iridium boots for every CLI command** (`list`, `migrate`...), since `Register` runs for them too. The build
  opens no connection, and its notices are now logged only by servers and workers.
- **Iridium's `user.IUser` had no context**, so its lookups couldn't use Laravel's `model` package. Iridium's
  `user.Provider` now takes the request's context (C2), and a user is `GetID() string` alone.

## Next

[INTEGRATION-PLAN.md](INTEGRATION-PLAN.md) is the full plan: ten phases, the Iridium core changes they need (each
with a plugin-only fallback), and the decisions left to the owner. The research behind it is in
[`research/`](research/).
