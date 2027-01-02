# Building a Laravel for Go app with Iridium: a guide for agents

This file is for an agent building a **Laravel for Go application with Iridium admin panels**, from an empty folder or
in an app that exists. Installing the plugin writes it into the app as `iridium-laravel-agents.md`. Working on the
plugin itself? Read its [README](https://github.com/goiridium/iridium-laravel#readme) instead.

The plugin, `github.com/goiridium/iridium-laravel`, serves [Iridium](https://goiridium.dev)'s admin panels from a
Laravel app, on Laravel's own router, database, users, policies, queue and disks. You write models, migrations and
policies as in any Laravel app, and the panels use them.

**Read before you write.** Once the plugin is installed, all of this is on disk, at the versions the app uses:

| For | Read |
|---|---|
| Laravel | The skills in `.agents/skills/`, and the full docs: `.agents/skills/writing-laravel-go-apps/scripts/docs-path.sh` prints their folder |
| The plugin | `.agents/skills/iridium-admin-panels/SKILL.md`: every option, with its rules. For longer examples, `README.md` in the folder that `go list -m -f '{{.Dir}}' github.com/goiridium/iridium-laravel` prints |
| Iridium | `iridium.md` beside that skill: resources, tables, forms, pages and actions. [Some of it works differently here](#what-works-differently-here) |

Don't guess from Laravel for PHP. The names match, but often not the arguments: `Constrained()` takes no table name.
The compiler can't check a struct tag either: a relationship's is `model:"belongs_to"`, not `belongsTo`.

---

## From an empty folder to a tested panel

Do these in order. Each step ends with something that runs, so check it before you go on. In an app that exists, start
at [step 3](#3-install-the-plugin).

### 1. Create the app

```sh
laravel --version               # must start with "Laravel CLI"
laravel new example-app --go
cd example-app
```

Herd and Composer install another `laravel`, for PHP. If Laravel's Go CLI is missing, ask before you
[install it](https://laravel.com/go/docs/installation), since its installer changes the user's `PATH`. Or do without it:

```sh
git clone --depth 1 --branch v0.7.0 https://github.com/laravel/go example-app    # its newest tag
cd example-app && rm -rf .git && git init
cp .env.example .env && go run . key:generate
```

Then run each `laravel <command>` in this guide as `go run . <command>`.

- The Go module is named `app` whatever the folder is called, so imports start with `app/`.
- The panels need no Node. `npm install` is for the app's own pages, and for `laravel dev`.

### 2. Set up the database

A new app and its tests expect PostgreSQL, at `postgres://postgres@127.0.0.1/laravel`. Use the database the app will
run on in production. For SQLite instead:

1. In `bootstrap/app.go`, replace `postgres.Driver` with `sqlite.Driver`, and its import with `go.laravel.com/db/sqlite`.
2. In `.env`, set `DATABASE_URL=sqlite:storage/database.sqlite`.
3. Run `go mod tidy`.
4. Add `/storage/*.sqlite*` to `.gitignore`, or the database gets committed.

```sh
laravel migrate
go test ./...                   # passes before you change anything else
```

### 3. Install the plugin

```sh
go get github.com/goiridium/iridium-laravel
go run github.com/goiridium/iridium-laravel/cmd/iridium-laravel install
go mod tidy
```

`install` writes the admin panel in `iridium/panels/`, has `bootstrap/app.go` serve it at `/admin`, and adds the
`iridium-admin-panels` skill and this guide, both named in the app's `AGENTS.md`. Load the skill now.

The plugin needs Go 1.27 and Laravel v0.7.0 or newer. In an older app `go get` upgrades Laravel too, so work through
the app's `upgrading-laravel-go` skill first.

### 4. Decide who gets in

As installed, **every user who can sign in to the app can open `/admin`**. Limit it before there is anything to see.
An app that has roles or teams checks those in the ability. A new app needs a column:

```sh
laravel make:migration add_is_admin_to_users_table
```

```go
// The new file in database/migrations, inside schema.Alter
table.Boolean("is_admin").Default(false)
```

```go
// models/user.go, in User
IsAdmin bool `json:"is_admin"`
```

```go
// policies/admin.go
package policies

import (
	"context"

	"go.laravel.com/auth"

	"app/models"
)

// UseAdminPanel lets admins in to the panel at /admin.
func UseAdminPanel() auth.Ability[models.User] {
	return func(_ context.Context, user *models.User) error {
		return auth.Allow(user.IsAdmin)
	}
}
```

```go
// bootstrap/app.go: pass Only to the line install wrote, and import app/policies
var admin = iridiumlaravel.New(panels.NewAdminApp).
	SignInWithLaravel[models.User](iridiumlaravel.Only(policies.UseAdminPanel()))
```

Give yourself a way in: set `user.IsAdmin = true` on the test user in `database/seeders/seeders.go`. It signs in as
`test@example.com` with the password `password`, which `factories.User` gives every user.

### 5. Add a model

The rest of this guide adds posts. Each model needs four things: a migration, a struct, a factory and a policy.

```sh
laravel make:migration create_posts_table
```

Make migrations one at a time. They run in the order of their names, which start with the time to the second, so two
made in one command line can run in the wrong order, such as comments before the posts they refer to.

```go
// The new file in database/migrations, inside schema.Create
table.ID()
table.ForeignID("user_id").Constrained().CascadeOnDelete()
table.String("title")
table.Text("body")
table.Boolean("published").Default(false)
table.Timestamps()
```

```go
// models/post.go
package models

import (
	"context"
	"strconv"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/model"
)

type Post struct {
	model.Model

	ID        int64     `json:"id"`
	UserID    int64     `json:"user_id"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Published bool      `json:"published"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	User *User `json:"user,omitzero" model:"belongs_to"`
}

// Creating makes the signed-in user the author of a new post that has none.
func (p *Post) Creating(ctx context.Context) error {
	id := auth.ID(ctx)
	if p.UserID != 0 || id == "" {
		return nil
	}
	var err error
	p.UserID, err = strconv.ParseInt(id, 10, 64)
	return err
}
```

In a hook, ask `auth.ID(ctx)`, not `models.CurrentUser(ctx)`. Hooks also run in seeders, jobs, commands and tests,
where nobody is signed in: `auth.ID` is then `""`, and `CurrentUser` panics.

```go
// database/factories/post.go
package factories

import (
	"go.laravel.com/factory"

	"app/models"
)

// Post makes a draft post, with a user of its own.
var Post = factory.New(func(fake *factory.Faker) models.Post {
	return models.Post{Title: fake.Sentence(), Body: fake.Paragraph()}
}).For(User)
```

```go
// policies/post.go
package policies

import (
	"context"

	"go.laravel.com/auth"

	"app/models"
)

func ViewAnyPost() auth.Ability[models.User] { return UseAdminPanel() }

func ViewPost(*models.Post) auth.Ability[models.User] { return UseAdminPanel() }

func CreatePost() auth.Ability[models.User] { return UseAdminPanel() }

// UpdatePost lets authors change their own posts.
func UpdatePost(post *models.Post) auth.Ability[models.User] {
	return func(_ context.Context, user *models.User) error {
		if user.ID != post.UserID {
			return auth.Deny("You do not own this post.")
		}
		return nil
	}
}

func DeletePost(post *models.Post) auth.Ability[models.User] { return UpdatePost(post) }
```

```sh
go vet ./... && laravel migrate
```

### 6. Generate its resource

```sh
laravel iridium:make-resource Post
```

This writes `iridium/resources/post_resource/`, adds it to the panel, and runs `go generate` for the typed helpers
(`Table`, `TextColumn`, `FormInput`, ...). The result is a start: it has no gates, and it lists only text, numbers,
booleans and times. Add a field with a type of its own, such as `Status OrderStatus`, yourself. In `resource.go`, choose
what people see and edit:

```go
func ListTable() *PostTable {
	return Table(Driver()).
		Columns(
			TextColumn("Title").Searchable().Sortable(),
			TextColumn("User.Name").Label("Author"), // through the belongs_to relationship
			TextColumn("Published"),
			TextColumn("CreatedAt").Label("Created").DateTime().Sortable(),
		).
		RowActions(
			RowAction("Delete").
				Authorize(iridiumlaravel.Row(policies.DeletePost)).
				RequiresConfirmation().
				Callback(func(ctx *ctxtable.TableRowAction[models.Post]) error {
					if err := model.Delete(ctx.GetRequest().Context(), ctx.Model); err != nil {
						return err
					}
					ctx.RefreshTable()
					return nil
				}),
		)
}
```

```go
func RecordForm() *PostForm {
	return Form(Driver()).
		Schema(
			FormInput("Title").Required().MaxLength(255).Unique(),
			FormTextArea("Body").Required(),
			FormSwitch("Published"),
		)
}
```

`Searchable()` and `Sortable()` work on the model's own columns. On a relationship's, such as `User.Name`, they answer
500 until `driver.go` has a query for each. The skill shows both, `WithSearch` and `WithSort`.

`Details()` is the record's own page. Shape it the same way: `DisplayText("CreatedAt").Label("Created").DateTime()`.

`resource.go` needs these imports as well as the generated ones: `"app/policies"`, `"go.laravel.com/model"`,
`"github.com/goiridium/iridium/core/context/ctxtable"` and `iridiumlaravel "github.com/goiridium/iridium-laravel"`.

**The form leaves out keys, times and pointers.** If a model needs a foreign key, creating a record answers 500 with a
foreign key error until something sets it. Here that is the model's `Creating` hook. For a key that people choose, add a
select:

```go
// In RecordForm's Schema
FormSelect("UserID").Label("Author").Required().Searchable().OptionsFn(authors),
```

```go
// authors are the users a post can belong to. Option is in github.com/goiridium/iridium/core/collections.
func authors(ctx FieldContext) ([]Pair, error) {
	users, err := model.Query[models.User]().OrderBy("name").Get(ctx.GetRequest().Context())
	if err != nil {
		return nil, err
	}
	options := make([]Pair, len(users))
	for i, user := range users {
		options[i] = collections.Option(strconv.FormatInt(user.ID, 10), user.Name)
	}
	return options, nil
}
```

**Statuses, dates and money** need lines of their own. For an order with a `Status OrderStatus`, a
`PlacedOn time.Time` and a `TotalCents int64`:

```go
// In ListTable's Columns. display is github.com/goiridium/iridium/core/field/display
BadgeColumn("Status").Options(statuses).VariantFn(func(ctx TableCellContext) (display.BadgeVariant, error) {
	if ctx.Value == string(models.Paid) {
		return display.BadgeSuccess, nil
	}
	return display.BadgeWarning, nil
}),
TextColumn("PlacedOn").Label("Placed").Date().Sortable(),
TextColumn("TotalCents").Label("Total").StateFnAs(func(cents int64, _ TableCellContext) (string, error) {
	return number.Cents(cents, "USD"), nil // go.laravel.com/number
}),

// In RecordForm's Schema
FormSelect("Status").Options(statuses).Required(),
FormTime("PlacedOn").Label("Placed").Required(),
FormInput("TotalCents").Label("Total in cents").Integer().Required().MinValue(0),
```

```go
var statuses = []Pair{
	collections.Option(string(models.Pending), "Pending"),
	collections.Option(string(models.Paid), "Paid"),
}
```

- Use `time.Time` for a date, never Laravel's `date.Date`. Iridium shows a `date.Date` blank, and saving one fails.
- Iridium's own `Money("USD")` takes dollars. Given cents, it shows a hundred times too much.

### 7. Gate it

Give the resource and each of its pages the policy that decides, in `New`. This one also has a button for a new post,
which the generated list lacks:

```go
func New() PostResource {
	view := ViewPage(Details()).
		Authorize(iridiumlaravel.Record(policies.ViewPost))
	list := ListPage(ListTable().ClickRecordPage(view))
	create := CreatePage(RecordForm().AfterAction(redirect(func(ctx *ctxform.FormSubmit[models.Post]) (string, error) {
		return list.URL(ctx.Request)
	}))).
		Authorize(iridiumlaravel.Page(policies.CreatePost()))
	edit := EditPage(RecordForm().AfterAction(redirect(func(ctx *ctxform.FormSubmit[models.Post]) (string, error) {
		return view.URL(ctx.Request)
	}))).
		Authorize(iridiumlaravel.Record(policies.UpdatePost))
	list.HeaderActions(
		Action("New post").
			Authorize(iridiumlaravel.Page(policies.CreatePost())).
			Callback(func(ctx *ctxpanel.PanelPage) error {
				url, err := create.URL(ctx.Request)
				if err != nil {
					return err
				}
				ctx.Redirect(url)
				return nil
			}),
	)
	view.HeaderActions(
		RecordAction("Edit").
			Authorize(iridiumlaravel.Record(policies.UpdatePost)).
			Callback(func(ctx *ctxpanel.PanelPageRecord[models.Post]) error {
				url, err := edit.URL(ctx.Request)
				if err != nil {
					return err
				}
				ctx.Redirect(url)
				return nil
			}),
	)

	return Resource("Post").
		Authorize(iridiumlaravel.Page(policies.ViewAnyPost())).
		Pages(list, create, view, edit)
}
```

| Gate | On | Takes |
|---|---|---|
| `iridiumlaravel.Page(policies.CreatePost())` | A resource, or a page without a record | An ability |
| `iridiumlaravel.Record(policies.UpdatePost)` | A record's page or header action | The policy function itself |
| `iridiumlaravel.Row(policies.DeletePost)` | A row action | The policy function itself |
| `iridiumlaravel.Bulk(policies.DeletePost)` | A bulk action: every selected record must pass | The policy function itself |

A bulk action's callback gets a `*ctxtable.TableBulkAction[models.Post]`, with the selected posts in `ctx.Models`.

A user who may see only some of the rows needs more than a gate. Narrow the query in the resource's `driver.go`, with
`WithQueryContext`. Table filters and hidden buttons protect nothing: their routes can still be requested.

### 8. Test it

Test the panel with the app's own `tests.New(t)`. `ActingAs` signs the user in to the panel too.

```go
// tests/feature/posts_panel_test.go
package feature_test

import (
	"fmt"
	"html"
	"net/url"
	"regexp"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"

	"app/database/factories"
	"app/models"
	"app/tests"
)

func isAdmin(user *models.User) { user.IsAdmin = true }

func TestOnlyAdminsSeeThePosts(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)
	admin := client.Create(factories.User, isAdmin)

	client.NewBrowser().ActingAs(&user).Get("/admin/post").AssertForbidden()
	client.NewBrowser().ActingAs(&admin).Get("/admin/post").AssertOK()
}

func TestAdminsWritePosts(t *testing.T) {
	client := tests.New(t)
	admin := client.Create(factories.User, isAdmin)
	browser := client.NewBrowser().ActingAs(&admin)

	submit(t, browser, "/admin/post/create", url.Values{"Title": {""}, "Body": {"World"}}).AssertUnprocessable()
	submit(t, browser, "/admin/post/create", url.Values{"Title": {"Hello"}, "Body": {"World"}}).AssertOK()

	client.AssertDatabaseHas("posts", db.Values{"title": "Hello", "user_id": admin.ID})
}

func TestAdminsChangeOnlyTheirOwnPosts(t *testing.T) {
	client := tests.New(t)
	admin := client.Create(factories.User, isAdmin)
	own := client.Create(factories.Post.For(admin))
	other := client.Create(factories.Post) // the factory gives it an author of its own
	browser := client.NewBrowser().ActingAs(&admin)

	browser.Get(fmt.Sprintf("/admin/post/%d/edit", other.ID)).AssertForbidden()
	press(t, browser, "/admin/post", fmt.Sprintf("/actions/table/actions/%d/delete", other.ID), nil).AssertForbidden()
	press(t, browser, "/admin/post", fmt.Sprintf("/actions/table/actions/%d/delete", own.ID), nil).AssertOK()

	client.AssertModelExists(&other)
	client.AssertModelMissing(&own)
}

var formState = regexp.MustCompile(`name="_iridium_state" value="([^"]*)"`)

// submit posts the Iridium form on page, as the browser does. Give it every
// field of the form, the empty ones too: most answer 400 when they're left out,
// and a switch is saved as off. A switch is "true" or "false", and a date
// "2027-01-31T00:00:00Z".
func submit(t *testing.T, browser *laraveltest.Client, page string, values url.Values) *webtest.Response {
	t.Helper()
	loaded := browser.Get(page).AssertOK()
	state := formState.FindStringSubmatch(loaded.Body)
	if state == nil {
		t.Fatalf("no Iridium form on %s", page)
	}
	values.Set("_iridium_state", html.UnescapeString(state[1]))
	return send(browser, loaded, page+"/form/action", values)
}

// press posts to an action on page, as its button does.
func press(t *testing.T, browser *laraveltest.Client, page, action string, values url.Values) *webtest.Response {
	t.Helper()
	return send(browser, browser.Get(page).AssertOK(), page+action, values)
}

// send posts values to path the way htmx does from the page loaded.
func send(browser *laraveltest.Client, loaded *webtest.Response, path string, values url.Values) *webtest.Response {
	return browser.
		WithHeader("HX-Request", "true").
		WithHeader("X-CSRF-Token", loaded.Header.Get("X-CSRF-Token")).
		Post(path, values)
}
```

Each action has an address, made from its name: `Mark as paid` is `mark-as-paid`.

| To test | Use |
|---|---|
| A row's action | `press(t, browser, "/admin/post", "/actions/table/actions/7/delete", nil)` |
| A bulk action | ``press(t, browser, "/admin/post", "/table/bulk-actions/publish", url.Values{"ids": {`["7","8"]`}})`` |
| A button at the top of a page | `press(t, browser, "/admin/post/7/view", "/header-actions/edit", nil)` |
| What the table finds | `browser.Get("/admin/post/table/data?search=hello&sort[Title]=asc")`, and `filter[Status]=paid` for a filter |

```sh
go fmt ./... && go vet ./... && go test ./...
```

### 9. Look at it

```sh
laravel db:seed
laravel serve                   # or laravel dev, which also runs a queue worker and Vite
```

Open <http://localhost:8000/admin> and sign in as `test@example.com`, password `password`. With no browser, check that
a guest is sent to the sign-in page: `curl -sI localhost:8000/admin` answers 303 with
`Location: /admin/login?to=%2Fadmin`.

The panel opens on Iridium's sample dashboard. In `iridium/panels/admin_panel.go`, put a page of the app's own in place
of `example.GetDefaultDashboard()`, or take it out: `/admin` then opens the first page the user may see.

For each model after this one, repeat steps 5 to 8.

---

## Where things go

```
bootstrap/app.go                  var admin: the plugin and its options
iridium/panels/admin_panel.go     the panel: its pages, sidebar, middleware and user menu
iridium/resources/post_resource/
  driver.go                       which records a user finds
  resource.go                     the table, the form, the view page and their gates
  resource_iridium.go             generated helpers: never edit it
models/ policies/ database/       as in any Laravel app, and the panels use them
listeners/ jobs/                  live updates and queued work
tests/feature/                    tests of the panels too
```

## Commands

| Command | When |
|---|---|
| `laravel iridium:make-resource Post` | For each model the panel manages. `--force` writes its files again, over your changes |
| `go generate ./iridium/...` | After changing a model's fields, or to get back a helper that pruning removed |
| `go tool iridium prune:aliases ./...` | Once the code compiles: it removes the helpers nothing uses, so the app builds faster. Add the tool once with `go get -tool github.com/goiridium/iridium/cmd/iridium` |
| `laravel iridium:install --skill` | After upgrading the plugin: writes the skill and this guide again. Run `laravel migrate` then too, for the plugin's own tables |
| `laravel route:list` | To see the panels' routes among the app's |

## What works differently here

`iridium.md` is written for an app that Iridium runs by itself. Its builders, tables, forms, actions and widgets are
the same here. These parts aren't:

| Iridium's guide | In a Laravel app |
|---|---|
| `iridium init`, `make:resource` and `make:agents` | The plugin's `install`, `laravel iridium:make-resource` and `laravel iridium:install --skill` |
| A `main.go` that calls `NewApp` and `Serve` | Laravel serves the panels. Never call `Serve` |
| `AppKey`, `AppEnv` and `AppName` set in code | They come from `.env`: `APP_KEY`, `APP_ENV`, `APP_NAME`, `APP_LOCALE` |
| `gormdriver`, and models with `gorm` tags | `laraveldriver`, and Laravel's models, with their hooks, scopes and events |
| `sessionguard`, a user provider and a login page | `SignInWithLaravel`: Laravel's session, on the plugin's page at `/admin/login` |
| `ctx.UserAs[*models.User]()` | `models.CurrentUser(ctx.GetRequest().Context())` |
| An `access` package of checks | The app's policies, through `iridiumlaravel.Page`, `Record`, `Row`, `Bulk` and `For` |
| Uploads in a folder, and a janitor to start | `laravelfiles.Disk("public")`, on any Laravel disk. The plugin clears abandoned uploads |
| `app.Broker()` after a background write | `iridiumlaravel.Live[models.Post]("posts")` in `listeners.All`, or `iridiumlaravel.Refresh` |
| Tests with `httptest`, a config and a guard | `tests.New(t)` and `ActingAs(&user)` |

## What to reach for

The skill has a section on each:

| The app needs | Use |
|---|---|
| Users to find only their own team's records | `WithQueryContext` on the resource's driver |
| One set of rules for a Laravel handler and the panel's form | `laravelrules.For` with the handler's form struct |
| A form that edits comments or tags with the post | `Saves` on the driver, and `FormRepeater` |
| File uploads | `laravelfiles` |
| A table that refreshes when a record changes | `iridiumlaravel.Live`, and `Table(Driver()).ID("posts").Live()` |
| The same from queue workers, commands or other servers | `RelayDatabase()` on the plugin, then `laravel migrate` |
| Slow work on many records | A bulk action that calls `iridiumlaravel.DispatchBatch` |
| An inbox, and messages from Laravel code | `Notifications()` on the plugin, then `laravel migrate` |
| To see and retry failed jobs and workflow runs | `failed_job_resource` and `workflow_run_resource`, ready to add |
| The app's own login page, two-factor codes or verified emails | The options of `SignInWithLaravel` |

## Before production

- `Only(...)` limits who gets in, and every resource has gates: `grep -L "Authorize(" iridium/resources/*/resource.go`
  lists the ones without any.
- `APP_ENV=production`, `APP_DEBUG=false`, and one `APP_KEY` for every server: Iridium's keys are made from it.
- No seeded user with the password `password`.
- With a queue worker or more than one server, `RelayDatabase()`, or their changes don't reach open pages. With more
  than one server, uploads wait on a disk they share: `laravelfiles.Disk("s3").TempOn("s3")`.
- `laravel migrate` runs on each deploy. The plugin's own migrations are among the app's.

## Mistakes to avoid

- Leaving `SignInWithLaravel[models.User]()` without `Only` in an app where anyone can sign up.
- Hiding a button with `HiddenFn` where it needs `Authorize`.
- `context.Background()` in a callback. Pass `ctx.GetRequest().Context()` to `model`, `db`, `queue` and `storage`: it
  carries the app's database, and in tests the test's transaction.
- Returning an error's text to users. `auth.Deny("...")` and `ctx.Halt("...")` carry messages meant for them.
- Editing `resource_iridium.go`, or declaring a name it declares, such as `Table`, `Form` or `PostResource`.
- Changing a migration that has run anywhere but your own machine. Write a new one.
- A second Iridium app in the same process. The plugin serves one, and it can hold several panels.
