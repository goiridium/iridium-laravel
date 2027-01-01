package iridiumlaravel

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/trace"

	laravel "go.laravel.com"
	"go.laravel.com/middleware"
	"go.laravel.com/tracing"
	"go.laravel.com/web"

	iconfig "github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core/report"
	"github.com/goiridium/iridium/i18n"
	"github.com/goiridium/iridium/network/routes"
	"github.com/goiridium/iridium/network/sse"

	"github.com/goiridium/iridium-laravel/internal/requestmemo"
)

// handler serves Iridium's mux on Laravel's router.
type handler struct {
	mux *http.ServeMux
	// next serves a request: mux, wrapped in the app's Middleware, so every
	// request carries the app (its config, guard, broker and centre), the
	// app's own routes on the mux included, as under Iridium's own server.
	next        http.Handler
	broker      *sse.Broker // the app's, whose streams end on shutdown
	names       *routeNames
	readTimeout time.Duration

	last    atomic.Pointer[http.Server]
	servers sync.Map // *http.Server: those that close Iridium's streams on shutdown
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.closeStreamsOnShutdown(r)
	boundBody(w, r, h.readTimeout)
	ctx := requestmemo.With(context.WithValue(r.Context(), iridiumRequest{}, true))
	if trace.SpanFromContext(ctx).IsRecording() {
		if name, ok := h.spanName(r); ok {
			var span tracing.Span
			ctx, span = tracing.Start(ctx, name)
			defer span.End()
		}
	}
	h.next.ServeHTTP(w, r.WithContext(ctx))
}

// spanName names the span of a request Laravel traces: Iridium's pattern
// for it, which names the page, where Laravel's span names only the mount
// (GET /admin/{path...}). An event stream, which lasts as long as its tab,
// gets none.
func (h *handler) spanName(r *http.Request) (string, bool) {
	_, pattern := h.mux.Handler(r)
	if h.names != nil && h.names.registered[pattern] {
		if _, nested := h.names.mux.Handler(r); nested != "" {
			pattern = nested
		}
	}
	if pattern == "" || strings.HasSuffix(pattern, routes.SSERoute) {
		return "", false
	}
	return pattern, true
}

// routeNames names requests by the patterns Iridium registered, its panels'
// nested muxes' included: Iridium's own mux knows a panel only by its
// catch-all. A pattern the app registered on that mux itself, before the
// plugin observed it, names its requests as it is.
type routeNames struct {
	mux        *http.ServeMux
	registered map[string]bool
}

// newRouteNames is the routeNames of patterns. Of two that conflict, in
// different muxes, the first names both.
func newRouteNames(patterns []string) *routeNames {
	names := &routeNames{mux: http.NewServeMux(), registered: map[string]bool{}}
	for _, pattern := range patterns {
		if names.registered[pattern] {
			continue
		}
		names.registered[pattern] = true
		func() {
			defer func() { _ = recover() }()
			names.mux.Handle(pattern, http.NotFoundHandler())
		}()
	}
	return names
}

// reportError is Iridium's ErrorReporter: it hands each error that failed
// an Iridium request to Laravel's error reporting. A panic goes as a
// *web.PanicError, as Laravel's kernel reports its own, or with one, where
// Iridium says more of it: the widget it was in, what failed before it.
func reportError(r *http.Request, err error) {
	if p, ok := errors.AsType[*report.Panic](err); ok {
		panicked := &web.PanicError{Value: p.Value, Stack: p.Stack}
		if err == error(p) {
			err = panicked
		} else {
			err = describedPanic{err, panicked}
		}
	}
	laravel.Report(r.Context(), err)
}

// describedPanic is a panic with the error that says where it happened.
type describedPanic struct {
	error
	panicked *web.PanicError
}

func (d describedPanic) Unwrap() []error { return []error{d.panicked, d.error} }

