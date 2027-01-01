// Package signintest tests SignInWithLaravel. A process serves one Iridium
// app, built by the first application's plugin, so these tests have a
// package of their own, whose app signs users in with Laravel's session.
// Each test's plugin carries its own options to the requests it serves.
package signintest

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/eventtest"
	"go.laravel.com/hash"
	"go.laravel.com/lang"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/rate"
	"go.laravel.com/routing"
	"go.laravel.com/schema"
	"go.laravel.com/web"
	"go.laravel.com/webtest"

	iconfig "github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core/context/ctxbase"
	"github.com/goiridium/iridium/core/iridium"
	"github.com/goiridium/iridium/core/page/example"
	"github.com/goiridium/iridium/core/panel"
	"github.com/goiridium/iridium/network/middleware"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
	"github.com/goiridium/iridium-laravel/iridiumtest"
)

// User is the test app's user. Its pointer doesn't implement Iridium's
// user.IUser, so the panels get an *iridiumlaravel.User[User].
type User struct {
	ID              int64      `json:"id"`
	Name            string     `json:"name"`
	Email           string     `json:"email"`
	EmailVerifiedAt *time.Time `json:"email_verified_at"`
	Password        string     `json:"-"`
	RememberToken   *string    `json:"-"`
	Admin           bool       `json:"admin"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

func (u User) AuthIdentifier() string { return strconv.FormatInt(u.ID, 10) }
func (u User) AuthPassword() string   { return u.Password }
func (u User) AuthRememberToken() string {
	if u.RememberToken == nil {
		return ""
	}
	return *u.RememberToken
}
func (u User) HasVerifiedEmail() bool       { return u.EmailVerifiedAt != nil }
func (u User) EmailForVerification() string { return u.Email }

const password = "correct horse battery staple"

var migrations = []db.Migration{{Name: "0001_create_users_table", Run: func(ctx context.Context) error {
	return schema.Create(ctx, "users", func(table *schema.Blueprint) {
		table.ID()
		table.String("name")
		table.String("email").Unique()
		table.Timestamp("email_verified_at").Nullable()
		table.String("password")
		table.Boolean("admin").Default(false)
		table.Text("two_factor").Nullable()
		table.RememberToken()
		table.Timestamps()
	})
}}}

// adminApp is a panel at /admin that requires sign-in, with two test routes
// beneath it: what Iridium makes of the request's user, and Iridium's own
// logout as a panel's menu action runs it.
func adminApp(mux *http.ServeMux, cfg *iconfig.IridiumConfig) (*iridium.IridiumApp, error) {
	mux.HandleFunc("GET /admin/_test/user", func(w http.ResponseWriter, r *http.Request) {
		ctx := ctxbase.NewContext(r, w)
		found, ok := ctx.User()
		switch u := found.(type) {
		case nil:
			fmt.Fprint(w, "iridium: guest")
		case *iridiumlaravel.User[User]:
			fmt.Fprintf(w, "iridium: user %s %s", u.GetID(), u.Model.Email)
		default:
			fmt.Fprintf(w, "iridium: unexpected %T (found %t)", u, ok)
		}
	})
	mux.HandleFunc("GET /admin/_test/logout", func(w http.ResponseWriter, r *http.Request) {
		ctx := ctxbase.NewContext(r, w)
		if err := ctx.LogoutUser(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	p := panel.New(mux).
		ID("admin").
		Path("admin").
		PanelItems(example.GetDefaultDashboard()).
		Middleware(middleware.Recovery, middleware.SecurityHeaders, middleware.CSRF).
		PanelMiddleware(middleware.Compression, middleware.Spa, middleware.ErrorPages)
	p.AuthMiddleware(middleware.RequireUserAccount)
	app, err := iridium.NewApp(cfg)
	if err != nil {
		return nil, err
	}
	return app.RegisterPanels(p), nil
}

// serve returns a client for an app that signs in to the admin panel through
// plugin. Its web routes are /whoami, which tells who Laravel has signed in,
// /ip, which tells the client's address, /app-logout, which logs out with
// Laravel, and any in routes.
func serve(t *testing.T, plugin *iridiumlaravel.Plugin, routes ...func(route *routing.Router)) *laraveltest.Client {
	t.Helper()
	return serveWith(t, plugin, laravel.Options{}, routes...)
}

// serveWith is serve for an app with options of its own. Unless they set the
// middleware, Laravel's session signs users in.
func serveWith(t *testing.T, plugin *iridiumlaravel.Plugin, options laravel.Options, routes ...func(route *routing.Router)) *laraveltest.Client {
	t.Helper()
	options.Routes = laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
		route.Get("/whoami", func(r *web.Request) *web.Response {
			return web.Text("laravel: user " + auth.ID(r))
		})
		route.Get("/ip", func(r *web.Request) *web.Response { return web.Text(r.IP()) })
		route.Get("/app-logout", func(r *web.Request) *web.Response {
			if err := auth.Logout(r); err != nil {
				return web.Fail(err)
			}
			return web.Text("logged out")
		})
		for _, add := range routes {
			add(route)
		}
	}}
	if options.Middleware == nil {
		options.Middleware = func(m *laravel.Middleware, _ *config.Config) { m.Web.Append(auth.Session[User]{}) }
	}
	options.Migrations = migrations
	options.Packages = []laravel.Package{plugin}
	return iridiumtest.New(t, options, laraveltest.Env(map[string]string{
		"DATABASE_URL":   "sqlite:storage/test.sqlite",
		"SESSION_DRIVER": "memory",
		"CACHE_STORE":    "memory",
		"BCRYPT_ROUNDS":  "4",
	}))
}

// createUser adds a verified user with the test password.
func createUser(t *testing.T, client *laraveltest.Client, email string, change ...func(*User)) User {
	t.Helper()
	hashed, err := hash.Make(client.Context(), password)
	if err != nil {
		t.Fatal(err)
	}
	verified := client.Now()
	u := User{Name: "Ada", Email: email, Password: hashed, EmailVerifiedAt: &verified}
	for _, c := range change {
		c(&u)
	}
	if err := model.Create(client.Context(), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

var tokenField = regexp.MustCompile(`name="_token" value="([^"]+)"`)

