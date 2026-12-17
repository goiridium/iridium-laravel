// Package resourcetest serves the plugin's admin resources to their tests:
// an app with users, and panels that hold the resources.
//
// A process serves one Iridium app, built from its first application's
// panels, so each resource's tests are a process of their own.
package resourcetest

import (
	"context"
	"encoding/json"
	"html"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/queue"
	"go.laravel.com/schema"
	"go.laravel.com/webtest"
	"go.laravel.com/workflow"

	iconfig "github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core/form"
	"github.com/goiridium/iridium/core/formstate"
	"github.com/goiridium/iridium/core/iridium"
	"github.com/goiridium/iridium/core/page/example"
	"github.com/goiridium/iridium/core/page/pages"
	"github.com/goiridium/iridium/core/panel"
	"github.com/goiridium/iridium/network/middleware"
	"github.com/goiridium/iridium/network/sse"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
	"github.com/goiridium/iridium-laravel/iridiumtest"
)

// User is the test app's user. Role is what the abilities read.
type User struct {
	ID            int64     `json:"id"`
	Role          string    `json:"role"`
	Password      string    `json:"-"`
	RememberToken *string   `json:"-"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (u User) AuthIdentifier() string { return strconv.FormatInt(u.ID, 10) }
func (u User) AuthPassword() string   { return u.Password }
func (u User) AuthRememberToken() string {
	if u.RememberToken == nil {
		return ""
	}
	return *u.RememberToken
}

// The roles: an admin may do everything, an operator may manage the queues
// but not read what they carry, and a reader may do neither.
const (
	Admin    = "admin"
	Operator = "operator"
	Reader   = "reader"
)

// asked counts the checks of Manage.
var asked struct {
	sync.Mutex
	n int
}

// Manage allows admins and operators.
func Manage() auth.Ability[User] {
	return func(_ context.Context, u *User) error {
		asked.Lock()
		asked.n++
		asked.Unlock()
		if u.Role == Admin || u.Role == Operator {
			return nil
		}
		return auth.Deny("Only operators may manage the queues.")
	}
}

// Asked is how often Manage was checked since the last call.
func Asked() int {
	asked.Lock()
	defer asked.Unlock()
	n := asked.n
	asked.n = 0
	return n
}

// Read allows admins.
func Read() auth.Ability[User] {
	return func(_ context.Context, u *User) error {
		if u.Role == Admin {
			return nil
		}
		return auth.Deny("Only admins may read this.")
	}
}

var migrations = []db.Migration{
	{Name: "0001_create_users_table", Run: func(ctx context.Context) error {
		return schema.Create(ctx, "users", func(table *schema.Blueprint) {
			table.ID()
			table.String("role")
			table.String("password")
			table.RememberToken()
			table.Timestamps()
		})
	}},
	{Name: "0002_create_queue_tables", Run: queue.CreateTables},
	{Name: "0003_create_workflow_tables", Run: workflow.CreateTables},
}

// Panels gives the items of the panel at each path, such as "admin".
type Panels map[string]func() []pages.IPanelItem

// App is a running test app.
type App struct {
	*laraveltest.Client
	t    *testing.T
	sent *sent
}

var served *iridiumlaravel.Plugin

// Serve starts the app with panels, which the process's first call decides,
// and the jobs, workflows and listeners of options.
func Serve(t *testing.T, panels Panels, options laravel.Options, with ...laraveltest.Option) *App {
	t.Helper()
	plugin := iridiumlaravel.New(func(mux *http.ServeMux, cfg *iconfig.IridiumConfig) (*iridium.IridiumApp, error) {
		app, err := iridium.NewApp(cfg)
		if err != nil {
			return nil, err
		}
		for path, items := range panels {
			p := panel.New(mux).ID(path).Path(path).
				PanelItems(append([]pages.IPanelItem{example.GetDefaultDashboard()}, items()...)...).
				Middleware(middleware.Recovery, middleware.SecurityHeaders, middleware.CSRF).
				PanelMiddleware(middleware.Compression, middleware.Spa, middleware.ErrorPages)
			p.AuthMiddleware(middleware.RequireUserAccount)
			app.RegisterPanels(p)
		}
		return app, nil
	}).SignInWithLaravel[User]()
	served = plugin
	options.Middleware = func(m *laravel.Middleware, _ *config.Config) { m.Web.Append(auth.Session[User]{}) }
	options.Migrations = migrations
	options.Packages = []laravel.Package{plugin}
	env := laraveltest.Env(map[string]string{
		"DATABASE_URL":   "sqlite:storage/test.sqlite",
		"SESSION_DRIVER": "memory",
		"CACHE_STORE":    "memory",
		"WORKFLOW_STORE": "database",
	})
	app := &App{Client: iridiumtest.New(t, options, append([]laraveltest.Option{env, laraveltest.Queue("database")}, with...)...), t: t}
	app.sent = app.capture()
	return app
}

// As is a browser of its own, signed in as a new user with role.
func (a *App) As(role string) *laraveltest.Client {
	a.t.Helper()
	u := User{Role: role, Password: "x"}
	if err := model.Create(a.Client.Context(), &u); err != nil {
		a.t.Fatal(err)
	}
	return a.Client.NewBrowser().ActingAs(&u)
}

// Work runs what waits on the queue, as a worker does.
func (a *App) Work() {
	a.t.Helper()
	if res := a.Client.Command("queue:work --stop-when-empty"); res.Err != nil {
		a.t.Fatalf("queue:work: %v\n%s", res.Err, res.Stderr)
	}
}

// Act loads page, the one the user is on, and posts to an action, as htmx
// does. AssertToast and AssertRefreshed then see what the action sent, not
// what came before it.
func (a *App) Act(browser *laraveltest.Client, page, action string, values url.Values) *webtest.Response {
	a.t.Helper()
	loaded := browser.Get(page)
	a.sent.forget()
	return browser.WithoutRedirects().
		WithHeader("HX-Request", "true").
		WithHeader("HX-Current-URL", "http://localhost"+page).
		WithHeader("X-CSRF-Token", loaded.Header.Get("X-CSRF-Token")).
		Post(action, values)
}

var (
	stateField = regexp.MustCompile(`name="` + form.StateFieldName + `" value="([^"]*)"`)
	formAction = regexp.MustCompile(`hx-post="([^"]*/form/action[^"]*)"`)
)

