// Package iridiumlaravel serves Iridium admin panels inside a Laravel for Go
// application, as a Laravel package:
//
//	import iridiumlaravel "github.com/goiridium/iridium-laravel"
//
//	laravel.Options{
//		Packages: []laravel.Package{
//			iridiumlaravel.New(func(mux *http.ServeMux, cfg *config.IridiumConfig) (*iridium.IridiumApp, error) {
//				app, err := iridium.NewApp(cfg)
//				if err != nil {
//					return nil, err
//				}
//				return app.RegisterPanels(panels.NewAdminPanel(mux)), nil
//			}),
//		},
//	}
//
// Laravel registers its packages in every process it starts: the server,
// each queue worker and every console command. The first registration in a
// process builds the Iridium app. It fills Iridium's settings from Laravel's,
// opens GORM on Laravel's DATABASE_URL if WithGORM asks it to, builds the app
// with the builder and initializes it on a mux of its own. Every registration
// then mounts the paths Iridium registered on Laravel's router.
//
// Panels read and write the app's models through laraveldriver, on Laravel's
// own database pool. Iridium's GORM driver is opt-in (WithGORM).
//
// Iridium keeps its own sessions, CSRF protection and sign-in, so by default
// its routes are Laravel "bare" routes: no Laravel session, cookie encryption
// or CSRF check. SignInWithLaravel signs users in with Laravel's session
// instead, on Web routes.
package iridiumlaravel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/middleware"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	iconfig "github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core/auth/sessionguard"
	"github.com/goiridium/iridium/core/files"
	"github.com/goiridium/iridium/core/iridium"
	"gorm.io/gorm"

	"github.com/goiridium/iridium-laravel/internal/relay"
	"github.com/goiridium/iridium-laravel/laravelfiles"
)

// Group says which of Laravel's route groups Iridium's routes join.
type Group int

const (
	// Bare routes skip Laravel's session, cookie encryption and CSRF check.
	// Iridium brings its own, so this is the default.
	Bare Group = iota
	// Web routes run Laravel's web group (session, cookie encryption,
	// auth.Session), so auth.User reads Laravel's signed-in user in Iridium's
	// callbacks. Laravel's CSRF check is left out: Iridium checks its own.
	// Iridium's static files stay in the bare group, since they need no
	// session.
	Web
)

// Builder builds the Iridium app: its panels on mux, with cfg (keys, name,
// environment and the other settings Laravel has already filled in). Its
// error, such as iridium.NewApp's for a config that fails Validate, is
// Register's.
type Builder func(mux *http.ServeMux, cfg *iconfig.IridiumConfig) (*iridium.IridiumApp, error)

// Plugin is the Laravel package that serves an Iridium app.
//
// A process serves one Iridium app. Iridium keeps each app's state on the
// app (its configuration, guard, event broker and notification centre), but
// the plugin's package-level helpers (Refresh, Track, Live, the inbox's
// notification channel, DispatchBatch and StartWorkflow) run in jobs and
// listeners that know no app, so they reach the one the process built. The
// first Plugin to register in a process builds it, and every later
// registration, from that Plugin or another, mounts the same app. Another
// Plugin's builder and Config are then unused.
type Plugin struct {
	build   Builder
	cfg     *iconfig.IridiumConfig
	group   Group
	without []web.Middleware
	gorm    func(cfg *config.Config) (gorm.Dialector, error)
	favicon bool
	signIn  *signIn
	users   bool // Users
	relay   bool // RelayDatabase
	inbox   bool // Notifications

	built  *built
	mounts []string
}

// New returns the package serving the Iridium app build returns.
func New(build Builder) *Plugin {
	return &Plugin{build: build, cfg: iconfig.New()}
}

// Config is the Iridium configuration handed to the builder. Settings left at
// Iridium's defaults are filled from Laravel's when the app is built: the
// keys (derived from APP_KEY), the name, the environment, the time zone (UTC,
// as Laravel stores times), the log level, and relative storage paths, which
// are put under Laravel's base path. Iridium's cookie settings are kept: its
// defaults are stricter than Laravel's.
func (p *Plugin) Config() *iconfig.IridiumConfig { return p.cfg }

