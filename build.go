package iridiumlaravel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"sync"
	"sync/atomic"

	"go.laravel.com/config"
	"go.laravel.com/web"

	iconfig "github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core/iridium"
	"github.com/goiridium/iridium/network/sse"
	"gorm.io/gorm"
)

// process holds the Iridium app this process serves, built by the first
// Register (see Plugin).
var process struct {
	once  sync.Once
	built *built
	err   error
}

// current is process.built once it is built, for the package-level helpers
// (Refresh, the relay, the inbox's channel) that run outside a registration.
var current atomic.Pointer[built]

// processApp is the app this process serves, or nil before it is built (in
// a command that runs before the key is set, say).
func processApp() *iridium.IridiumApp {
	if b := current.Load(); b != nil {
		return b.app
	}
	return nil
}

// processBroker is the process's app's broker, or nil before it is built.
func processBroker() *sse.Broker {
	if app := processApp(); app != nil {
		return app.Broker()
	}
	return nil
}

// appContext is ctx carrying the process's app (its config, broker and
// notification centre), for work outside Iridium's requests: a job, a
// listener, a Laravel handler.
func appContext(ctx context.Context) context.Context {
	if app := processApp(); app != nil {
		return app.Context(ctx)
	}
	return ctx
}

// built is an Iridium app, built and initialized.
type built struct {
	by       *Plugin
	cfg      *iconfig.IridiumConfig
	app      *iridium.IridiumApp
	mux      *http.ServeMux
	gormDB   *gorm.DB
	patterns []string
	logs     *iridiumLog
	handler  *handler

	mu        sync.Mutex
	sharedFor *config.Config // the app the shared routes and ticks were last registered in
}

// claim reports whether the routes and ticks every app needs once, whichever
// of its plugins registers first, are still to register in the app cfg
// configures.
func (b *built) claim(cfg *config.Config) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sharedFor == cfg {
		return false
	}
	b.sharedFor = cfg
	return true
}

// buildOnce returns the process's Iridium app, which p builds if no Plugin
// has yet. A failed build fails every later call too.
func (p *Plugin) buildOnce(cfg *config.Config) (*built, error) {
	process.once.Do(func() {
		process.built, process.err = p.buildApp(cfg)
		if process.err == nil {
			current.Store(process.built)
		}
	})
	if process.err != nil {
		return nil, process.err
	}
	if process.built.by != p {
		slog.Debug("iridium: mounting the app another plugin built, since a process serves one Iridium app")
	}
	return process.built, nil
}

// buildApp builds and initializes the Iridium app. It opens no connection:
// Laravel builds it in every process, `./app list` included. (With WithGORM,
// GORM's SQLite dialector reads the database file's SQLite version, though.)
func (p *Plugin) buildApp(cfg *config.Config) (*built, error) {
	b := &built{by: p, cfg: p.cfg, logs: installLog()}
	defer b.logs.built()
	if err := configure(cfg, p.cfg, b.logs.warn); err != nil {
		return nil, err
	}
	if p.gorm != nil {
		gdb, err := p.openGORM(cfg)
		if err != nil {
			return nil, fmt.Errorf("iridium: opening GORM on DATABASE_URL: %w", err)
		}
		b.gormDB = gdb
	}
	// The builder's panels reach the GORM pool through p.DB.
	p.built = b
	defer func() {
		if b.app == nil {
			p.built = nil
		}
	}()

	if p.signIn != nil {
		p.signIn.install(p.cfg)
	}
	b.mux = http.NewServeMux()
	app, err := p.callBuilder(b.mux)
	if err != nil {
		return nil, err
	}
	b.app = app
	if p.inbox {
		b.app.PersistedNotifications(inboxCentre())
	}
	b.app.ObserveRoutes(func(pattern string) { b.patterns = append(b.patterns, pattern) })
	b.app.Initialize(b.mux)
	b.handler = &handler{mux: b.mux, next: b.app.Middleware(b.mux), broker: b.app.Broker(), names: newRouteNames(b.patterns), readTimeout: p.cfg.GetReadTimeout()}
	return b, nil
}

// callBuilder runs the builder, whose error (iridium.NewApp's for a config
// that fails its Validate, say) is Register's.
func (p *Plugin) callBuilder(mux *http.ServeMux) (*iridium.IridiumApp, error) {
	app, err := p.build(mux, p.cfg)
	if err != nil {
		return nil, fmt.Errorf("iridium: building the app: %w", err)
	}
	if app == nil {
		return nil, errors.New("iridium: the builder returned no app")
	}
	return app, nil
}

// limits are Iridium's own caps on what it reads, for Laravel to enforce
// too: a multipart body up to MaxMultiPartFormSizeBytes (see limitUploads),
// and any other body up to the 10 MiB Iridium allows a URL-encoded form.
// Laravel parses no body on these routes, so its caps on field and file
// counts are lifted.
func (b *built) limits() web.Limits {
	uploads := b.cfg.MaxMultiPartFormSizeBytes
	if uploads <= 0 {
		uploads = iconfig.New().MaxMultiPartFormSizeBytes
	}
	return web.Limits{Body: 10 << 20, Uploads: uploads, Fields: web.NoLimit, Files: web.NoLimit}
}

// limitUploads holds a multipart form to the route's limit on uploads.
// Laravel applies that limit only to a form it parses itself, and Body to one
// that Iridium does.
func limitUploads(r *web.Request, next web.Next) *web.Response {
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && mediaType == "multipart/form-data" {
		limits := r.Limits()
		limits.Body = limits.Uploads
		r.SetLimits(limits)
	}
	return next(r)
}
