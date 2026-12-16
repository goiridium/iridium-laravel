package iridiumlaravel

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"go.laravel.com/auth"
	"go.laravel.com/rate"
	"go.laravel.com/str"
	"go.laravel.com/urls"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"github.com/goiridium/iridium/core/context/ctxkeys"

	"github.com/goiridium/iridium-laravel/internal/signinpage"
)

// Messages the sign-in page shows. failed and throttled are
// auth.AttemptThrottled's own; :seconds is the wait.
const (
	failed        = "These credentials do not match our records."
	throttled     = "Too many login attempts. Please try again in :seconds seconds."
	verifyAddress = "Verify your email address to continue: follow the link we sent you."
	noAccess      = "This account can't use this panel. Sign in with another account."
)

// signInForm is the sign-in page's form.
type signInForm struct {
	Email    string `json:"email" transform:"lowercase"`
	Password string `json:"password"`
	Remember bool   `json:"remember"`
}

func (f *signInForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Email, rule.Required, rule.Email),
		rule.Field(&f.Password, rule.Required),
	)
}

// show is the sign-in page. A user the panels admit goes on to the page
// they asked for. An unverified user goes to the app's "verification.notice"
// route if it has one, and a refused one gets 403, both with the form to
// sign in as someone else: sending them on would bring them straight back.
func (s *signIn) show(panelPath string) web.Handler {
	return func(r *web.Request) *web.Response {
		u, err := s.users.current(r)
		if err != nil {
			return web.Fail(err)
		}
		status, notice := http.StatusOK, ""
		switch s.judge(r, u) {
		case admitted:
			return web.Redirect(s.target(r.URL.Query().Get("to"), panelPath))
		case unverified:
			if urls.Has(r, "verification.notice") {
				return web.RedirectRoute("verification.notice")
			}
			status, notice = http.StatusForbidden, verifyAddress
		case refused:
			status, notice = http.StatusForbidden, noAccess
		}
		return s.render(r, panelPath, notice, status)
	}
}

// render renders the sign-in page with the errors and email address the
// last failed attempt flashed.
func (s *signIn) render(r *web.Request, panelPath, notice string, status int) *web.Response {
	page := signinpage.Page{
		Action: r.URL.RequestURI(),
		Token:  r.Session().Token(),
		Notice: notice,
		Errors: map[string][]string{},
	}
	for field, messages := range r.Session().Errors("").All() {
		page.Errors[field] = messages
	}
	if email, ok := r.Session().OldInput("email"); ok {
		page.Email, _ = email.(string)
	}
	if remember, ok := r.Session().OldInput("remember"); ok {
		page.Remember = remember != nil && remember != false && remember != "" && remember != "0"
	}
	// The page renders with the app's settings (its name and icon, its assets).
	ctx := context.WithValue(appContext(r.Context()), ctxkeys.PanelPath, panelPath)
	var html strings.Builder
	if err := page.Component().Render(ctx, &html); err != nil {
		return web.Fail(fmt.Errorf("iridium: rendering the sign-in page: %w", err))
	}
	return web.HTML(html.String()).WithStatus(status).WithHeader("Cache-Control", "no-store")
}

// store signs a user in from the sign-in page: Laravel validates the form,
// counts the attempt by email address and IP address, and checks the
// password through the app's Users provider; auth.Login then signs the user
// in, and the count is cleared. A user Only refuses fails as a wrong
// password does, so the page doesn't tell who may use the panel.
//
// It does what auth.AttemptThrottled does, with the panels' check of the user
// between the password and the login, so it dispatches the same events: an
// app that listens for failed sign-ins hears of the panels' too. The sign-in
// of a user the panels turn away fails as well. auth.Validate and auth.Login
// dispatch the events that aren't dispatched here.
//
// As in Laravel's own login throttling, the attempt counts before the
// password is checked, so attempts sent at once can't slip past the limit
// while their passwords are checked, and the key ignores accents, which
// MySQL's default collations ignore when they find the user.
func (s *signIn) store(panelPath string) web.Handler {
	return func(r *web.Request) *web.Response {
		form, err := r.Validate[signInForm]()
		if err != nil {
			return web.Fail(err)
		}
		key := "iridium-login:" + strings.ToLower(str.ASCII(strings.TrimSpace(form.Email))) + "|" + r.IP()
		if _, err := rate.Attempt(r, key, s.limit); err != nil {
			if tooMany, ok := errors.AsType[*rate.TooManyAttemptsError](err); ok {
				announce(r, auth.LoginThrottled{Login: form.Email, IP: r.IP(), RetryAfter: tooMany.RetryAfter})
				return web.Fail(tooMany.On("email", throttled))
			}
			return web.Fail(err)
		}
		announce(r, auth.AttemptingLogin{Login: form.Email, Remember: form.Remember})
		u, err := s.users.validate(r, form.Email, form.Password)
		if err != nil {
			return web.Fail(err)
		}
		standing := s.judge(r, u)
		if standing == guest || standing == refused {
			s.users.failed(r, form.Email, u)
			return web.Invalid("email", failed)
		}
		if err := rate.Clear(r, key); err != nil {
			return web.Fail(err)
		}
		if standing == unverified {
			if !urls.Has(r, "verification.notice") {
				s.users.failed(r, form.Email, u)
				return web.Invalid("email", verifyAddress)
			}
			if err := u.login(r, form.Remember); err != nil {
				return web.Fail(err)
			}
			return web.RedirectRoute("verification.notice")
		}
		if err := u.login(r, form.Remember); err != nil {
			return web.Fail(err)
		}
		if to := r.URL.Query().Get("to"); to != "" {
			return web.Redirect(s.target(to, panelPath))
		}
		return auth.RedirectIntended(panelPath)
	}
}

// logout ends the Laravel session, from the signed link LogoutURL makes,
// and goes back to the panel. A link made for another user, or for one a
// request guard signs in, signs no one out.
func (s *signIn) logout(r *web.Request) *web.Response {
	to := s.target(r.URL.Query().Get("panel"), s.firstPanel())
	if id := auth.ID(r); id != "" && id == r.PathValue("user") {
		if err := auth.Logout(r); err != nil {
			return web.Fail(err)
		}
	}
	return web.Redirect(to)
}

// bounce sends a user the app's login signed in back to their page. Its
// middleware, auth.Authenticate, sends guests to the app's login first.
func (s *signIn) bounce(r *web.Request) *web.Response {
	u, err := s.users.current(r)
	if err != nil {
		return web.Fail(err)
	}
	if s.judge(r, u) != admitted {
		return web.Abort(http.StatusForbidden)
	}
	return web.Redirect(s.target(r.URL.Query().Get("to"), s.firstPanel()))
}
