package signintest

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/eventtest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
	"github.com/goiridium/iridium-laravel/laraveldriver"
)

// Member is a user who can turn on two-factor authentication.
type Member struct {
	User
	TwoFactor *crypt.Encrypted[auth.TwoFactorCredentials] `json:"-"`
}

func (Member) TableName() string { return "users" }

func (m Member) TwoFactorAccount() string { return m.Email }
func (m Member) TwoFactorCredentials() *auth.TwoFactorCredentials {
	if m.TwoFactor == nil {
		return nil
	}
	return &m.TwoFactor.Value
}

// serveMembers is serve for an app of Members, with the challenge pages of
// Laravel's docs, whose handler goes on to /home unless a page was asked for.
func serveMembers(t *testing.T, plugin *iridiumlaravel.Plugin, routes ...func(route *routing.Router)) *laraveltest.Client {
	t.Helper()
	challenge := func(route *routing.Router) {
		route.Get("/home", func(*web.Request) *web.Response { return web.Text("home") }).Name("home")
		route.Middleware(auth.RedirectIfAuthenticated{}).Group(func(route *routing.Router) {
			route.Get("/two-factor-challenge", func(r *web.Request) *web.Response {
				u, err := auth.ChallengedUser[Member](r)
				if err != nil {
					return web.Fail(err)
				}
				if u == nil {
					return web.RedirectRoute("login")
				}
				return web.Text("enter a code, " + u.Email)
			}).Name("two-factor.challenge")
			route.Post("/two-factor-challenge", func(r *web.Request) *web.Response {
				form, err := r.Bind[struct {
					Code string `json:"code"`
				}]()
				if err != nil {
					return web.Fail(err)
				}
				if err := auth.CompleteTwoFactorChallenge(r, form.Code); err != nil {
					return web.Fail(err)
				}
				return auth.RedirectIntendedRoute("home")
			})
		})
	}
	return serveWith(t, plugin, laravel.Options{
		Middleware: func(m *laravel.Middleware, _ *config.Config) { m.Web.Append(auth.Session[Member]{}) },
	}, append(routes, challenge)...)
}