// InGroup sets the Laravel route group Iridium's routes join (Bare unless set).
func (p *Plugin) InGroup(g Group) *Plugin {
	p.group = g
	return p
}

// Without names more web-group middleware to skip on Iridium's routes in the
// Web group (Laravel's CSRF check is always skipped).
func (p *Plugin) Without(m ...web.Middleware) *Plugin {
	p.without = append(p.without, m...)
	return p
}

// Favicon serves Iridium's /favicon.ico (set with asset.Favicon) in place of
// the one in Laravel's public directory.
func (p *Plugin) Favicon() *Plugin {
	p.favicon = true
	return p
}

// WithGORM opens a GORM pool on Laravel's database when the app is built,
// for panels that use gormdriver: the builder passes DB to their drivers,
// gormdriver.New[T](plugin.DB()). Panels on laraveldriver need none of it: without
// WithGORM the plugin opens no GORM pool, and DB is nil.
//
// The pool is GORM's own, on a connection opened with Laravel's driver
// settings. It doesn't see a transaction on Laravel's pool, such as
// laraveltest's RefreshDatabase.
func (p *Plugin) WithGORM(opts ...GORMOption) *Plugin {
	o := gormOptions{dialector: dialectorFor}
	for _, opt := range opts {
		opt(&o)
	}
	p.gorm = o.dialector
	return p
}

// GORMOption configures the GORM pool WithGORM opens.
type GORMOption func(*gormOptions)

type gormOptions struct {
	dialector func(cfg *config.Config) (gorm.Dialector, error)
}

// GORMDialector replaces how WithGORM opens GORM from Laravel's
// configuration (sqlite: and postgres:// URLs are known).
func GORMDialector(fn func(cfg *config.Config) (gorm.Dialector, error)) GORMOption {
	return func(o *gormOptions) { o.dialector = fn }
}

// Users keeps Iridium's own sign-in and sessions, in the default Bare group,
// for Laravel's users: it makes the app's guard (Config().Guard) a
// sessionguard.Guard whose user.Provider finds users through users, the
// app's auth.Users provider (auth.ModelUsers[U]{} queries U's table by
// email), on each request's database. A user the provider stops finding is
// signed out on their next request. Iridium's callbacks get a *User[U],
// whose ID is AuthIdentifier.
//
// The guard rolls a user's session forward while they work, as sessionguard
// does by default; tune it through Config().Guard.(*sessionguard.Guard)
// (RefreshWindow, MaxLifetime, NoRefresh).
//
// Iridium's session isn't Laravel's: signing in to the panels doesn't sign
// in to the app, and its sessions and keys are Iridium's own (rotating
// APP_KEY signs everyone out of the panels). SignInWithLaravel shares one
// sign-in instead.
//
// Iridium's sign-in asks for a password only, so a user who turned on
// Laravel's two-factor authentication can't sign in to the panels: they are
// refused as with a wrong password, and the log says why. Use
// SignInWithLaravel for them.
func (p *Plugin) Users[U auth.Authenticatable](users auth.Users[U]) *Plugin {
	p.users = true
	p.cfg.Guard = sessionguard.New(provider[U]{users: users})
	return p
}

// DB is the *gorm.DB WithGORM opened, for gormdriver panels and the app's
// own GORM queries. It is set when the builder runs, so the builder can pass
// it to gormdriver.New. It is nil without WithGORM, and before Register.
func (p *Plugin) DB() *gorm.DB {
	if p.built == nil {
		return nil
	}
	return p.built.gormDB
}

// App is the Iridium app, nil before Register.
func (p *Plugin) App() *iridium.IridiumApp {
	if p.built == nil {
		return nil
	}
	return p.built.app
}

// Mounts lists the Laravel route patterns serving Iridium, after Register.
func (p *Plugin) Mounts() []string { return slices.Clone(p.mounts) }