// Submit opens the form an action shows in a modal on page, and submits it
// with values, as htmx does.
func (a *App) Submit(browser *laraveltest.Client, page, modal string, values url.Values) *webtest.Response {
	a.t.Helper()
	body := browser.WithHeader("HX-Request", "true").Get(modal).AssertOK().Body
	state, action := stateField.FindStringSubmatch(body), formAction.FindStringSubmatch(body)
	if state == nil || action == nil {
		a.t.Fatalf("no form at %s:\n%s", modal, body)
	}
	touched := slices.Sorted(maps.Keys(values))
	meta, err := json.Marshal(formstate.SubmissionMeta{Version: formstate.SubmissionMetaProtocolVersion, Touched: touched})
	if err != nil {
		a.t.Fatal(err)
	}
	values = maps.Clone(values)
	values.Set(form.StateFieldName, html.UnescapeString(state[1]))
	values.Set(form.MetaFieldName, string(meta))
	return a.Act(browser, page, html.UnescapeString(action[1]), values)
}

// Selected is the form a bulk action posts for the rows ids names.
func Selected(ids ...string) url.Values { return url.Values{"ids": {strings.Join(ids, ",")}} }

// sent is what Iridium's broker sent: toasts, and refreshes of tables.
type sent struct {
	mu        sync.Mutex
	toasts    strings.Builder
	refreshes []string
}

func (s *sent) forget() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.toasts.Reset()
	s.refreshes = nil
}

func (a *App) capture() *sent {
	got := &sent{}
	broker := served.App().Broker()
	broker.Relay(func(e sse.Envelope) {
		got.mu.Lock()
		defer got.mu.Unlock()
		if e.UserID == "" {
			got.refreshes = append(got.refreshes, strings.TrimPrefix(e.Key, "sync-"))
			return
		}
		var toast struct {
			Payload struct {
				HTML string `json:"html"`
			} `json:"payload"`
		}
		if err := json.Unmarshal([]byte(e.Content), &toast); err != nil {
			a.t.Errorf("a message to a user: %v: %s", err, e.Content)
		}
		got.toasts.WriteString(html.UnescapeString(toast.Payload.HTML))
	})
	a.t.Cleanup(func() { broker.Relay(nil) })
	return got
}

// AssertHeader fails the test unless res's header holds want. HX-Trigger has a
// table reload its rows, and HX-Location opens a page.
func (a *App) AssertHeader(res *webtest.Response, header, want string) {
	a.t.Helper()
	if got := res.Header.Get(header); !strings.Contains(got, want) {
		a.t.Errorf("%s is %q, without %s", header, got, want)
	}
}

// AssertToast fails the test unless a toast since the last call says want.
func (a *App) AssertToast(want ...string) {
	a.t.Helper()
	a.sent.mu.Lock()
	defer a.sent.mu.Unlock()
	for _, text := range want {
		if got := a.sent.toasts.String(); !strings.Contains(got, text) {
			a.t.Errorf("no toast says %q: %s", text, got)
		}
	}
	a.sent.toasts.Reset()
}

// AssertRefreshed fails the test unless the table feid was refreshed since
// the last call.
func (a *App) AssertRefreshed(feid string) {
	a.t.Helper()
	a.sent.mu.Lock()
	defer a.sent.mu.Unlock()
	if !slices.Contains(a.sent.refreshes, feid) {
		a.t.Errorf("%s wasn't refreshed: %q", feid, a.sent.refreshes)
	}
	a.sent.refreshes = nil
}
