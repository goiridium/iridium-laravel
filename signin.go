package iridiumlaravel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"reflect"
	"strings"
	"sync"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/event"
	"go.laravel.com/middleware"
	"go.laravel.com/rate"
	"go.laravel.com/routing"
	"go.laravel.com/urls"
	"go.laravel.com/web"

	iconfig "github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core/auth/guard"
	"github.com/goiridium/iridium/core/auth/user"
)

// SignInWithLaravel signs users in to the panels with Laravel's session:
// whoever Laravel's auth.Session[U] has signed in is the panels' user, and
// Iridium signs no one in or out itself (it keeps no session of its own). A
// Laravel logout, a changed password or a user the app's Users provider no
// longer finds counts on the next request.
//
// It puts Iridium's routes in the Web group, and serves a sign-in page at
// each panel's /login, so an app needs no login of its own: it renders the
// form, throttles attempts with Laravel's rate package, checks the
// password through the app's Users provider and signs in with
// auth.LoginWithTwoFactor. Logging out from a panel (ctx.LogoutUser) ends the
// Laravel session through a signed link. UseAppLogin sends users to the app's
// own login instead.
//
// A user who turned on Laravel's two-factor authentication goes from the
// sign-in page to the app's page for the code, the route named
// "two-factor.challenge", whose handler ends with auth.RedirectIntended or
// auth.RedirectIntendedRoute and so returns them to the panel.
//
// A request guard in the web middleware, such as auth.Via for a proxy that
// does single sign-on, signs users in to the panels too. Logging out ends only
// a session, so such a user is signed in again on their next request.
//
// Panels keep their middleware.RequireUserAccount and middleware.CSRF, and
// drop Iridium's login page (example.UserLoginPage): guests go to the
// sign-in page and come back to the page they asked for. The web middleware
// must include auth.Session[U]; requests fail with a server error until it
// does.
//
// The panels' user is the model itself when *U implements user.IUser, so
// ctx.UserAs[*models.User]() works in Iridium's callbacks. Otherwise it is a
// *User[U], whose ID is AuthIdentifier.
func (p *Plugin) SignInWithLaravel[U auth.Authenticatable](opts ...SignInOption) *Plugin {
	s := &signIn{users: laravelUsers[U]{}, limit: laravelLimit, userType: reflect.TypeFor[U]()}
	for _, opt := range opts {
		opt(s)
	}
	if s.verifiedEmail && !mustVerifyEmail[U]() {
		s.errs = append(s.errs, fmt.Errorf("VerifiedEmail needs %s to implement auth.MustVerifyEmail", s.userType))
	}
	if s.onlyType != nil && s.onlyType != s.userType {
		s.errs = append(s.errs, fmt.Errorf("Only's ability takes a *%s, but the panels sign in %s", s.onlyType, s.userType))
	}
	p.signIn = s
	p.group = Web
	return p
}

// SignInOption configures SignInWithLaravel.
type SignInOption func(*signIn)

// NameAsLogin also names the first panel's sign-in page "login", the route
// Laravel's auth.Authenticate sends guests to, so the app's own pages sign in
// there too. A sign-in without a page to return to then goes to the page
// auth.Authenticate saved (auth.RedirectIntended), or else to the panel.
func NameAsLogin() SignInOption {
	return func(s *signIn) { s.nameAsLogin = true }
}

// UseAppLogin signs users in on the app's own login page, the route named
// "login", in place of the plugin's. Guests go to /_iridium/login?to=<page>,
// which auth.Authenticate sends to "login" and saves as the page to return
// to; the app's login handler ends with auth.RedirectIntended (or
// auth.RedirectIntendedRoute), and /_iridium/login returns the user to the
// page. Throttling sign-ins and asking for a two-factor code are then the
// app's login handler's job: auth.Attempt does both.
func UseAppLogin() SignInOption {
	return func(s *signIn) { s.appLogin = true }
}

// VerifiedEmail admits only users who verified their email address (U
// implements auth.MustVerifyEmail): the panels treat the others as guests.
// The sign-in page sends them to the app's "verification.notice" route, or
// tells them to verify their address if the app has none.
func VerifiedEmail() SignInOption {
	return func(s *signIn) { s.verifiedEmail = true }
}