// signIn loads the sign-in page at page and posts its form, as a browser
// does, with the given fields on top of the form's token.
func signIn(t *testing.T, client *laraveltest.Client, page, email, pass string, fields ...string) *webtest.Response {
	t.Helper()
	return client.WithoutRedirects().Post(page, filledForm(t, client, page, email, pass, fields...))
}

// filledForm loads the sign-in page at page and fills in its form, with the
// given fields on top of the form's token.
func filledForm(t *testing.T, client *laraveltest.Client, page, email, pass string, fields ...string) url.Values {
	t.Helper()
	res := client.Get(page)
	m := tokenField.FindStringSubmatch(res.Body)
	if m == nil {
		t.Fatalf("GET %s answered %d without the sign-in form:\n%s", page, res.Status, res.Body)
	}
	form := url.Values{"_token": {html.UnescapeString(m[1])}, "email": {email}, "password": {pass}}
	for i := 0; i+1 < len(fields); i += 2 {
		form.Set(fields[i], fields[i+1])
	}
	return form
}

// location is a response's redirect: its Location, or an htmx response's
// HX-Redirect.
func location(t *testing.T, res *webtest.Response) string {
	t.Helper()
	if to := res.Header.Get("HX-Redirect"); to != "" {
		return to
	}
	to := res.Header.Get("Location")
	if to == "" {
		t.Fatalf("expected a redirect, got %d:\n%s", res.Status, res.Body)
	}
	if u, err := url.Parse(to); err == nil && u.Host != "" {
		return u.RequestURI()
	}
	return to
}

func expectLocation(t *testing.T, res *webtest.Response, want string) {
	t.Helper()
	if got := location(t, res); got != want {
		t.Errorf("redirected to %q, want %q", got, want)
	}
}

func TestOneSignInServesTheAppAndThePanels(t *testing.T) {
	client := serve(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User]())
	ada := createUser(t, client, "ada@example.com")
	direct := client.WithoutRedirects()

	// A guest goes to the sign-in page, with the page to come back to.
	guest := direct.Get("/admin/")
	expectLocation(t, guest, "/admin/login?to=%2Fadmin%2F")
	client.Get("/admin/_test/user").AssertSee("iridium: guest")

	expectLocation(t, signIn(t, client, "/admin/login?to=%2Fadmin%2F", ada.Email, password), "/admin/")

	direct.Get("/admin/").AssertOK()
	client.Get("/whoami").AssertSee("laravel: user " + ada.AuthIdentifier())
	client.Get("/admin/_test/user").AssertSee(fmt.Sprintf("iridium: user %d %s", ada.ID, ada.Email))
	// A signed-in user who opens the sign-in page goes on to the panel.
	expectLocation(t, direct.Get("/admin/login"), "/admin")
}

func TestALaravelLogoutSignsOutOfThePanels(t *testing.T) {
	client := serve(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User]())
	ada := createUser(t, client, "ada@example.com")
	signIn(t, client, "/admin/login", ada.Email, password)
	client.WithoutRedirects().Get("/admin/").AssertOK()

	client.Get("/app-logout").AssertSee("logged out")

	expectLocation(t, client.WithoutRedirects().Get("/admin/"), "/admin/login?to=%2Fadmin%2F")
	client.Get("/admin/_test/user").AssertSee("iridium: guest")
}

