package iridiumlaravel_test

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
	"github.com/goiridium/iridium-laravel/iridiumtest"
)

// testDatabase is the database the tests' applications name: the plugin has
// no .env, and RefreshDatabase gives each client a SQLite database in memory.
var testDatabase = laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite:storage/test.sqlite"})

// serve returns a client for an application that serves AdminApp in group.
func serve(t *testing.T, group iridiumlaravel.Group, options laravel.Options, with ...laraveltest.Option) (*laraveltest.Client, *iridiumlaravel.Plugin) {
	t.Helper()
	plugin := iridiumlaravel.New(iridiumlaravel.AdminApp).InGroup(group)
	options.Packages = append(options.Packages, plugin)
	return iridiumtest.New(t, options, append([]laraveltest.Option{testDatabase}, with...)...), plugin
}

func TestServesThePanelInEitherGroup(t *testing.T) {
	for _, group := range []iridiumlaravel.Group{iridiumlaravel.Bare, iridiumlaravel.Web} {
		client, plugin := serve(t, group, laravel.Options{})
		res := client.Get("/admin").AssertOK()
		if res.Cookie("ir-csrf") == nil {
			t.Errorf("group %d: GET /admin set no ir-csrf cookie, so Iridium didn't answer it", group)
		}
		if got := plugin.Mounts(); !slices.Contains(got, "/admin") || !slices.Contains(got, "/static/assets/{path...}") {
			t.Errorf("group %d: mounts %q lack /admin or Iridium's assets", group, got)
		}
		client.Get("/static/assets/css/iridium.css").AssertOK()
	}
}

func TestEveryRegistrationMountsTheSameApp(t *testing.T) {
	first, plugin := serve(t, iridiumlaravel.Bare, laravel.Options{})
	// Laravel registers packages again for each application, and in every
	// process: the plugin mounts the app it built.
	second := iridiumtest.New(t, laravel.Options{Packages: []laravel.Package{plugin}}, testDatabase)
	first.Get("/admin").AssertOK()
	second.Get("/admin").AssertOK()

	_, other := serve(t, iridiumlaravel.Bare, laravel.Options{})
	if other.App() == nil || other.App() != plugin.App() {
		t.Error("another plugin built an Iridium app of its own: a process serves one")
	}
	if !slices.Equal(other.Mounts(), plugin.Mounts()) {
		t.Errorf("another plugin mounts %q, want %q", other.Mounts(), plugin.Mounts())
	}
}

func TestIridiumCookiesPassLaravelsCookieEncryption(t *testing.T) {
	options := laravel.Options{Routes: laravel.Routes{
		Web: func(route *routing.Router, _ *config.Config) {
			route.Get("/laravel-sees", func(r *web.Request) *web.Response {
				return web.Text(r.CookieValue("ir-session"))
			})
		},
	}}
	client, _ := serve(t, iridiumlaravel.Web, options)
	// As a browser sends it: Laravel's EncryptCookies tries to decrypt it
	// unless it is on its Except list.
	client.SetCookie("ir-session", "plain-value")

	if got := client.Get("/laravel-sees").AssertOK().Body; got != "plain-value" {
		t.Errorf("Laravel's view of ir-session is %q: EncryptCookies dropped it, so the plugin's exception is missing", got)
	}
	if got := client.Get("/admin/_test/request").AssertOK().Body; !strings.Contains(got, "cookie ir-session=plain-value\n") {
		t.Errorf("Iridium didn't get ir-session:\n%s", got)
	}
}

func TestStaticFilesSkipLaravelsSession(t *testing.T) {
	client, _ := serve(t, iridiumlaravel.Web, laravel.Options{})
	if client.NewBrowser().Get("/admin").AssertOK().Cookie("laravel_session") == nil {
		t.Fatal("GET /admin in the web group started no Laravel session")
	}
	res := client.NewBrowser().Get("/static/assets/css/iridium.css").AssertOK()
	if res.Cookie("laravel_session") != nil {
		t.Error("an Iridium asset started a Laravel session: /static should be in the bare group")
	}
}

