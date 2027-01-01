package iridiumlaravel

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime/debug"
	"time"

	iconfig "github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core/iridium"
	"github.com/goiridium/iridium/core/page/example"
	"github.com/goiridium/iridium/core/panel"
	"github.com/goiridium/iridium/core/report"
	"github.com/goiridium/iridium/network/middleware"
)

// errWidget is what /admin/_test/panic panics with, and what the widget of
// /admin/_test/widget does after its callback returned errSales.
var (
	errWidget = errors.New("the widget broke")
	errSales  = errors.New("no sales to show")
)

// readTimeout is the test app's read timeout, and maxUpload its limit on a
// form with uploads.
const (
	readTimeout = time.Second
	maxUpload   = 12 << 20
)

// AdminApp is the tests' Iridium app: a panel at /admin with Iridium's
// example dashboard, a route beneath it that reports what Iridium sees of a
// request, one that reads a request's body, and one that panics behind
// Iridium's Recovery. A process builds one Iridium app, from the first test
// that registers the plugin, so every test of the package serves this one.
func AdminApp(mux *http.ServeMux, cfg *iconfig.IridiumConfig) (*iridium.IridiumApp, error) {
	cfg.ReadTimeout = readTimeout
	cfg.MaxMultiPartFormSizeBytes = maxUpload
	mux.HandleFunc("POST /admin/_test/body", func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			fmt.Fprintf(w, "cut off: %v", err)
			return
		}
		fmt.Fprint(w, "read it all")
	})
	mux.Handle("GET /admin/_test/panic", middleware.Recovery(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(errWidget)
	})))
	// As Iridium reports a widget of a page: the page answers all the same.
	mux.HandleFunc("GET /admin/_test/widget", func(_ http.ResponseWriter, r *http.Request) {
		report.Failed(r, `widget "/admin/sales"`, errors.Join(errSales, &report.Panic{Value: errWidget, Stack: debug.Stack()}))
	})
	mux.HandleFunc("GET /admin/_test/request", func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		fmt.Fprintf(w, "addr=%s\n", host)
		for _, c := range r.Cookies() {
			fmt.Fprintf(w, "cookie %s=%s\n", c.Name, c.Value)
		}
	})
	p := panel.New(mux).
		ID("admin").
		Path("admin").
		PanelItems(example.GetDefaultDashboard()).
		Middleware(middleware.Recovery, middleware.SecurityHeaders, middleware.CSRF).
		PanelMiddleware(middleware.Compression, middleware.Spa, middleware.ErrorPages)
	app, err := iridium.NewApp(cfg)
	if err != nil {
		return nil, err
	}
	return app.RegisterPanels(p), nil
}
