// Package ownsessiontest tests Users: panels that keep Iridium's own sign-in
// and sessions, for Laravel's users. A process serves one Iridium app, so
// these tests have a package of their own.
package ownsessiontest

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/schema"
	"go.laravel.com/webtest"

	iconfig "github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core/context/ctxbase"
	"github.com/goiridium/iridium/core/form"
	"github.com/goiridium/iridium/core/formstate"
	"github.com/goiridium/iridium/core/iridium"
	"github.com/goiridium/iridium/core/page/example"
	"github.com/goiridium/iridium/core/page/pages"
	"github.com/goiridium/iridium/core/panel"
	"github.com/goiridium/iridium/network/middleware"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
	"github.com/goiridium/iridium-laravel/iridiumtest"
)

// User is the test app's user.
type User struct {
	ID            int64     `json:"id"`
	Name          string    `json:"name"`
	Email         string    `json:"email"`
	Password      string    `json:"-"`
	RememberToken *string   `json:"-"`
	Suspended     bool      `json:"suspended"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`

	TwoFactor *crypt.Encrypted[auth.TwoFactorCredentials] `json:"-"`
}

func (u User) AuthIdentifier() string { return strconv.FormatInt(u.ID, 10) }
func (u User) AuthPassword() string   { return u.Password }
func (u User) AuthRememberToken() string {
	if u.RememberToken == nil {
		return ""
	}
	return *u.RememberToken
}

func (u User) TwoFactorAccount() string { return u.Email }
func (u User) TwoFactorCredentials() *auth.TwoFactorCredentials {
	if u.TwoFactor == nil {
		return nil
	}
	return &u.TwoFactor.Value
}

// activeUsers is the app's Users provider: suspended users can't sign in,
// and are signed out. It returns a query's error as it is for a user it
// doesn't find, as Laravel's docs do.
type activeUsers struct{ auth.ModelUsers[User] }

func (activeUsers) Find(ctx context.Context, id string) (*User, error) {
	u, err := model.Query[User]().WhereEq("suspended", false).Find(ctx, id)
	return &u, err
}

func (activeUsers) FindForLogin(ctx context.Context, login string) (*User, error) {
	u, err := model.Query[User]().WhereEq("email", login).First(ctx)
	if err == nil && u.Suspended {
		return nil, auth.ErrUserNotFound
	}
	return &u, err
}

const password = "correct horse battery staple"

var migrations = []db.Migration{{Name: "0001_create_users_table", Run: func(ctx context.Context) error {
	return schema.Create(ctx, "users", func(table *schema.Blueprint) {
		table.ID()
		table.String("name")
		table.String("email").Unique()
		table.String("password")
		table.Boolean("suspended").Default(false)
		table.Text("two_factor").Nullable()
		table.RememberToken()
		table.Timestamps()
	})
}}}

// adminApp is a panel at /admin with Iridium's login page and a reports
// page that needs a user, and a test route that tells who the panel's user is.
func adminApp(mux *http.ServeMux, cfg *iconfig.IridiumConfig) (*iridium.IridiumApp, error) {
	mux.HandleFunc("GET /admin/_test/user", func(w http.ResponseWriter, r *http.Request) {
		ctx := ctxbase.NewContext(r, w)
		if u, ok := ctx.UserAs[*iridiumlaravel.User[User]](); ok {
			fmt.Fprintf(w, "iridium: user %s %s %s", u.GetID(), u.Model.Email, u.Model.Name)
			return
		}
		fmt.Fprint(w, "iridium: guest")
	})
	p := panel.New(mux).
		ID("admin").
		Path("admin").
		PanelItems(pages.NewCustomPanelPage("Reports", "/reports")).
		Middleware(middleware.Recovery, middleware.SecurityHeaders, middleware.CSRF).
		PanelMiddleware(middleware.Compression, middleware.Spa, middleware.ErrorPages)
	p.StandalonePages(example.UserLoginPage())
	p.AuthMiddleware(middleware.RequireUserAccount)
	app, err := iridium.NewApp(cfg)
	if err != nil {
		return nil, err
	}
	return app.RegisterPanels(p), nil
}

func serve(t *testing.T) *laraveltest.Client {
	t.Helper()
	plugin := iridiumlaravel.New(adminApp).Users[User](activeUsers{})
	options := laravel.Options{Migrations: migrations, Packages: []laravel.Package{plugin}}
	return iridiumtest.New(t, options, laraveltest.Env(map[string]string{
		"DATABASE_URL":  "sqlite:storage/test.sqlite",
		"CACHE_STORE":   "memory",
		"BCRYPT_ROUNDS": "4",
	}))
}