func TestTheAppNeedsNoLoginOfItsOwn(t *testing.T) {
	client := serve(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User]())
	page := client.Get("/admin/login").AssertOK()
	// Iridium's layout and styles, and Laravel's CSRF token.
	page.AssertSee("/static/assets/css/iridium.css").AssertSee(`name="_token"`).AssertSee(`data-login-container`)
	if got := page.Header.Get("Cache-Control"); !strings.Contains(got, "no-store") {
		t.Errorf("the sign-in page's Cache-Control is %q, want no-store", got)
	}

	// Laravel's CSRF check guards the form: a cross-site post without the
	// form's token is refused.
	client.WithoutRedirects().WithHeader("Sec-Fetch-Site", "cross-site").
		Post("/admin/login", url.Values{"email": {"ada@example.com"}, "password": {password}}).
		AssertForbidden().AssertHeader("X-CSRF-Error", "token-mismatch")
}

func TestWrongPasswordsGetAnErrorAndAreThrottled(t *testing.T) {
	client := serve(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User](iridiumlaravel.SignInLimit(rate.PerMinute(2))))
	ada := createUser(t, client, "ada@example.com")

	const guess = "not Ada's"
	res := signIn(t, client, "/admin/login?to=%2Fadmin%2Fposts", ada.Email, guess, "remember", "1")
	expectLocation(t, res, "/admin/login?to=%2Fadmin%2Fposts")
	page := client.Get("/admin/login?to=%2Fadmin%2Fposts")
	page.AssertSee("These credentials do not match our records.").AssertSee(`value="ada@example.com"`)
	if strings.Contains(page.Body, "not Ada") {
		t.Error("the sign-in page shows the password that was entered")
	}
	if !regexp.MustCompile(`name="remember" value="1" checked`).MatchString(page.Body) {
		t.Error(`"Remember me" isn't ticked again after a failed attempt`)
	}

	signIn(t, client, "/admin/login", ada.Email, guess)
	signIn(t, client, "/admin/login", ada.Email, password)
	if page := client.Get("/admin/login").Body; !regexp.MustCompile(`Too many login attempts\. Please try again in [1-9]\d* seconds\.`).MatchString(page) {
		t.Errorf("the sign-in page doesn't say how long to wait:\n%s", page)
	}
	client.Get("/whoami").AssertSee("laravel: user ") // no ID: still a guest
	if strings.Contains(client.Get("/whoami").Body, ada.AuthIdentifier()) {
		t.Error("a sign-in over the limit signed the user in")
	}
}

// Each attempt counts before its password is checked, so attempts sent at
// once can't all slip past the limit while their passwords are checked.
func TestAttemptsSentAtOnceStayWithinTheLimit(t *testing.T) {
	client := serve(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User](iridiumlaravel.SignInLimit(rate.PerMinute(2))))
	ada := createUser(t, client, "ada@example.com")

	browsers := make([]*laraveltest.Client, 8)
	forms := make([]url.Values, len(browsers))
	for i := range browsers {
		browsers[i] = client.NewBrowser()
		forms[i] = filledForm(t, browsers[i], "/admin/login", ada.Email, "wrong")
	}
	var sent sync.WaitGroup
	for i, browser := range browsers {
		sent.Go(func() { browser.WithoutRedirects().Post("/admin/login", forms[i]) })
	}
	sent.Wait()

	checked := 0
	for _, browser := range browsers {
		page := browser.Get("/admin/login")
		switch {
		case strings.Contains(page.Body, "These credentials do not match our records."):
			checked++
		case !strings.Contains(page.Body, "Too many login attempts"):
			t.Fatalf("an attempt got neither the wrong password's error nor the limit's:\n%s", page.Body)
		}
	}
	if checked != 2 {
		t.Errorf("%d of %d attempts sent at once had their password checked, want the limit's 2", checked, len(browsers))
	}
}

// signInEvents describes the sign-in events an app's listeners got, in order.
// It leaves out auth.UserAuthenticated, which every request of a signed-in
// user dispatches.
func signInEvents(dispatched *eventtest.Fake) []string {
	var got []string
	for _, e := range dispatched.Dispatched[any]() {
		switch e := e.(type) {
		case auth.LoginThrottled:
			got = append(got, fmt.Sprintf("throttled %s from %s, told to wait: %t", e.Login, e.IP, e.RetryAfter > 0))
		case auth.AttemptingLogin:
			got = append(got, fmt.Sprintf("attempting %s, remember: %t", e.Login, e.Remember))
		case auth.CredentialsValidated[User]:
			got = append(got, "right password for "+e.User.Email)
		case auth.LoginFailed[User]:
			who := "nobody"
			if e.User != nil {
				who = e.User.Email
			}
			got = append(got, fmt.Sprintf("failed %s: %s", e.Login, who))
		case auth.LoggedIn[User]:
			got = append(got, fmt.Sprintf("logged in %s, remember: %t", e.User.Email, e.Remember))
		}
	}
	return got
}

