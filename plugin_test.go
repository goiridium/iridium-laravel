package iridiumlaravel

import (
	"slices"
	"strings"
	"testing"

	"go.laravel.com/config"
)

func TestMountPaths(t *testing.T) {
	observed := []string{
		"/static/assets/",
		"/static/registered/",
		"/favicon.ico",
		"GET /admin",
		"GET /admin/{$}",
		"POST /admin/post/create/form/action",
		"GET /admin/post/{id}/edit",
		"/admin/ir/sse",
		"GET /ops/dashboard",
	}

	got := mountPaths(observed, false)
	want := []string{
		"/static/assets/{path...}",
		"/static/registered/{path...}",
		"/admin",
		"/admin/{path...}",
		"/ops",
		"/ops/{path...}",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("mountPaths:\n got  %q\n want %q", got, want)
	}

	if got := mountPaths(observed, true); !slices.Contains(got, "/favicon.ico") {
		t.Fatalf("mountPaths with favicon lacks /favicon.ico: %q", got)
	}
}

func TestDeriveKeys(t *testing.T) {
	master, err := decodeLaravelKey("base64:J63qRTDLub5NuZvP+kb8YIorGS6qFYHKVo6u7179stY=")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := derive(master, "iridium app key", 64)
	b, _ := derive(master, "iridium encryption key", 32)
	if a == b || a == "" || b == "" {
		t.Fatalf("derived keys must differ and be set: %q %q", a, b)
	}
	if _, err := decodeLaravelKey(""); err == nil {
		t.Fatal("an empty APP_KEY must be refused")
	}
}

func TestMissingSettings(t *testing.T) {
	cfg := &config.Config{}
	if got := missingSettings(cfg); !slices.Equal(got, []string{"APP_KEY", "DATABASE_URL"}) {
		t.Fatalf("missingSettings of an empty config: %q", got)
	}
	cfg.App.Key, cfg.Database.URL = "base64:x", "sqlite:db.sqlite"
	if got := missingSettings(cfg); len(got) != 0 {
		t.Fatalf("missingSettings of a full config: %q", got)
	}
}

// Each top-level mount is named, so urls.Route links to a panel.
func TestMountsAreNamedForLinks(t *testing.T) {
	for path, want := range map[string]string{
		"/admin":                   "iridium.admin",
		"/admin/{path...}":         "",
		"/static/assets/{path...}": "",
		"/favicon.ico":             "",
		"/files":                   "",
		"/login":                   "",
		"/logout":                  "",
	} {
		if got, _ := mountName(path); got != want {
			t.Errorf("mountName(%q) = %q, want %q", path, got, want)
		}
	}
	client, _ := observedClient(t)
	link := client.Route("iridium.admin")
	if !strings.HasSuffix(link, "/admin") {
		t.Fatalf("iridium.admin links to %q", link)
	}
	client.Get(link).AssertOK()
}