// Only admits only the users ability allows, a Laravel ability such as a
// policy method:
//
//	iridiumlaravel.Only(func(ctx context.Context, u *models.User) error {
//		return auth.Allow(u.IsAdmin)
//	})
//
// The panels treat everyone else as a guest. The sign-in page refuses their
// password as it does a wrong one, and answers a refused user already signed
// in to the app with 403 and a form to sign in as someone else. An error
// other than a denial (auth.Deny), or a panic, refuses too, and is logged.
func Only[U any, A ~func(ctx context.Context, user *U) error](ability A) SignInOption {
	return func(s *signIn) {
		s.onlyType = reflect.TypeFor[U]()
		s.only = func(ctx context.Context, model any) error {
			u, ok := model.(*U)
			if !ok {
				return fmt.Errorf("Only's ability takes a *%s, not a %T", s.onlyType, model)
			}
			return ability(ctx, u)
		}
	}
}

// SignInLimit sets how many failed sign-ins an email address may have from
// one IP address, or one IPv6 /64 network, on the plugin's sign-in page. The
// email address's case and accents don't matter. The counts live in Laravel's
// cache, so every server sharing it shares them.
//
// It adds to Laravel's own limit, rate.PerMinute(5), which counts the app's
// logins (auth.Attempt) and the panels' together and always applies: a
// stricter limit, or one over a longer time, makes a difference.
func SignInLimit(limit rate.Limit) SignInOption {
	return func(s *signIn) { s.limit = limit }
}

// Paths of the routes SignInWithLaravel adds outside the panels.
const (
	bouncePath = "/_iridium/login"
	logoutPath = "/_iridium/logout/{user}"
	logoutName = "iridium.logout"
	bounceName = "iridium.login"
	// logoutLifetime is how long a panel's logout link works: Iridium
	// sends the browser to it as soon as it is made.
	logoutLifetime = 10 * time.Minute
)

// signIn is a Plugin's SignInWithLaravel settings.
type signIn struct {
	users         accounts
	userType      reflect.Type
	nameAsLogin   bool
	appLogin      bool
	verifiedEmail bool
	limit         rate.Limit
	only          func(ctx context.Context, model any) error
	onlyType      reflect.Type
	errs          []error // configuration errors, which Register returns

	once   sync.Once
	panels []panelRef // the app's panels, set by the first Register
}

// panelRef is a panel the sign-in serves.
type panelRef struct{ id, path string }

// signInKey is the context key under which a registration's mounts carry its
// signIn, so Iridium's hooks, which the first registration installs for the
// whole process, apply the settings of the Plugin serving each request.
type signInKey struct{}

// accounts is what sign-in does with the app's user type, bound to it by
// SignInWithLaravel.
type accounts interface {
	// current returns the request's signed-in Laravel user, or nil for a
	// guest. It fails when the request has no authentication for the user
	// type, because the web middleware lacks auth.Session of that type.
	current(ctx context.Context) (account, error)
	// validate returns the user whose login and password match, or nil.
	validate(r *web.Request, login, password string) (account, error)
	// failed tells the app's listeners that a sign-in as login failed. u is
	// nil for a wrong password, and otherwise the user, whose password was
	// right, that the panels turned away.
	failed(ctx context.Context, login string, u account)
	// session has a route see the session's user alone, where the app's web
	// middleware may also sign users in with a request guard (auth.Via).
	session() web.Middleware
}

// account is one Laravel user of the type SignInWithLaravel names.
type account interface {
	model() any // the *U
	iridium() (user.IUser, error)
	verified() bool
	// login signs the user in to the session, or, for one with two-factor
	// authentication on, returns auth.ErrTwoFactorRequired.
	login(r *web.Request, remember bool) error
}

// standing is what the panels make of a request's Laravel user.
type standing int

const (
	guest standing = iota
	admitted
	unverified // VerifiedEmail, and the user hasn't verified their address
	refused    // Only's ability refused the user
)

// judge says whether the panels admit u.
func (s *signIn) judge(ctx context.Context, u account) standing {
	switch {
	case u == nil:
		return guest
	case s.verifiedEmail && !u.verified():
		return unverified
	case s.only != nil && !s.allows(ctx, u):
		return refused
	}
	return admitted
}

// allows runs Only's ability for u. An error that isn't a denial, or a
// panic, refuses u too, and is logged.
func (s *signIn) allows(ctx context.Context, u account) (ok bool) {
	defer func() {
		if p := recover(); p != nil {
			slog.ErrorContext(ctx, "iridium: Only's ability panicked, so the user is refused", "panic", p)
			ok = false
		}
	}()
	err := s.only(ctx, u.model())
	if err == nil {
		return true
	}
	if _, denied := errors.AsType[*auth.Denial](err); !denied {
		slog.ErrorContext(ctx, "iridium: Only's ability failed, so the user is refused", "error", err)
	}
	return false
}

// resolve is the guard's User: the request's Laravel user, if the panels
// admit them.
func (s *signIn) resolve(r *http.Request) (user.IUser, error) {
	u, err := s.users.current(r.Context())
	if err != nil {
		return nil, err
	}
	if s.judge(r.Context(), u) != admitted {
		return nil, nil
	}
	return u.iridium()
}