// An app that listens to Laravel's sign-in events, to warn of failed ones
// say, hears of those on a panel's sign-in page too.
func TestTheSignInPageDispatchesLaravelsEvents(t *testing.T) {
	admins := func(_ context.Context, u *User) error { return auth.Allow(u.Admin) }
	plugin := iridiumlaravel.New(adminApp).SignInWithLaravel[User](
		iridiumlaravel.Only(admins), iridiumlaravel.VerifiedEmail(), iridiumlaravel.SignInLimit(rate.PerMinute(1)))
	cases := []struct {
		name     string
		user     func(*User)
		password string
		want     []string
	}{
		{"signed in", func(u *User) { u.Admin = true }, password, []string{
			"attempting ada@example.com, remember: true",
			"right password for ada@example.com",
			"logged in ada@example.com, remember: true",
		}},
		{"wrong password", func(u *User) { u.Admin = true }, "wrong", []string{
			"attempting ada@example.com, remember: true",
			"failed ada@example.com: nobody",
		}},
		{"refused by Only", func(u *User) {}, password, []string{
			"attempting ada@example.com, remember: true",
			"right password for ada@example.com",
			"failed ada@example.com: ada@example.com",
		}},
		{"unverified", func(u *User) { u.Admin, u.EmailVerifiedAt = true, nil }, password, []string{
			"attempting ada@example.com, remember: true",
			"right password for ada@example.com",
			"failed ada@example.com: ada@example.com",
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			client := serve(t, plugin)
			ada := createUser(t, client, "ada@example.com", c.user)
			dispatched := eventtest.New(client)
			signIn(t, client, "/admin/login", ada.Email, c.password, "remember", "1")
			if got := signInEvents(dispatched); !slices.Equal(got, c.want) {
				t.Errorf("the app's listeners got %q, want %q", got, c.want)
			}
		})
	}

	t.Run("over the limit", func(t *testing.T) {
		client := serve(t, plugin)
		signIn(t, client, "/admin/login", "ada@example.com", "wrong")
		dispatched := eventtest.New(client)
		signIn(t, client, "/admin/login", "ada@example.com", "wrong")
		ip := client.Get("/ip").Body
		if got, want := signInEvents(dispatched), []string{"throttled ada@example.com from " + ip + ", told to wait: true"}; !slices.Equal(got, want) {
			t.Errorf("the app's listeners got %q, want %q", got, want)
		}
	})
}

// A listener that fails or panics doesn't keep anyone out: it is reported, as
// in Laravel's own sign-in.
func TestABrokenListenerDoesNotStopASignIn(t *testing.T) {
	errListener := errors.New("the listener failed")
	for name, listen := range map[string]func(context.Context, auth.AttemptingLogin) error{
		"error": func(context.Context, auth.AttemptingLogin) error { return errListener },
		"panic": func(context.Context, auth.AttemptingLogin) error { panic("the listener broke") },
	} {
		t.Run(name, func(t *testing.T) {
			var reported []error
			client := serveWith(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User](), laravel.Options{
				Listeners: []laravel.Listener{laravel.Listen(listen)},
				Errors:    web.Errors{Report: func(_ context.Context, err error) { reported = append(reported, err) }},
			})
			ada := createUser(t, client, "ada@example.com")
			expectLocation(t, signIn(t, client, "/admin/login", ada.Email, password), "/admin")
			client.Get("/whoami").AssertSee("laravel: user " + ada.AuthIdentifier())
			if len(reported) != 1 || !strings.Contains(reported[0].Error(), "the listener") {
				t.Errorf("reported %v, want the listener's failure", reported)
			}
		})
	}
}

// The limit ignores accents in the address, as Laravel's does: MySQL's
// default collations find ada@example.com for àda@example.com, so each
// spelling mustn't bring guesses of its own.
func TestTheLimitIgnoresAccents(t *testing.T) {
	client := serve(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User](iridiumlaravel.SignInLimit(rate.PerMinute(2))))
	ada := createUser(t, client, "ada@example.com")

	signIn(t, client, "/admin/login", "àda@example.com", "wrong")
	signIn(t, client, "/admin/login", "ÁDA@example.com", "wrong")
	signIn(t, client, "/admin/login", ada.Email, password)
	client.Get("/admin/login").AssertSee("Too many login attempts")
	client.Get("/whoami").AssertSee("laravel: user ") // no ID: still a guest
	if strings.Contains(client.Get("/whoami").Body, ada.AuthIdentifier()) {
		t.Error("a sign-in over the limit signed the user in")
	}
}