func createUser(t *testing.T, client *laraveltest.Client, email string) User {
	t.Helper()
	hashed, err := hash.Make(client.Context(), password)
	if err != nil {
		t.Fatal(err)
	}
	u := User{Name: "Ada", Email: email, Password: hashed}
	if err := model.Create(client.Context(), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

var (
	stateField = regexp.MustCompile(`name="` + form.StateFieldName + `" value="([^"]*)"`)
	formAction = regexp.MustCompile(`hx-post="([^"]*/form/action[^"]*)"`)
)

// signIn loads Iridium's login page at page and submits it as htmx does,
// returning the submission's response.
func signIn(t *testing.T, client *laraveltest.Client, page, email, pass string) *webtest.Response {
	t.Helper()
	loaded := client.Get(page).AssertOK()
	state := stateField.FindStringSubmatch(loaded.Body)
	action := formAction.FindStringSubmatch(loaded.Body)
	if state == nil || action == nil {
		t.Fatalf("no login form at %s:\n%s", page, loaded.Body)
	}
	meta, err := json.Marshal(formstate.SubmissionMeta{Version: formstate.SubmissionMetaProtocolVersion, Touched: []string{"Email", "Password"}})
	if err != nil {
		t.Fatal(err)
	}
	values := url.Values{
		form.StateFieldName: {html.UnescapeString(state[1])},
		form.MetaFieldName:  {string(meta)},
		"Email":             {email},
		"Password":          {pass},
	}
	return client.WithoutRedirects().
		WithHeader("HX-Request", "true").
		WithHeader("HX-Current-Url", "http://"+loaded.Request.Host+page).
		WithHeader("X-CSRF-Token", loaded.Header.Get("X-CSRF-Token")).
		Post(html.UnescapeString(action[1]), values)
}

func TestSignsInLaravelsUsersOnIridiumsLoginPage(t *testing.T) {
	client := serve(t)
	ada := createUser(t, client, "ada@example.com")

	login := client.WithoutRedirects().Get("/admin/reports?week=2").Header.Get("Location")
	if login != "/admin/login?return=%2Fadmin%2Freports%3Fweek%3D2" {
		t.Fatalf("a guest went to %q", login)
	}
	res := signIn(t, client, login, ada.Email, password)
	if got := res.Header.Get("HX-Redirect"); got != "/admin/reports?week=2" {
		t.Fatalf("signing in went to %q (status %d), want the page the guest asked for:\n%s", got, res.Status, res.Body)
	}
	client.WithoutRedirects().Get("/admin/reports?week=2").AssertOK()
	client.Get("/admin/_test/user").AssertSee(fmt.Sprintf("iridium: user %d ada@example.com Ada", ada.ID))
}

func TestTheAppsUsersProviderDecidesWhoSignsIn(t *testing.T) {
	client := serve(t)
	ada := createUser(t, client, "ada@example.com")
	bob := createUser(t, client, "bob@example.com")
	if err := model.Update(client.Context(), &bob, db.Values{"suspended": true}); err != nil {
		t.Fatal(err)
	}

	// The provider doesn't find suspended users: Bob can't sign in.
	if got := signIn(t, client, "/admin/login", bob.Email, password).Header.Get("HX-Redirect"); got != "" {
		t.Fatalf("a suspended user signed in, going to %q", got)
	}
	client.Get("/admin/_test/user").AssertSee("iridium: guest")

	// Nor is a signed-in user still signed in once suspended.
	other := client.NewBrowser()
	if got := signIn(t, other, "/admin/login", ada.Email, password).Header.Get("HX-Redirect"); got != "/admin" {
		t.Fatalf("signing in went to %q, want /admin", got)
	}
	other.Get("/admin/_test/user").AssertSee("iridium: user")
	if err := model.Update(client.Context(), &ada, db.Values{"suspended": true}); err != nil {
		t.Fatal(err)
	}
	other.Get("/admin/_test/user").AssertSee("iridium: guest")
	if !strings.HasPrefix(other.WithoutRedirects().Get("/admin/reports").Header.Get("Location"), "/admin/login") {
		t.Error("a suspended user's session still opens the panel")
	}
	client.AssertNothingReported()
}

// Iridium's sign-in asks for a password only, so a user with two-factor
// authentication on can't sign in with it, and turning it on ends the
// sessions they have, as it does Laravel's.
func TestTwoFactorUsersCantSignInWithAPasswordAlone(t *testing.T) {
	client := serve(t)
	ada := createUser(t, client, "ada@example.com")
	if got := signIn(t, client, "/admin/login", ada.Email, password).Header.Get("HX-Redirect"); got != "/admin" {
		t.Fatalf("signing in went to %q, want /admin", got)
	}
	client.Get("/admin/_test/user").AssertSee("iridium: user")

	credentials, err := auth.GenerateTwoFactorCredentials(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := model.Update(client.Context(), &ada, db.Values{"two_factor": new(crypt.NewEncrypted(credentials))}); err != nil {
		t.Fatal(err)
	}
	client.Get("/admin/_test/user").AssertSee("iridium: guest")
	other := client.NewBrowser()
	if got := signIn(t, other, "/admin/login", ada.Email, password).Header.Get("HX-Redirect"); got != "" {
		t.Errorf("a password alone signed in a user with two-factor authentication on, going to %q", got)
	}
	other.Get("/admin/_test/user").AssertSee("iridium: guest")
}

func TestUsersAndSignInWithLaravelDontMix(t *testing.T) {
	plugin := iridiumlaravel.New(adminApp).
		Users[User](activeUsers{}).
		SignInWithLaravel[User]()
	if err := plugin.Register(&laravel.Registrar{}); err == nil {
		t.Fatal("Register accepted Users with SignInWithLaravel")
	}
}