// loginURL is the guard's LoginURL: the sign-in page of the panel at
// panelPath, or with UseAppLogin the bounce to the app's login, returning to
// `to`.
func (s *signIn) loginURL(panelPath, to string) string {
	at := strings.TrimRight(panelPath, "/") + "/login"
	if s.appLogin {
		at = bouncePath
	}
	if to == "" {
		return at
	}
	return at + "?" + url.Values{"to": {to}}.Encode()
}

// logoutURL is where the guard's Logout sends the browser: a short-lived
// signed link to the logout route, bound to the user's ID, which ends the
// Laravel session. A request without a signed-in user, or a link that can't
// be made, goes back to the panel at panel.
func (s *signIn) logoutURL(r *http.Request, panel string) (link string) {
	id := auth.ID(r.Context())
	if id == "" {
		return panel
	}
	defer func() {
		if p := recover(); p != nil {
			slog.ErrorContext(r.Context(), "iridium: making the logout link panicked", "panic", p)
			link = panel
		}
	}()
	link, err := urls.TemporarySignedRoute(r.Context(), logoutName, logoutLifetime, "user", id, "panel", panel)
	if err != nil {
		slog.ErrorContext(r.Context(), "iridium: making the logout link failed", "error", err)
		return panel
	}
	return link
}

// firstPanel is the path of the app's first panel.
func (s *signIn) firstPanel() string {
	if len(s.panels) == 0 {
		return "/"
	}
	return s.panels[0].path
}

// target is where a sign-in returns to: to, if it is a local path to a
// page of a panel, and otherwise fallback.
func (s *signIn) target(to, fallback string) string {
	if to == "" || !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") || strings.ContainsAny(to, `\`) {
		return fallback
	}
	u, err := url.Parse(to)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Opaque != "" {
		return fallback
	}
	// Dot segments would leave the panel once the browser resolves them.
	if clean := path.Clean(u.Path); clean != u.Path && clean+"/" != u.Path {
		return fallback
	}
	for _, p := range s.panels {
		if u.Path == p.path || strings.HasPrefix(u.Path, p.path+"/") {
			return to
		}
	}
	return fallback
}

// laravelGuard is the app's guard.Guard under SignInWithLaravel: Laravel's
// session says who the user is. It applies the signIn of the registration
// whose mount serves each request (carry), and fallback's for any other.
type laravelGuard struct{ fallback *signIn }

var _ guard.Guard = laravelGuard{}

// settings is the signIn of the registration serving r.
func (g laravelGuard) settings(r *http.Request) *signIn {
	if found, ok := r.Context().Value(signInKey{}).(*signIn); ok {
		return found
	}
	return g.fallback
}

// User is the request's Laravel user, if the panels admit them.
func (g laravelGuard) User(r *http.Request) (user.IUser, error) {
	return g.settings(r).resolve(r)
}

// LoginURL is the panel's sign-in page, or with UseAppLogin the bounce to
// the app's login, returning to returnTo.
func (g laravelGuard) LoginURL(r *http.Request, panelPath, returnTo string) string {
	return g.settings(r).loginURL(panelPath, returnTo)
}

// Logout leaves the session alone and sends the browser to the signed link
// that ends it (see logoutURL): Laravel's session ends in Laravel's own
// route, which runs the web group's session middleware.
func (g laravelGuard) Logout(_ http.ResponseWriter, r *http.Request, panelPath string) (string, error) {
	return g.settings(r).logoutURL(r, panelPath), nil
}

// install makes s's guard the app's.
func (s *signIn) install(cfg *iconfig.IridiumConfig) {
	cfg.Guard = laravelGuard{fallback: s}
}

// carry is the mounts' middleware that hands Iridium's hooks this signIn.
func (s *signIn) carry(r *web.Request, next web.Next) *web.Response {
	return next(r.WithContext(context.WithValue(r.Context(), signInKey{}, s)))
}

// setPanels records the app's panels, the same on every registration.
func (s *signIn) setPanels(panels []panelRef) {
	s.once.Do(func() { s.panels = panels })
}