// An IPv6 client has a whole /64 network of addresses to guess from, so the
// limit counts the network, as Laravel's does.
func TestTheLimitCountsAnIPv6Network(t *testing.T) {
	client := serve(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User](iridiumlaravel.SignInLimit(rate.PerMinute(1))))
	ada := createUser(t, client, "ada@example.com")

	signIn(t, client.WithIP("2001:db8::1"), "/admin/login", ada.Email, "wrong")
	signIn(t, client.WithIP("2001:db8::2"), "/admin/login", ada.Email, password)
	client.Get("/admin/login").AssertSee("Too many login attempts")
	signIn(t, client.WithIP("2001:db8:0:1::1"), "/admin/login", ada.Email, password)
	client.Get("/whoami").AssertSee("laravel: user " + ada.AuthIdentifier())
}

// Laravel checks five passwords a minute whatever SignInLimit says, and
// starts over after a right one. The page doesn't for a user Only refuses,
// or an unlimited run of tries would tell that their password is right.
func TestALooserLimitDoesNotTellARefusedUsersPassword(t *testing.T) {
	admins := func(_ context.Context, u *User) error { return auth.Allow(u.Admin) }
	for name, pass := range map[string]string{"right password": password, "wrong password": "wrong"} {
		t.Run(name, func(t *testing.T) {
			client := serve(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User](
				iridiumlaravel.Only(admins), iridiumlaravel.SignInLimit(rate.PerHour(100))))
			bob := createUser(t, client, "bob@example.com")
			for range 5 {
				signIn(t, client, "/admin/login", bob.Email, pass)
				client.Get("/admin/login").AssertSee("These credentials do not match our records.")
			}
			signIn(t, client, "/admin/login", bob.Email, pass)
			client.Get("/admin/login").AssertSee("Too many login attempts")
		})
	}
}

// The app's own login and the panels' share Laravel's limit. Its error is on
// auth.Session's Username, and shows on this page's email field all the same.
func TestTheAppsFailedLoginsCountOnThePanelsToo(t *testing.T) {
	client := serveWith(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User](), laravel.Options{
		Middleware: func(m *laravel.Middleware, _ *config.Config) { m.Web.Append(auth.Session[User]{Username: "name"}) },
	}, func(route *routing.Router) {
		route.Get("/guess", func(r *web.Request) *web.Response {
			if err := auth.Attempt(r, "ada@example.com", "wrong", false); err != nil {
				return web.Text("refused")
			}
			return web.Text("signed in")
		})
	})
	createUser(t, client, "ada@example.com", func(u *User) { u.Name = "ada@example.com" })
	for range 5 {
		client.Get("/guess").AssertSee("refused")
	}
	signIn(t, client, "/admin/login", "ada@example.com", password)
	client.Get("/admin/login").AssertSee("Too many login attempts")
}

// Laravel's messages come in the request's language, from the app's
// translations.
// The sign-in page is in the request's language: Iridium's own text, and
// Laravel's messages as the app translates them.
func TestTheSignInPageIsInTheRequestsLanguage(t *testing.T) {
	plugin := iridiumlaravel.New(adminApp).SignInWithLaravel[User](iridiumlaravel.SignInLimit(rate.PerMinute(1)))
	client := serveWith(t, plugin, laravel.Options{
		Translations: fstest.MapFS{"fr.json": {Data: []byte(`{
			"Remember me": "Se souvenir de moi",
			"These credentials do not match our records.": "Ces identifiants sont inconnus.",
			"Too many login attempts. Please try again in :seconds seconds.": "Trop de tentatives. Attendez :seconds secondes."
		}`)}},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.Web.Append(auth.Session[User]{}, web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
				return next(r.WithContext(lang.WithLocale(r.Context(), "fr")))
			}))
		},
	})
	signIn(t, client, "/admin/login", "ada@example.com", "wrong")
	client.Get("/admin/login").AssertSee("Ces identifiants sont inconnus.").
		AssertSee("Bon retour").AssertSee("Adresse e-mail").AssertSee("Mot de passe").AssertSee("Se souvenir de moi")
	signIn(t, client, "/admin/login", "ada@example.com", "wrong")
	if page := client.Get("/admin/login").Body; !regexp.MustCompile(`Trop de tentatives\. Attendez [1-9]\d* secondes\.`).MatchString(page) {
		t.Errorf("the sign-in page doesn't say how long to wait in French:\n%s", page)
	}
}

func TestReturnsOnlyToPagesOfAPanel(t *testing.T) {
	cases := map[string]string{
		"%2Fadmin%2Fposts%3Fpage%3D2": "/admin/posts?page=2",
		"https%3A%2F%2Fevil.example":  "/admin",
		"%2F%2Fevil.example%2Fadmin":  "/admin",
		"%2F%5Cevil.example":          "/admin",
		"%2Felsewhere":                "/admin",
		"%2Fadmin%2F..%2Felsewhere":   "/admin",
		"%2Fadministrator":            "/admin",
		"javascript%3Aalert(1)":       "/admin",
	}
	for to, want := range cases {
		client := serve(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User]())
		ada := createUser(t, client, "ada@example.com")
		res := signIn(t, client, "/admin/login?to="+to, ada.Email, password)
		if got := location(t, res); got != want {
			t.Errorf("to=%s: redirected to %q, want %q", to, got, want)
		}
	}
}