// closeStreamsOnShutdown has the server serving r end Iridium's event
// streams when it shuts down, as Iridium's own server does. A browser keeps
// a stream open for as long as its tab, and Laravel's shutdown waits for the
// requests in progress, so one open admin tab would otherwise hold a stopping
// server for its whole SERVER_SHUTDOWN_TIMEOUT. net/http puts the server in
// every request's context, and Laravel's request context keeps it.
func (h *handler) closeStreamsOnShutdown(r *http.Request) {
	srv, ok := r.Context().Value(http.ServerContextKey).(*http.Server)
	if !ok || h.last.Load() == srv {
		return
	}
	if _, seen := h.servers.LoadOrStore(srv, true); !seen {
		srv.RegisterOnShutdown(h.broker.Close)
	}
	h.last.Store(srv)
}

// boundBody gives r's body Iridium's read timeout, as Iridium's own server
// does with ReadTimeout. Laravel ends a request whose body stops arriving for
// SERVER_BODY_TIMEOUT, but a client that keeps sending a little never reaches
// that: this bounds the whole body. The deadline is lifted once the body is
// read, so a slow response isn't cut short, and a request without a body, such
// as an event stream, gets none.
func boundBody(w http.ResponseWriter, r *http.Request, timeout time.Duration) {
	if timeout <= 0 || r.ContentLength == 0 {
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(timeout))
}

// clientAddress gives Iridium the visitor's address that Laravel worked out
// from its trusted proxies (Middleware.TrustedProxies), as the request's
// RemoteAddr. Iridium counts sign-in attempts and event streams per client
// by RemoteAddr, which behind a proxy would be the proxy's for everyone.
func clientAddress(r *web.Request, next web.Next) *web.Response {
	ip := r.IP()
	host, port, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || ip == "" || ip == host {
		return next(r)
	}
	hr := r.Request.WithContext(r.Context())
	hr.RemoteAddr = net.JoinHostPort(ip, port)
	return next(r.WithHTTP(hr))
}

// CookieNames lists the cookies Iridium writes and reads with cfg: its
// session, CSRF and anonymous-ID cookies, and its locale cookie. Laravel's
// EncryptCookies must pass them through as they are. The plugin adds them to
// its Except list; an app that replaces EncryptCookies in its own Middleware
// option, which runs after the plugin's, adds them there:
//
//	m.Replace(middleware.EncryptCookies{Except: iridiumlaravel.CookieNames(admin.Config())})
func CookieNames(cfg *iconfig.IridiumConfig) []string {
	return []string{cfg.SessionCookieName(), cfg.CSRFCookieName(), cfg.AnonCookieName(), i18n.LocaleCookieName}
}

// exceptCookies adds names to the Except list of every EncryptCookies in m.
func exceptCookies(m *laravel.Middleware, names []string) {
	for _, stack := range []*web.Stack{&m.Global, &m.Web, &m.API} {
		for i, mw := range *stack {
			switch e := mw.(type) {
			case middleware.EncryptCookies:
				e.Except = withNames(e.Except, names)
				(*stack)[i] = e
			case *middleware.EncryptCookies:
				c := *e
				c.Except = withNames(e.Except, names)
				(*stack)[i] = &c
			}
		}
	}
}

// withNames returns a copy of list with the names it lacks appended.
func withNames(list, names []string) []string {
	out := slices.Clone(list)
	for _, name := range names {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// checkCookies warns once if Laravel's cookie encryption drops one of
// Iridium's cookies: the app replaced EncryptCookies without CookieNames in
// its Except list. Iridium then still reads its cookies from the request's
// raw Cookie header, which Laravel leaves as it came, but Laravel doesn't
// document that it does.
func checkCookies(names []string) web.Middleware {
	var warned atomic.Bool
	return web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
		if warned.Load() {
			return next(r)
		}
		for _, name := range names {
			if _, err := r.Request.Cookie(name); err != nil {
				continue // not sent
			}
			if _, err := r.Cookie(name); err == nil {
				continue // passed through
			}
			if warned.CompareAndSwap(false, true) {
				slog.WarnContext(r, "iridium: Laravel's EncryptCookies drops Iridium's cookies: add iridiumlaravel.CookieNames to its Except list",
					"cookie", name)
			}
			break
		}
		return next(r)
	})
}