// Register implements laravel.Package. It builds the Iridium app on the
// process's first call, and declares the app's routes, cookie exceptions and
// startup tick on every call.
func (p *Plugin) Register(app *laravel.Registrar) error {
	if err := p.checkSignIn(); err != nil {
		return err
	}
	// Named functions, so Laravel's event:list can name these listeners.
	app.Listeners(laravel.Listen(refreshDispatched),
		laravel.Listen(runCompleted), laravel.Listen(runFailed), laravel.Listen(runCancelled))
	app.Jobs(batchSucceeded{}, batchFailed{})
	if p.relay {
		app.Migrations(relay.Migration)
	}
	if p.inbox {
		app.Migrations(notificationsMigration, notificationsTitleMigration)
		app.NotificationChannels(NotificationChannel())
	}
	cfg := app.Config()
	app.Commands(commands(cfg.App.BasePath)...)
	laravelfiles.Configure(cfg.Filesystems)
	// Register runs for every command, key:generate and a fresh clone's first
	// run included: without a key or a database, leave Iridium out rather than
	// stop the command that would set them.
	if missing := missingSettings(cfg); len(missing) > 0 {
		slog.Warn("iridium: not serving the admin panels until these are set", "missing", missing)
		return nil
	}
	b, err := p.buildOnce(cfg)
	if err != nil {
		return err
	}
	p.built = b
	p.mounts = mountPaths(b.patterns, p.favicon)
	slog.Debug("iridium: mounting", "paths", p.mounts, "observed", len(b.patterns))

	names := CookieNames(b.cfg)
	app.Middleware(func(m *laravel.Middleware) { exceptCookies(m, names) })
	if b.by == p {
		app.Ticks(b.logs.tick())
	}
	if b.claim(cfg) {
		app.Ticks(sweepTick(b.cfg.RootFileTempStoragePath))
		app.Bare(fileRoute)
	}
	if p.relay {
		r := processRelay()
		relaying.Store(true)
		b.app.Broker().Relay(r.Publish)
		app.Ticks(relayTicks(r)...)
	}

	static, rest := splitStatic(p.mounts)
	app.Bare(p.routes(b, static, Bare))
	if p.group == Web {
		app.Web(p.routes(b, rest, Web))
	} else {
		app.Bare(p.routes(b, rest, Bare))
	}
	if p.signIn != nil {
		p.signIn.setPanels(panelsOf(b.app))
		app.Web(func(route *routing.Router, _ *config.Config) { p.signIn.routes(route) })
	}
	return nil
}

// sweepTick deletes, hourly in each server, the uploads abandoned a day
// before their form was saved: Iridium's own, under tempRoot, and those
// waiting on laravelfiles' temp disks.
func sweepTick(tempRoot string) laravel.Tick {
	return laravel.Tick{
		Name:   "iridium-temp-sweep",
		Every:  time.Hour,
		Jitter: 5 * time.Minute,
		When:   laravel.Host.IsServer,
		Run: func(ctx context.Context) error {
			return errors.Join(files.SweepTemp(tempRoot, files.DEFAULT_MAX_AGE), laravelfiles.Sweep(ctx, files.DEFAULT_MAX_AGE))
		},
	}
}

// fileRoute streams the stored files laravelfiles links to through the app
// (laravelfiles.URL), at signed links only.
func fileRoute(route *routing.Router, _ *config.Config) {
	route.Get(laravelfiles.RoutePath, laravelfiles.Serve).
		Name(laravelfiles.RouteName).
		Middleware(middleware.ValidateSignature{})
}

// checkSignIn returns SignInWithLaravel's configuration errors.
func (p *Plugin) checkSignIn() error {
	if p.signIn == nil {
		return nil
	}
	errs := p.signIn.errs
	if p.group != Web {
		errs = append(errs, errors.New("SignInWithLaravel needs the Web group, but InGroup set another"))
	}
	if p.users {
		errs = append(errs, errors.New("Users keeps Iridium's own sign-in, which SignInWithLaravel replaces: use one of them"))
	}
	if p.signIn.appLogin && p.signIn.nameAsLogin {
		errs = append(errs, errors.New(`NameAsLogin names the plugin's sign-in page "login", but UseAppLogin signs in on the app's`))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("iridium: %w", err)
	}
	return nil
}

