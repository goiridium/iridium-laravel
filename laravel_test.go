package iridiumlaravel_test

import (
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/postgres"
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
		m.Proxies = []string{"10.0.0.0/8"}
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