func TestAGuestsHtmxRequestComesBackToItsPage(t *testing.T) {
	client := serve(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User]())
	ada := createUser(t, client, "ada@example.com")
	host := client.Get("/whoami").Request.Host

	res := client.WithoutRedirects().
		WithHeader("HX-Request", "true").
		WithHeader("HX-Current-Url", "http://"+host+"/admin/posts?page=2").
		Get("/admin/")
	login := res.Header.Get("HX-Redirect")
	if login != "/admin/login?to=%2Fadmin%2Fposts%3Fpage%3D2" {
		t.Fatalf("HX-Redirect is %q", login)
	}
	expectLocation(t, signIn(t, client, login, ada.Email, password), "/admin/posts?page=2")
}

func TestTheCSRFTokenChangesWithTheUser(t *testing.T) {
	client := serve(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User]())
	ada := createUser(t, client, "ada@example.com")
	direct := client.WithoutRedirects()

	before := direct.Get("/admin/").Header.Get("X-CSRF-Token")
	if before == "" {
		t.Fatal("a guest's request got no CSRF token")
	}
	signIn(t, client, "/admin/login", ada.Email, password)
	after := direct.Get("/admin/").AssertOK().Header.Get("X-CSRF-Token")
	if after == "" || after == before {
		t.Fatalf("the CSRF token is %q after signing in, %q before", after, before)
	}
	// A form the guest loaded can't post as the user.
	direct.WithHeader("X-CSRF-Token", before).Post("/admin/", url.Values{}).AssertForbidden()
}

func TestActingAsSignsInToThePanels(t *testing.T) {
	client := serve(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User]())
	ada := createUser(t, client, "ada@example.com")

	acting := client.ActingAs(&ada)
	acting.WithoutRedirects().Get("/admin/").AssertOK()
	acting.Get("/admin/_test/user").AssertSee(fmt.Sprintf("iridium: user %d", ada.ID))
}

// A request guard signs users in to the panels as the session does: here for
// an app behind a proxy that signs people in and names them in a header, with
// the session for everyone else.
func TestARequestGuardSignsInToThePanels(t *testing.T) {
	const proxyHeader = "X-Proxy-Email"
	proxyUser := func(r *web.Request) (*User, error) {
		email := r.Header.Get(proxyHeader)
		if email == "" {
			return nil, nil
		}
		u, err := model.Query[User]().WhereEq("email", email).First(r)
		return &u, err
	}
	options := laravel.Options{
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.Web.Append(auth.Session[User]{}, auth.Via(proxyUser).OrSession().Optional())
		},
	}
	client := serveWith(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User](), options)
	ada, bob := createUser(t, client, "ada@example.com"), createUser(t, client, "bob@example.com")

	proxied := client.NewBrowser().WithoutRedirects().WithHeader(proxyHeader, ada.Email)
	proxied.Get("/admin/").AssertOK()
	proxied.Get("/admin/_test/user").AssertSee(fmt.Sprintf("iridium: user %d %s", ada.ID, ada.Email))
	expectLocation(t, proxied.Get("/admin/login"), "/admin")
	// There is no session to end, so logging out goes back to the panel: the
	// proxy signs the user in again.
	link := location(t, proxied.Get("/admin/_test/logout"))
	expectLocation(t, proxied.Get(link), "/admin")

	// Without the header, the sign-in page and the session work as ever.
	direct := client.WithoutRedirects()
	expectLocation(t, direct.Get("/admin/"), "/admin/login?to=%2Fadmin%2F")
	expectLocation(t, signIn(t, client, "/admin/login", bob.Email, password), "/admin")
	client.Get("/admin/_test/user").AssertSee(fmt.Sprintf("iridium: user %d %s", bob.ID, bob.Email))
	expectLocation(t, direct.Get(location(t, direct.Get("/admin/_test/logout"))), "/admin")
	client.Get("/admin/_test/user").AssertSee("iridium: guest")

	// Only applies to the proxy's users too.
	only := iridiumlaravel.Only(func(_ context.Context, u *User) error { return auth.Allow(u.Email == ada.Email) })
	client = serveWith(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User](only), options)
	createUser(t, client, ada.Email)
	createUser(t, client, bob.Email)
	client.NewBrowser().WithHeader(proxyHeader, ada.Email).Get("/admin/_test/user").AssertSee("iridium: user")
	turnedAway := client.NewBrowser().WithHeader(proxyHeader, bob.Email)
	turnedAway.Get("/admin/_test/user").AssertSee("iridium: guest")
	turnedAway.Get("/admin/login").AssertForbidden().AssertSee("This account can't use this panel.")
	// The form signs in to the session, but the proxy's user still comes
	// first, so the page refuses them again.
	expectLocation(t, signIn(t, turnedAway, "/admin/login", ada.Email, password), "/admin")
	turnedAway.Get("/admin/login").AssertForbidden().AssertSee("This account can't use this panel.")
}

