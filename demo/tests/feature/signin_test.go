package feature_test

import (
	"net/url"
	"strconv"
	"strings"
	"testing"

	"app/tests"
)

// TestOneSignInServesTheAppAndTheAdminPanel signs in on the admin panel's
// sign-in page, which signs in to the app too: there is one sign-in,
// Laravel's session.
func TestOneSignInServesTheAppAndTheAdminPanel(t *testing.T) {
	client := tests.New(t)
	admin := createAdmin(t, client)

	// A guest goes to the sign-in page, which brings them back.
	client.WithoutRedirects().Get("/admin/").AssertRedirect("/admin/login?to=%2Fadmin%2F")
	client.Get("/spike/whoami").AssertJSONPath("laravel_user", "")

	signIn(t, client.Client, admin.Email, "correct horse")
	client.WithoutRedirects().Get("/admin/").AssertOK()
	client.Get("/spike/whoami").AssertJSONPath("laravel_user", strconv.FormatInt(admin.ID, 10))
}

// TestActingAsSignsInToTheAdminPanel shows tests of the panel need no
// sign-in of their own: laraveltest's ActingAs is the panel's user too.
func TestActingAsSignsInToTheAdminPanel(t *testing.T) {
	client := tests.New(t)
	admin := createAdmin(t, client)

	client.ActingAs(&admin).WithoutRedirects().Get("/admin").AssertOK()
}

// TestLoggingOutOfTheAdminPanelLogsOutOfTheApp runs the user menu's "Log
// out", which sends the browser to a signed link that ends the Laravel
// session.
func TestLoggingOutOfTheAdminPanelLogsOutOfTheApp(t *testing.T) {
	client := tests.New(t)
	admin := createAdmin(t, client)
	signIn(t, client.Client, admin.Email, "correct horse")
	direct := client.WithoutRedirects()
	page := direct.Get("/admin").AssertOK()

	res := direct.
		WithHeader("HX-Request", "true").
		WithHeader("X-CSRF-Token", page.Header.Get("X-CSRF-Token")).
		Post("/admin/menu/menu-actions/logout", url.Values{}).AssertOK()
	link := res.Header.Get("HX-Redirect")
	if !strings.Contains(link, "/_iridium/logout/") || !strings.Contains(link, "signature=") {
		t.Fatalf("Log out sent the browser to %q, not to the signed logout link", link)
	}

	direct.Get(link).AssertRedirect("/admin")
	client.Get("/spike/whoami").AssertJSONPath("laravel_user", "")
	direct.Get("/admin/").AssertRedirect("/admin/login?to=%2Fadmin%2F")
}
