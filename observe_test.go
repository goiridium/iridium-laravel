package iridiumlaravel

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/goiridium/iridium-laravel/iridiumtest"
)

// observedClient is an app on the plugin whose spans end up in spans.
func observedClient(t *testing.T) (client *laraveltest.Client, spans *tracetest.InMemoryExporter) {
	t.Helper()
	spans = tracetest.NewInMemoryExporter()
	return iridiumtest.New(t, laravel.Options{
		Packages:       []laravel.Package{New(AdminApp)},
		TracerProvider: sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans)),
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite:storage/test.sqlite"})), spans
}

// A panic Iridium's Recovery catches reaches Laravel's error reporting, as
// one in Laravel's own handlers does.
func TestIridiumsPanicsReachLaravelsErrorReporting(t *testing.T) {
	client, _ := observedClient(t)
	client.Get("/admin/_test/panic").AssertStatus(http.StatusInternalServerError)
	client.AssertReported(errWidget)
}

// A widget that panics takes down only its place on the page. Laravel is told
// of the panic with its stack, of the widget it was in, and of the error the
// widget's callback returned before it.
func TestAWidgetsPanicIsReportedWithWhatFailedFirst(t *testing.T) {
	client, _ := observedClient(t)
	client.Get("/admin/_test/widget").AssertOK().AssertReported(errSales).AssertReported(errWidget).
		AssertReportedWhere(func(p *web.PanicError) bool { return p.Value == errWidget && len(p.Stack) > 0 }).
		AssertReportedWhere(func(err error) bool { return strings.Contains(err.Error(), `widget "/admin/sales" failed`) })
}

// Laravel's span for a request names only the mount; the plugin adds a
// child named by Iridium's route, except for event streams.
func TestIridiumsRoutesAreSpansInLaravelsTrace(t *testing.T) {
	client, spans := observedClient(t)
	for path, name := range map[string]string{
		"/admin/_test/request": "GET /admin/_test/request", // on Iridium's own mux
		"/admin/ir/nav":        "GET /admin/ir/nav",        // on the panel's
	} {
		spans.Reset()
		client.Get(path)
		var server, route *tracetest.SpanStub
		for _, s := range spans.GetSpans() {
			switch s.Name {
			case "GET /admin/{path...}":
				server = &s
			case name:
				route = &s
			}
		}
		if server == nil || route == nil {
			t.Errorf("GET %s: no server span and %q among %v", path, name, names(spans.GetSpans()))
			continue
		}
		if route.Parent.SpanID() != server.SpanContext.SpanID() {
			t.Errorf("GET %s: the route's span isn't a child of Laravel's", path)
		}
	}

	if _, ok := process.built.handler.spanName(httptest.NewRequest(http.MethodGet, "/admin/ir/sse", nil)); ok {
		t.Error("an event stream gets a span")
	}
}

func names(spans tracetest.SpanStubs) []string {
	out := make([]string, len(spans))
	for i, s := range spans {
		out[i] = s.Name
	}
	return out
}
