package iridiumlaravel

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/middleware"
	"go.laravel.com/web"

	iconfig "github.com/goiridium/iridium/config"
)

func TestCookieNames(t *testing.T) {
	cfg := iconfig.New()
	if got, want := CookieNames(cfg), []string{"ir-session", "ir-csrf", "ir-anon-id", "iridium-locale"}; !slices.Equal(got, want) {
		t.Errorf("CookieNames = %q, want %q", got, want)
	}
	cfg.CookiePrefix = "shop-"
	if got := CookieNames(cfg); got[0] != "shop-session" {
		t.Errorf("CookieNames with a prefix = %q", got)
	}
}

func TestExceptCookies(t *testing.T) {
	shared := &middleware.EncryptCookies{Except: []string{"theme"}}
	m := &laravel.Middleware{
		Global: web.Stack{shared},
		Web:    web.Stack{middleware.EncryptCookies{Except: []string{"theme", "ir-csrf"}}, middleware.StartSession{}},
	}
	exceptCookies(m, []string{"ir-session", "ir-csrf"})

	if got := m.Web[0].(middleware.EncryptCookies).Except; !slices.Equal(got, []string{"theme", "ir-csrf", "ir-session"}) {
		t.Errorf("web stack's EncryptCookies.Except = %q", got)
	}
	if got := m.Global[0].(*middleware.EncryptCookies).Except; !slices.Equal(got, []string{"theme", "ir-session", "ir-csrf"}) {
		t.Errorf("global stack's EncryptCookies.Except = %q", got)
	}
	if !slices.Equal(shared.Except, []string{"theme"}) {
		t.Errorf("the app's own *EncryptCookies changed: %q", shared.Except)
	}
	if _, ok := m.Web[1].(middleware.StartSession); !ok {
		t.Error("other middleware moved")
	}
}

func TestSplitStatic(t *testing.T) {
	static, rest := splitStatic([]string{"/static/assets/{path...}", "/admin", "/admin/{path...}", "/statics"})
	if !slices.Equal(static, []string{"/static/assets/{path...}"}) || !slices.Equal(rest, []string{"/admin", "/admin/{path...}", "/statics"}) {
		t.Errorf("splitStatic = %q, %q", static, rest)
	}
}

// bodyServer serves requests whose bodies boundBody bounds by timeout. Its
// handler reads the body, then takes longer than timeout to answer, and
// sends what happened on results.
func bodyServer(t *testing.T, timeout time.Duration) (*httptest.Server, chan string) {
	results := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		boundBody(w, r, timeout)
		if _, err := io.ReadAll(r.Body); err != nil {
			results <- "read failed"
			return
		}
		select {
		case <-time.After(2 * timeout):
			results <- "answered"
			fmt.Fprint(w, "ok")
		case <-r.Context().Done():
			results <- "canceled"
		}
	}))
	t.Cleanup(srv.Close)
	return srv, results
}

func TestBoundBodyCutsOffASlowBody(t *testing.T) {
	srv, results := bodyServer(t, 200*time.Millisecond)
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Two bytes of the ten promised, then nothing.
	fmt.Fprintf(conn, "POST / HTTP/1.1\r\nHost: test\r\nContent-Length: 10\r\n\r\nab")
	select {
	case got := <-results:
		if got != "read failed" {
			t.Errorf("a stalled body: the handler %s, want its read to fail", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a stalled body was read for 5 s: no read deadline")
	}
}

func TestBoundBodyLiftsTheDeadlineOnceTheBodyIsRead(t *testing.T) {
	srv, results := bodyServer(t, 200*time.Millisecond)
	res, err := http.Post(srv.URL, "text/plain", strings.NewReader("all of it"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if got := <-results; got != "answered" {
		t.Errorf("a slow answer after reading the body: the handler was %s", got)
	}
}

func TestBoundBodyLeavesARequestWithoutABody(t *testing.T) {
	srv, results := bodyServer(t, 200*time.Millisecond)
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: test\r\n\r\n")
	if got := <-results; got != "answered" {
		t.Errorf("a GET answered slowly: the handler was %s", got)
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
}
