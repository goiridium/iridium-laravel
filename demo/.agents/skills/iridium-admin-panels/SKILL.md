---
name: iridium-admin-panels
description: Builds Iridium admin panels in a Laravel for Go app through the iridiumlaravel plugin: resources on laraveldriver, sign-in, policies, live updates, validation, files, notifications and queued bulk actions, the failed jobs and workflow runs pages, and their tests. Use when adding or changing anything under iridium/, or the plugin's setup in bootstrap/app.go.
---

# Iridium admin panels (iridiumlaravel)

Iridium is a Go framework for admin panels; the `github.com/goiridium/iridium-laravel` plugin serves them on Laravel's router, on Laravel's database, users, policies, queue and disks. Read `iridium.md` beside this file, Iridium's own guide, for Iridium itself: resources, tables, forms, pages, actions and its alias generator. This skill covers what the plugin adds. To build a new app, or to add a model and its resource, follow the steps in `iridium-laravel-agents.md` at the app's root.

## Layout

- `bootstrap/app.go` lists the plugin in `Options.Packages`: `var admin = iridiumlaravel.New(panels.NewAdminApp).SignInWithLaravel[models.User]()`. Its options chain there: `RelayDatabase()`, `Notifications()`, `InGroup(iridiumlaravel.Web)` (the default) or `Bare`, `Without(...)` for Laravel middleware the panels skip, `Favicon()`.
- `iridium/panels/` holds `NewAdminApp`, the app the plugin serves, and `NewAdminPanel`, the panel at `/admin`.
- `iridium/resources/<model>_resource/` is one package per resource. `laravel iridium:make-resource Post` writes one, with a column, a form field and a view field for each of the model's fields it can show, and adds it to the panel; `go generate` then writes `resource_iridium.go`, the typed helpers (`Table`, `Form`, `TextColumn("Title")`): never edit that file, and run `go generate` again after changing the model's fields.
- `urls.Route(ctx, "iridium.admin")` links to the panel at `/admin`.

## Data

- `laraveldriver.New[models.Post]()` reads and writes Laravel models, on the request's database and transaction; model events fire as they do for `model.Create`, `model.Update` and `model.Delete`.
- Narrow what a user finds with `WithQueryContext(func(ctx context.Context, q *model.Builder[models.Post]) *model.Builder[models.Post] { ... })`, for example by `models.CurrentUser(ctx)`. A selection for a bulk action keeps only rows the user can find.
- A relationship's column, such as `TextColumn("User.Name")`, shows as it is. `Searchable()`, `Sortable()` or a filter on it answers 500 until the resource's `driver.go` has a query for it, with `WithSearch`, `WithSort` or `WithFilter`:

  ```go
  // driver is github.com/goiridium/iridium/core/driver, and db go.laravel.com/db
  var records = laraveldriver.New[models.Post]().
  	WithSearch("User.Name", func(q *model.Builder[models.Post], s driver.Search) *model.Builder[models.Post] {
  		return q.HasWhere("user", func(users *model.Builder[models.User]) *model.Builder[models.User] {
  			return users.WhereContains("name", s.Value)
  		})
  	}).
  	WithSort("User.Name", func(q *model.Builder[models.Post], s driver.Sort) *model.Builder[models.Post] {
  		name := db.Table("users").Select("name").WhereColumn("users.id", "=", "posts.user_id")
  		if s.Direction.Desc() {
  			return q.OrderBySubDesc(name)
  		}
  		return q.OrderBySub(name)
  	})
  ```

- Dates are `time.Time` in the model: Iridium shows Laravel's `date.Date` blank, and can't save it.
- `Saves[models.Comment]("Comments")` on the driver saves a relationship a form edits: the rows of has_many, has_one and belongs_to, and for a many-to-many which records are linked, never the records themselves. A form's list is the whole list, so a row gone from it is deleted or unlinked; a form with its own `FillModel` must read the relationships it edits.
- Many-to-many: `Saves[models.Tag]("Tags", visibleTags)`, where the optional scope has the shape of `WithQueryContext`'s: users then see and link only those tags, and links to the others stay. Iridium has no field that picks related records: use `FormRepeater("Tags").Deletable().Schema(FormSelect("ID").Label("Tag").Required().OptionsFn(...))` with `ctx.Save()`, offering only the tags the scope keeps. For one multi-select instead, see https://docs.goiridium.dev/v1/laravel/models#tags-in-one-select. A change of links alone fires no model event: call `iridiumlaravel.Refresh`.
- In an Iridium callback, `ctx.GetRequest().Context()` is the Laravel request's context: pass it to `model`, `db`, `queue` and `storage` calls.