func TestLoggingOutOfAPanelEndsTheLaravelSession(t *testing.T) {
	client := serve(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User]())
	ada := createUser(t, client, "ada@example.com")
	signIn(t, client, "/admin/login", ada.Email, password)
	direct := client.WithoutRedirects()

	prefix := "/_iridium/logout/" + ada.AuthIdentifier() + "?"
	link := location(t, direct.Get("/admin/_test/logout"))
	if !strings.HasPrefix(link, prefix) || !strings.Contains(link, "signature=") {
		t.Fatalf("Iridium's logout went to %q, not a signed logout link", link)
	}
	// The link is signed: a changed one signs no one out.
	tampered := "/_iridium/logout/" + strconv.FormatInt(ada.ID+1, 10) + "?" + strings.TrimPrefix(link, prefix)
	direct.Get(tampered).AssertForbidden()
	client.Get("/whoami").AssertSee("laravel: user " + ada.AuthIdentifier())

	expectLocation(t, direct.Get(link), "/admin")
	if body := client.Get("/whoami").Body; strings.Contains(body, ada.AuthIdentifier()) {
		t.Fatalf("after the panel's logout, Laravel answers %q", body)
	}
	expectLocation(t, direct.Get("/admin/"), "/admin/login?to=%2Fadmin%2F")
}

func TestALogoutLinkForAnotherUserSignsNoOneOut(t *testing.T) {
	client := serve(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User]())
	ada := createUser(t, client, "ada@example.com")
	signIn(t, client, "/admin/login", ada.Email, password)
	// Outside a request, the link is on APP_URL's host, which its
	// signature covers.
	other := client.TemporarySignedRoute("iridium.logout", time.Minute, "user", ada.ID+1, "panel", "/admin")

	expectLocation(t, client.WithoutRedirects().Get(other), "/admin")
	client.Get("/whoami").AssertSee("laravel: user " + ada.AuthIdentifier())
}

func TestRememberMeSetsLaravelsCookie(t *testing.T) {
	client := serve(t, iridiumlaravel.New(adminApp).SignInWithLaravel[User]())
	ada := createUser(t, client, "ada@example.com")
	signIn(t, client, "/admin/login", ada.Email, password, "remember", "1").AssertCookiePresent("remember_web")
}

func TestVerifiedEmailTurnsAwayUnverifiedUsers(t *testing.T) {
	plugin := iridiumlaravel.New(adminApp).SignInWithLaravel[User](iridiumlaravel.VerifiedEmail())

	t.Run("without a verification page", func(t *testing.T) {
		client := serve(t, plugin)
		bob := createUser(t, client, "bob@example.com", func(u *User) { u.EmailVerifiedAt = nil })
		signIn(t, client, "/admin/login", bob.Email, password)
		client.Get("/admin/login").AssertSee("Verify your email address")
		if strings.Contains(client.Get("/whoami").Body, bob.AuthIdentifier()) {
			t.Error("an unverified user was signed in to Laravel without a verification page to go to")
		}
		// Signed in to the app some other way, they are still a guest.
		acting := client.ActingAs(&bob)
		acting.Get("/admin/_test/user").AssertSee("iridium: guest")
		acting.WithoutRedirects().Get("/admin/login").AssertForbidden().AssertSee("Verify your email address")
	})

	t.Run("with a verification page", func(t *testing.T) {
		client := serve(t, plugin, func(route *routing.Router) {
			route.Get("/verify-email", func(*web.Request) *web.Response { return web.Text("verify") }).Name("verification.notice")
		})
		bob := createUser(t, client, "bob@example.com", func(u *User) { u.EmailVerifiedAt = nil })
		expectLocation(t, signIn(t, client, "/admin/login", bob.Email, password), "/verify-email")
		client.Get("/whoami").AssertSee("laravel: user " + bob.AuthIdentifier())
		client.Get("/admin/_test/user").AssertSee("iridium: guest")
	})

	t.Run("verified users sign in", func(t *testing.T) {
		client := serve(t, plugin)
		ada := createUser(t, client, "ada@example.com")
		expectLocation(t, signIn(t, client, "/admin/login", ada.Email, password), "/admin")
		client.WithoutRedirects().Get("/admin/").AssertOK()
	})
}