// createMember adds a verified Member with the test password and two-factor
// authentication on.
func createMember(t *testing.T, client *laraveltest.Client, email string) (Member, *auth.TwoFactorCredentials) {
	t.Helper()
	u := createUser(t, client, email)
	m, err := model.Find[Member](client.Context(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	credentials, err := auth.GenerateTwoFactorCredentials(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	m.TwoFactor = new(crypt.NewEncrypted(credentials))
	if err := model.Save(client.Context(), &m); err != nil {
		t.Fatal(err)
	}
	return m, &m.TwoFactor.Value
}

func expectGuest(t *testing.T, client *laraveltest.Client, id string) {
	t.Helper()
	if strings.Contains(client.Get("/whoami").Body, id) {
		t.Error("the user is signed in to the app")
	}
	client.Get("/admin/_test/user").AssertSee("iridium: guest")
}

// A password alone doesn't sign in a user with two-factor authentication on:
// the app's page asks for a code, and its handler then returns to the page of
// the panel the user asked for.
func TestTwoFactorUsersEnterACodeToReachThePanels(t *testing.T) {
	cases := []struct{ name, login, want string }{
		{"with a page to return to", "/admin/login?to=%2Fadmin%2F%3Fpage%3D2", "/admin/?page=2"},
		{"without one", "/admin/login", "/admin"},
		{"with a page outside the panels", "/admin/login?to=https%3A%2F%2Fevil.example", "/admin"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			client := serveMembers(t, iridiumlaravel.New(adminApp).SignInWithLaravel[Member]())
			ada, credentials := createMember(t, client, "ada@example.com")
			dispatched := eventtest.New(client)

			expectLocation(t, signIn(t, client, c.login, ada.Email, password, "remember", "1"), "/two-factor-challenge")
			expectGuest(t, client, ada.AuthIdentifier())
			if n := len(dispatched.Dispatched[auth.LoginFailed[Member]]()); n != 0 {
				t.Errorf("asking for a code counted as %d failed sign-ins", n)
			}

			code := url.Values{"code": {credentials.CurrentCode(client.Context())}}
			res := client.WithoutRedirects().Post("/two-factor-challenge", code)
			expectLocation(t, res, c.want)
			res.AssertCookiePresent("remember_web")
			client.Get("/whoami").AssertSee("laravel: user " + ada.AuthIdentifier())
			client.WithoutRedirects().Get("/admin/").AssertOK()
		})
	}
}

// A guest of the app's own page comes back to it, not to the panel.
func TestTwoFactorUsersComeBackToTheAppsPage(t *testing.T) {
	client := serveMembers(t, iridiumlaravel.New(adminApp).SignInWithLaravel[Member](iridiumlaravel.NameAsLogin()),
		func(route *routing.Router) {
			route.Get("/orders", func(*web.Request) *web.Response { return web.Text("orders") }).Middleware(auth.Authenticate{})
		})
	ada, credentials := createMember(t, client, "ada@example.com")

	expectLocation(t, client.WithoutRedirects().Get("/orders"), "/admin/login")
	expectLocation(t, signIn(t, client, "/admin/login", ada.Email, password), "/two-factor-challenge")
	code := url.Values{"code": {credentials.CurrentCode(client.Context())}}
	expectLocation(t, client.WithoutRedirects().Post("/two-factor-challenge", code), "/orders")
}

// An unverified user enters their code first, and then comes to the app's page
// that asks them to verify their email address, rather than to the panel.
func TestUnverifiedTwoFactorUsersVerifyTheirEmailAfterTheCode(t *testing.T) {
	client := serveMembers(t, iridiumlaravel.New(adminApp).SignInWithLaravel[Member](iridiumlaravel.VerifiedEmail()),
		func(route *routing.Router) {
			route.Get("/verify-email", func(*web.Request) *web.Response { return web.Text("verify") }).Name("verification.notice")
		})
	bob, credentials := createMember(t, client, "bob@example.com")
	bob.EmailVerifiedAt = nil
	if err := model.Save(client.Context(), &bob); err != nil {
		t.Fatal(err)
	}

	expectLocation(t, signIn(t, client, "/admin/login", bob.Email, password), "/two-factor-challenge")
	expectGuest(t, client, bob.AuthIdentifier())
	code := url.Values{"code": {credentials.CurrentCode(client.Context())}}
	expectLocation(t, client.WithoutRedirects().Post("/two-factor-challenge", code), "/admin")
	client.Get("/admin/").AssertSee("verify")
	client.Get("/admin/_test/user").AssertSee("iridium: guest")
}

// Editing a user in a panel writes the whole record, two-factor credentials
// included: they must stay as they are, or an edit would turn them off.
func TestEditingAUserKeepsTheirTwoFactorCredentials(t *testing.T) {
	client := serveMembers(t, iridiumlaravel.New(adminApp).SignInWithLaravel[Member]())
	ada, credentials := createMember(t, client, "ada@example.com")
	ctx, members := client.Context(), laraveldriver.New[Member]()

	edited, err := members.FindByID(ctx, ada.AuthIdentifier())
	if err != nil {
		t.Fatal(err)
	}
	edited.Name = "Ada Lovelace"
	if _, err := members.Update(ctx, edited); err != nil {
		t.Fatal(err)
	}
	client.Refresh(&ada)
	if ada.Name != "Ada Lovelace" {
		t.Errorf("the edit saved the name %q", ada.Name)
	}
	if got := ada.TwoFactorCredentials(); got == nil || got.CurrentCode(ctx) != credentials.CurrentCode(ctx) ||
		!slices.Equal(got.RecoveryCodes(), credentials.RecoveryCodes()) {
		t.Error("the edit changed the user's two-factor credentials")
	}
}

// The challenge lasts ten minutes. Its page then sends the user to the page
// named login, which says why they must sign in again.
func TestTheSignInPageSaysThatAChallengeExpired(t *testing.T) {
	client := serveMembers(t, iridiumlaravel.New(adminApp).SignInWithLaravel[Member](iridiumlaravel.NameAsLogin()))
	ada, _ := createMember(t, client, "ada@example.com")
	expectLocation(t, signIn(t, client, "/admin/login", ada.Email, password), "/two-factor-challenge")

	client.Travel(11 * time.Minute)
	client.Get("/two-factor-challenge").AssertSee("Your login has expired. Please log in again.").AssertSee("data-login-container")
}

// A user Only refuses fails as with a wrong password, two-factor or not: a
// request for a code would tell that the password is right.
func TestOnlyRefusesTwoFactorUsersBeforeTheCode(t *testing.T) {
	admins := func(_ context.Context, m *Member) error { return auth.Allow(m.Admin) }
	client := serveMembers(t, iridiumlaravel.New(adminApp).SignInWithLaravel[Member](
		iridiumlaravel.Only(admins), iridiumlaravel.NameAsLogin()))
	bob, _ := createMember(t, client, "bob@example.com")

	expectLocation(t, signIn(t, client, "/admin/login", bob.Email, password), "/admin/login")
	client.Get("/admin/login").AssertSee("These credentials do not match our records.")
	expectLocation(t, client.WithoutRedirects().Get("/two-factor-challenge"), "/admin/login")
}