// panelsOf lists app's panels.
func panelsOf(app *iridium.IridiumApp) []panelRef {
	var out []panelRef
	for _, p := range app.GetPanels() {
		out = append(out, panelRef{id: p.GetID(), path: p.GetPath()})
	}
	return out
}

// routes mounts paths on Laravel's router in group.
//
// Laravel's route timeout doesn't reach these routes: it covers a handler
// until it returns its response, and a standard handler runs afterwards, as
// that response's stream. So Iridium's event streams stay open, and a request
// body gets Iridium's own read timeout instead (see handler).
func (p *Plugin) routes(b *built, paths []string, group Group) func(*routing.Router, *config.Config) {
	return func(route *routing.Router, _ *config.Config) {
		if len(paths) == 0 {
			return
		}
		r := route.Limits(b.limits()).Middleware(web.MiddlewareFunc(limitUploads), web.MiddlewareFunc(clientAddress), web.MiddlewareFunc(carryRequest))
		if group == Web {
			r = r.Without(slices.Concat([]web.Middleware{middleware.ValidateCSRFToken{}}, p.without)...).
				Middleware(checkCookies(CookieNames(b.cfg)))
			if p.signIn != nil {
				r = r.Middleware(web.MiddlewareFunc(p.signIn.carry))
			}
		}
		for _, path := range paths {
			mounted := r.Handle(path, b.handler)
			if name, ok := mountName(path); ok {
				mounted.Name(name)
			}
		}
	}
}

// mountName is the route name of a mount that serves a top-level path, such
// as iridium.admin for /admin, so urls.Route links to a panel. Static files
// and catch-alls have none, nor does a path whose name the plugin's own
// routes have.
func mountName(path string) (string, bool) {
	segment := strings.TrimPrefix(path, "/")
	if segment == "" || strings.ContainsAny(segment, "/{.") {
		return "", false
	}
	name := "iridium." + segment
	switch name {
	case laravelfiles.RouteName, logoutName, bounceName:
		return "", false
	}
	return name, true
}

// mountPaths turns the ServeMux patterns Iridium registered into the fewest
// Laravel routes that cover them: each top-level path segment, as itself and
// everything beneath it. /static goes by its second segment, so the rest of
// /static stays the app's, and only the files beneath it are mounted: Laravel
// trims a trailing slash, so ServeMux would redirect /static/assets/ to itself.
// /favicon.ico is left to Laravel's public directory unless favicon is set.
func mountPaths(patterns []string, favicon bool) []string {
	var out []string
	add := func(p string) {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	for _, pattern := range patterns {
		if _, path, ok := strings.Cut(pattern, " "); ok {
			pattern = path
		}
		trimmed := strings.TrimPrefix(pattern, "/")
		segments := strings.Split(trimmed, "/")
		depth := 1
		if segments[0] == "static" && len(segments) > 1 {
			depth = 2
		}
		if segments[0] == "" || strings.Contains(segments[depth-1], "{") {
			continue
		}
		prefix := "/" + strings.Join(segments[:depth], "/")
		if prefix == "/favicon.ico" && !favicon {
			continue
		}
		if depth == 1 {
			add(prefix)
		}
		if len(segments) > depth || strings.HasSuffix(trimmed, "/") {
			add(prefix + "/{path...}")
		}
	}
	return out
}

// splitStatic parts Iridium's static files from its other mounts: they are
// served in the bare group whatever the plugin's group, so loading a page's
// assets reads and writes no Laravel session.
func splitStatic(mounts []string) (static, rest []string) {
	for _, m := range mounts {
		if strings.HasPrefix(m, "/static/") {
			static = append(static, m)
		} else {
			rest = append(rest, m)
		}
	}
	return static, rest
}