// routes adds the sign-in pages, the logout route and, with UseAppLogin, the
// bounce to the app's login, all in Laravel's web group with its CSRF check.
func (s *signIn) routes(route *routing.Router) {
	route.Get(logoutPath, s.logout).Middleware(middleware.ValidateSignature{}, s.users.session()).Name(logoutName)
	if s.appLogin {
		bounce := []web.Middleware{web.MiddlewareFunc(requireLoginRoute), auth.Authenticate{}}
		if s.verifiedEmail {
			bounce = append(bounce, auth.RequireVerifiedEmail{})
		}
		route.Get(bouncePath, s.bounce).Middleware(bounce...).Name(bounceName)
		return
	}
	for i, p := range s.panels {
		page := route.Get(p.path+"/login", s.show(p.path))
		if i == 0 && s.nameAsLogin {
			page.Name("login")
		} else {
			page.Name("iridium." + p.id + ".login")
		}
		route.Post(p.path+"/login", s.store(p.path)).Middleware(s.users.session())
	}
}

// requireLoginRoute fails the bounce in a way that names the fix when the
// app has no route named "login": auth.Authenticate would answer 401.
func requireLoginRoute(r *web.Request, next web.Next) *web.Response {
	if !urls.Has(r, "login") {
		return web.Fail(errors.New(`iridium: UseAppLogin needs a route named "login", the app's login page`))
	}
	return next(r)
}

// laravelUsers binds sign-in to the user type U.
type laravelUsers[U auth.Authenticatable] struct{}

func (laravelUsers[U]) current(ctx context.Context) (account, error) {
	u, err := signedIn[U](ctx)
	if err != nil || u == nil {
		return nil, err
	}
	return laravelUser[U]{u}, nil
}

func (laravelUsers[U]) validate(r *web.Request, login, password string) (account, error) {
	u, err := auth.Validate[U](r, login, password)
	if err != nil || u == nil {
		return nil, err
	}
	return laravelUser[U]{u}, nil
}

// failed dispatches auth.LoginFailed. Its User is nil for a wrong password,
// even one for an account that exists: auth.Validate doesn't say whose it was.
func (laravelUsers[U]) failed(ctx context.Context, login string, u account) {
	e := auth.LoginFailed[U]{Login: login}
	if u != nil {
		e.User, _ = u.model().(*U)
	}
	announce(ctx, e)
}

// session is a request guard that signs no one in, so Laravel falls back to the
// session's guard, which auth.LoginWithTwoFactor and auth.Logout need.
func (laravelUsers[U]) session() web.Middleware {
	return auth.Via(func(*web.Request) (*U, error) { return nil, nil }).OrSession().Optional()
}

// announce dispatches e, one of Laravel's sign-in events. As in Laravel's own
// sign-in, a listener's error or panic is reported and doesn't stop the
// sign-in.
func announce(ctx context.Context, e any) {
	defer func() {
		if p := recover(); p != nil {
			laravel.Report(ctx, fmt.Errorf("iridium: a listener of %T panicked: %v", e, p))
		}
	}()
	if err := event.Dispatch(ctx, e); err != nil {
		laravel.Report(ctx, err)
	}
}

// signedIn is auth.User[U], with its panic, for a request without
// authentication for U, turned into an error that names the fix.
func signedIn[U auth.Authenticatable](ctx context.Context) (u *U, err error) {
	defer func() {
		if p := recover(); p != nil {
			name := reflect.TypeFor[U]()
			err = fmt.Errorf("iridium: reading the signed-in %s: %v; SignInWithLaravel[%s] needs auth.Session[%s]{} in the web middleware", name, p, name, name)
		}
	}()
	return auth.User[U](ctx), nil
}

// laravelUser is a Laravel user of type U.
type laravelUser[U auth.Authenticatable] struct{ u *U }

func (l laravelUser[U]) model() any { return l.u }

func (l laravelUser[U]) iridium() (user.IUser, error) {
	if iu, ok := any(l.u).(user.IUser); ok {
		return iu, nil
	}
	return newUser(l.u)
}

func (l laravelUser[U]) verified() bool {
	if v, ok := any(*l.u).(auth.MustVerifyEmail); ok {
		return v.HasVerifiedEmail()
	}
	if v, ok := any(l.u).(auth.MustVerifyEmail); ok {
		return v.HasVerifiedEmail()
	}
	return true
}

func (l laravelUser[U]) login(r *web.Request, remember bool) (err error) {
	defer func() {
		if p := recover(); p != nil {
			name := reflect.TypeFor[U]()
			err = fmt.Errorf("iridium: signing in a %s: %v; SignInWithLaravel[%s] needs auth.Session[%s]{} in the web middleware", name, p, name, name)
		}
	}()
	return auth.LoginWithTwoFactor(r, l.u, remember)
}

// mustVerifyEmail reports whether U, or *U, implements auth.MustVerifyEmail.
func mustVerifyEmail[U any]() bool {
	t := reflect.TypeFor[auth.MustVerifyEmail]()
	return reflect.TypeFor[U]().Implements(t) || reflect.TypeFor[*U]().Implements(t)
}