func TestOnlyAdmitsTheUsersTheAbilityAllows(t *testing.T) {
	admins := func(_ context.Context, u *User) error { return auth.Allow(u.Admin) }
	plugin := iridiumlaravel.New(adminApp).SignInWithLaravel[User](iridiumlaravel.Only(admins))
	client := serve(t, plugin)
	ada := createUser(t, client, "ada@example.com", func(u *User) { u.Admin = true })
	bob := createUser(t, client, "bob@example.com")

	// Bob's right password fails as a wrong one would.
	signIn(t, client, "/admin/login", bob.Email, password)
	client.Get("/admin/login").AssertSee("These credentials do not match our records.")

	// Signed in to the app, Bob is refused with the form to switch accounts.
	acting := client.ActingAs(&bob)
	acting.Get("/admin/_test/user").AssertSee("iridium: guest")
	acting.WithoutRedirects().Get("/admin/login").AssertForbidden().AssertSee("can't use this panel").AssertSee(`name="_token"`)

	expectLocation(t, signIn(t, client.NewBrowser(), "/admin/login", ada.Email, password), "/admin")
}

func TestUseAppLoginSendsGuestsToTheAppsLogin(t *testing.T) {
	plugin := iridiumlaravel.New(adminApp).SignInWithLaravel[User](iridiumlaravel.UseAppLogin())
	client := serve(t, plugin, func(route *routing.Router) {
		route.Get("/login", func(*web.Request) *web.Response { return web.Text("the app's login") }).Name("login")
		route.Get("/test-login", func(r *web.Request) *web.Response {
			u, err := model.Query[User]().WhereEq("email", r.URL.Query().Get("email")).First(r)
			if err != nil {
				return web.Fail(err)
			}
			if err := auth.Login(r, &u, false); err != nil {
				return web.Fail(err)
			}
			return auth.RedirectIntended("/")
		})
	})
	ada := createUser(t, client, "ada@example.com")
	direct := client.WithoutRedirects()

	bounce := location(t, direct.Get("/admin/?page=2"))
	if bounce != "/_iridium/login?to=%2Fadmin%2F%3Fpage%3D2" {
		t.Fatalf("a guest went to %q", bounce)
	}
	expectLocation(t, direct.Get(bounce), "/login")
	// The app's login handler ends with auth.RedirectIntended.
	expectLocation(t, direct.Get("/test-login?email="+url.QueryEscape(ada.Email)), bounce)
	expectLocation(t, direct.Get(bounce), "/admin/?page=2")
	direct.Get("/admin/").AssertOK()
	// The plugin's own sign-in page isn't served.
	if res := direct.Get("/admin/login"); strings.Contains(res.Body, `name="_token"`) {
		t.Error("UseAppLogin still serves the plugin's sign-in page")
	}
}

func TestNameAsLoginServesTheAppsGuestsToo(t *testing.T) {
	plugin := iridiumlaravel.New(adminApp).SignInWithLaravel[User](iridiumlaravel.NameAsLogin())
	client := serve(t, plugin, func(route *routing.Router) {
		route.Get("/dashboard", func(*web.Request) *web.Response { return web.Text("the app's dashboard") }).
			Middleware(auth.Authenticate{})
	})
	ada := createUser(t, client, "ada@example.com")

	expectLocation(t, client.WithoutRedirects().Get("/dashboard"), "/admin/login")
	expectLocation(t, signIn(t, client, "/admin/login", ada.Email, password), "/dashboard")
	client.Get("/dashboard").AssertSee("the app's dashboard")
}

// unverifiable is a user type without email verification.
type unverifiable struct{ ID int64 }

func (u unverifiable) AuthIdentifier() string    { return strconv.FormatInt(u.ID, 10) }
func (u unverifiable) AuthPassword() string      { return "" }
func (u unverifiable) AuthRememberToken() string { return "" }

func TestMisconfigurationsStopTheApp(t *testing.T) {
	type Other struct{ User }
	cases := map[string]*iridiumlaravel.Plugin{
		"VerifiedEmail without auth.MustVerifyEmail": iridiumlaravel.New(adminApp).SignInWithLaravel[unverifiable](
			iridiumlaravel.VerifiedEmail()),
		"Only for another user type": iridiumlaravel.New(adminApp).SignInWithLaravel[User](
			iridiumlaravel.Only(func(context.Context, *Other) error { return nil })),
		"the Bare group": iridiumlaravel.New(adminApp).SignInWithLaravel[User]().InGroup(iridiumlaravel.Bare),
		"NameAsLogin with UseAppLogin": iridiumlaravel.New(adminApp).SignInWithLaravel[User](
			iridiumlaravel.NameAsLogin(), iridiumlaravel.UseAppLogin()),
	}
	for name, plugin := range cases {
		// Register checks the sign-in before it reads the registrar.
		if err := plugin.Register(&laravel.Registrar{}); err == nil {
			t.Errorf("%s: Register returned no error", name)
		} else {
			t.Logf("%s: %v", name, err)
		}
	}
}