## Signing in

- `SignInWithLaravel[U]()`: Laravel's session signs users in, on the plugin's page at `/admin/login`, or the app's own with `UseAppLogin()`. `Only(ability)` limits who may use the panels; `VerifiedEmail()`, `NameAsLogin()` and `SignInLimit(...)` adjust the page.
- In Iridium callbacks, `ctx.UserAs[*models.User]()` gives the Laravel user when `*models.User` implements Iridium's `user.IUser` (`GetID() string`, such as `user.FormatID(u.ID)`), and `ctx.UserAs[*iridiumlaravel.User[models.User]]()` otherwise.
- Two-factor authentication: a user who turned it on goes from the plugin's page to the app's own for the code, the route named `two-factor.challenge`, whose handler ends with `auth.RedirectIntendedRoute(...)` and so returns to the panel. An app without a login of its own adds `NameAsLogin()`, since that page sends an expired challenge to `login`.
- `Users(users)` has Iridium sign users in itself (its `sessionguard`), from Laravel's user store. It asks for a password only, so users with two-factor authentication on can't sign in with it.

## Authorization

- Gate with Laravel abilities, the app's policies: `Authorize(iridiumlaravel.Page(policies.ViewAnyPost()))` on a page, `Authorize(iridiumlaravel.Record(policies.UpdatePost))` on a record's pages, `Authorize(iridiumlaravel.Row(policies.DeletePost))` on row actions, `Authorize(iridiumlaravel.Bulk(policies.UpdatePost))` on bulk actions (every selected row must pass), `iridiumlaravel.For[C](ability)` for other callbacks, and `iridiumlaravel.Allows(ctx, ability)` inline.
- They answer with Iridium's `(auth.Response, error)`: a policy's `auth.Deny("...")` is a 403 with its message, `auth.DenyAsNotFound()` a 404, `auth.DenyWithStatus(...)` its own status. An ability that errors or panics is the error, and fails the request.
- Gate with `Authorize`, not only `HiddenFn`: a hidden button's route can still be requested.

## Validation