// TestBuildingOpensNoConnection builds Iridium in a process of its own, on a
// Postgres URL that names a listener here, and checks nothing connected to
// it: Laravel builds Iridium in every command, `./app list` included.
func TestBuildingOpensNoConnection(t *testing.T) {
	const child = "IRIDIUMLARAVEL_TEST_BUILD_ON"
	if url := os.Getenv(child); url != "" {
		// With GORM, the one pool the build could open.
		plugin := iridiumlaravel.New(iridiumlaravel.AdminApp).WithGORM()
		laraveltest.New(t, laravel.Options{Packages: []laravel.Package{plugin}, Drivers: []db.Driver{postgres.Driver}},
			laraveltest.Env(map[string]string{"DATABASE_URL": url}))
		if plugin.App() == nil {
			t.Fatal("the plugin built no Iridium app")
		}
		return
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var connections atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			c.Close()
		}
	}()
	cmd := exec.Command(os.Args[0], "-test.run=^TestBuildingOpensNoConnection$", "-test.count=1")
	cmd.Env = append(os.Environ(), child+"=postgres://nobody@"+ln.Addr().String()+"/none")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building Iridium on Postgres: %v\n%s", err, out)
	}
	if n := connections.Load(); n != 0 {
		t.Errorf("building Iridium connected to the database %d times", n)
	}
}

func TestIridiumSeesTheVisitorBehindATrustedProxy(t *testing.T) {
	trusting := laravel.Options{Middleware: func(m *laravel.Middleware, _ *config.Config) {
		m.TrustedProxies = []string{"10.0.0.0/8"}
	}}
	for _, tc := range []struct {
		name    string
		options laravel.Options
		want    string
	}{
		{"trusted proxy", trusting, "addr=203.0.113.7\n"},
		{"untrusted peer", laravel.Options{}, "addr=10.1.2.3\n"},
	} {
		client, _ := serve(t, iridiumlaravel.Bare, tc.options)
		body := client.WithIP("10.1.2.3").WithHeader("X-Forwarded-For", "203.0.113.7").
			Get("/admin/_test/request").AssertOK().Body
		if !strings.HasPrefix(body, tc.want) {
			t.Errorf("%s: Iridium saw %q, want %q", tc.name, strings.SplitN(body, "\n", 2)[0], strings.TrimSpace(tc.want))
		}
	}
}

// Iridium reads its own forms. Laravel holds one with uploads to Iridium's
// MaxMultiPartFormSizeBytes, 12 MiB here, and any other body to 10 MiB.
func TestBodiesMayBeAsLargeAsIridiumTakes(t *testing.T) {
	client, _ := serve(t, iridiumlaravel.Web, laravel.Options{})
	for _, tc := range []struct {
		name, contentType string
		size              int
		want              string
	}{
		{"an upload within the limit", "multipart/form-data; boundary=x", 11 << 20, "read it all"},
		{"an upload over it", "multipart/form-data; boundary=x", 12<<20 + 1, "cut off"},
		{"a large form", "application/x-www-form-urlencoded", 10 << 20, "read it all"},
		{"a form over 10 MiB", "application/x-www-form-urlencoded", 10<<20 + 1, "cut off"},
	} {
		if got := client.PostBody("/admin/_test/body", tc.contentType, make([]byte, tc.size)).Body; !strings.HasPrefix(got, tc.want) {
			t.Errorf("%s was answered %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A client that sends a byte now and then never reaches Laravel's limit on a
// body that stops arriving, SERVER_BODY_TIMEOUT, so Iridium's read timeout has
// to end the request. The app serves a real connection, since a test client's
// requests have none to set a deadline on.
func TestABodyThatTricklesInIsCutOff(t *testing.T) {
	app, err := laravel.New(laravel.Options{
		Packages: []laravel.Package{iridiumlaravel.New(iridiumlaravel.AdminApp)},
		Drivers:  []db.Driver{sqlite.Driver},
		Env: config.NewEnv(map[string]string{
			"APP_ENV":             "testing",
			"APP_KEY":             "base64:" + base64.StdEncoding.EncodeToString(make([]byte, 32)),
			"DATABASE_URL":        "sqlite:storage/test.sqlite",
			"SERVER_BODY_TIMEOUT": "60",
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	start := time.Now()
	conn.SetDeadline(start.Add(10 * time.Second))
	fmt.Fprint(conn, "POST /admin/_test/body HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 1000\r\n\r\n")
	go func() {
		for { // until the test closes the connection
			if _, err := conn.Write([]byte("1")); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()

	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("a body that trickled in for %s got no answer: %v", time.Since(start).Round(time.Second), err)
	}
	defer res.Body.Close()
	if body, _ := io.ReadAll(res.Body); !strings.HasPrefix(string(body), "cut off") {
		t.Errorf("a body that trickled in was answered %d %q, want it cut off", res.StatusCode, body)
	}
}