- A form runs the same rules as the Laravel handler, with the form struct from the handler package: `rules := laravelrules.For[models.Post, posts.StorePost](...)` once, then `.Rules(rules.Rule())` on each field the struct checks and `Form(d).BeforeAction(rules.Rest)`. The submitted values are read with each Iridium field's own decoding, copied into the form struct field by field of the same Go name and checked once per submit; each field shows the messages for its own Go path, and `Rest` halts the submit with any message no field showed. Fields may sit in any layout (sections, grids, tabs): For finds each by its Go path.
- Options: `laravelrules.Map(func(m *models.Post, f *posts.StorePost) {...})` fills fields whose names differ (their messages show as the form's); `laravelrules.Prepare(func(ctx *ctxform.FormSubmit[models.Post], f *posts.StorePost) error {...})` sets what the rules need besides the values, such as the record an edit form saves, so `Unique` ignores it; `laravelrules.Authorize()` runs the form struct's authorization, in `Rest`.
- One field's rules, checked as the user types: `FormInput("Title").Rules(laravelrules.Check[models.Post]("Title", rule.Max(255)))`. A database rule queries each time its field is checked: on submit and, in a form with live fields, on every change once the user has changed that field. The same goes for `For`'s rules.

## Files

- `FormFileUpload("Image", laravelfiles.Disk("public")).Path("posts")` stores uploads on a Laravel disk, `s3` included. The column holds the file's name (`<id>.<ext>`); its path on the disk is `laravelfiles.Path("posts", post.Image)`.
- Show files with `ImageColumn("Image").StateFn(laravelfiles.ColumnURL[models.Post](disk, "posts"))` and `DisplayURL` in forms.
- Delete a model's files in a listener on `model.Deleted[T]`.
- Several servers: `laravelfiles.Disk("s3").TempOn("s3")`, so uploads wait on a disk they share.

## Live updates

- `iridiumlaravel.Live[models.Post]("posts")` in `listeners.All` refreshes the components with that FEID (`Table(d).ID("posts").Live()`) when a post changes; `Track[T]("post", key)` warns forms editing a record that changed.
- `iridiumlaravel.Refresh(ctx, "posts")` after writes that fire no model events, such as bulk queries.
- `RelayDatabase()` carries updates from queue workers, commands and other servers to every server's browsers.

## Notifications and queued work

- `Notifications()` gives users an inbox in the panels. From Laravel, send a notification whose `Messages` include `Channels: []any{iridiumlaravel.Message{Title: "...", Type: "success", Inbox: true, Toast: true}}`. From Iridium code, `notification.New("...").Persist(ctx, user)` with the request's context.
- A bulk action's callback gets a `*ctxtable.TableBulkAction[models.Post]`, with the selected records in `ctx.Models`. Do quick work there, then call `ctx.RefreshTable()`. Queue slow work: `iridiumlaravel.DispatchBatch(ctx, "Publish posts", jobs, iridiumlaravel.Done{UserID: me.GetID(), Title: "Published 3 posts", Refresh: []string{"posts"}})`, or `StartWorkflow`. Jobs carry IDs, not models, and are in `jobs.All`. `Done`'s user is told in their inbox and with a toast; toast "queued" in the action itself with `notification.New("...").Send(ctx)`.
- `iridiumlaravel.Progress("posts")` in a job's `Middleware() []queue.Middleware` refreshes those components as each job finishes.

## Failed jobs and workflow runs

- Two ready-made sections for a panel's `PanelItems`, in `github.com/goiridium/iridium-laravel/resources/`: `failed_job_resource.New(policies.ManageQueues()).NavGroup("System")` retries and deletes failed jobs, and `workflow_run_resource.New(policies.ManageQueues(), workflow_run_resource.Workflows(workflows.All...)).NavGroup("System")` retries and cancels workflow runs. Add these rather than writing a resource for either.
- The ability is required, and decides who sees a section and acts in it. Job payloads and the runs' inputs and outputs stay hidden, unless `failed_job_resource.ShowPayload(ability)` or `workflow_run_resource.ShowData(ability)` shows them to the users a second ability allows. Errors and attributes always show: keep secrets out of them.
- `failed_job_resource.Live()` returns a listener for `listeners.All`, which refreshes the open table when a job fails (in a worker, with `RelayDatabase()`). The runs refresh by themselves.
- The runs need Laravel's workflow tables: a migration that returns `workflow.CreateTables(ctx)`. The failed jobs are all read at once, so schedule `queue:flush --hours=48`.

## Flags and cache

- `Authorize(iridiumlaravel.Feature[*ctxpanel.PanelPage](features.Reports))` gates while a Laravel feature flag is on (a 404 while it's off; a flag it can't read fails the request); `Active(ctx, flag)` inline, which returns an error for a flag Laravel doesn't know. Both take only application-wide flags (`feature.Global`). For a flag decided per user, write an ability that checks `feature.For(user).Active(ctx, flag)` and returns `auth.DenyAsNotFound()` while it's off, and gate with `iridiumlaravel.Page(ability)` or the other helpers.
- `iridiumlaravel.Cached(ctx, key, ttl, fn)` caches a widget's data in Laravel's cache; return its error from the callback.
- Iridium's callbacks (`TitleFn`, `LabelFn`, `StateFn`...) return `(value, error)`: an error fails the request and goes to Laravel's error reporting. A widget's fails only that widget: the page answers 200 with an error in its place.

## Testing

- Write feature tests with the app's `tests.New(t)`: `client.NewBrowser().ActingAs(&user)` signs that user in to the panels too.
- Iridium's forms and actions post as htmx does: load the page, then post with `HX-Request: true` and the page's `X-CSRF-Token` response header, to the page's path and `/form/action`, `/actions/table/actions/{id}/{action}` (a row's), `/table/bulk-actions/{action}` (with `ids` as `["7","8"]`) or `/header-actions/{action}`. A form also needs the value of the page's hidden `_iridium_state` field, and every one of its fields. `iridium-laravel-agents.md` has helpers for both, `submit` and `press`.
- Toasts and refreshes go over the user's event stream: watch `plugin.App().Broker().Relay(func(e sse.Envelope) {...})` to assert on them (`e.UserID` is the user's `GetID()`, a string). The response to an htmx request ends with the toasts it sent, too, but encoded in a comment.
- `iridiumtest.NewFakeS3(t, bucket).Env()` gives an `s3` disk on an in-memory bucket.
- A process serves one Iridium app, built from the first app's plugin options.

## Footguns

- `APP_KEY` must be set: the plugin derives Iridium's keys from it.
- Iridium's routes skip Laravel's CSRF middleware: Iridium checks its own token.
- Don't call Iridium's `Serve`: Laravel serves the panels.
