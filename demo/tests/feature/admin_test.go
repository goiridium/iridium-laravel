package feature_test

import (
	"cmp"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"
	"golang.org/x/net/html"

	"github.com/goiridium/iridium/core/form"
	"github.com/goiridium/iridium/core/formstate"

	"app/database/factories"
	"app/models"
	"app/tests"
)

// TestAdminCreatesAPost signs in on the admin panel's sign-in page, creates
// a post with the panel's form, and finds it with Laravel's model package.
// The panel's driver (laraveldriver) runs on the request's database, so it
// writes in the test's RefreshDatabase transaction.
func TestAdminCreatesAPost(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	createAdmin(t, client)

	signIn(t, client.Client, "admin@example.com", "correct horse")
	if res := client.WithoutRedirects().Get("/admin"); res.Status != 200 {
		t.Fatalf("GET /admin after signing in: status %d, want 200", res.Status)
	}

	submit(t, client.Client, "/admin/post/create", url.Values{"Title": {"Written in the admin panel"}, "Body": {"Through laraveldriver."}})

	post, err := model.Query[models.Post]().WhereEq("title", "Written in the admin panel").First(ctx)
	if err != nil {
		t.Fatalf("the post the panel created isn't in the test's database: %v", err)
	}
	if post.Body != "Through laraveldriver." || post.CreatedAt.IsZero() {
		t.Errorf("the post as stored: %+v", post)
	}
}

// createAdmin adds the user the tests sign in as, admin@example.com with
// the password "correct horse", an admin (policies allow admins anything).
func createAdmin(t *testing.T, client *laraveltest.Client) models.User {
	t.Helper()
	password, err := hash.Make(client.Context(), "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	return client.Create(factories.User, func(u *models.User) {
		u.Email = "admin@example.com"
		u.Password = password
		u.IsAdmin = true
	})
}

var tokenField = regexp.MustCompile(`name="_token" value="([^"]+)"`)

// signIn signs in on the sign-in page the plugin serves at /admin/login, as
// a browser does: it loads the page and posts the form with its token.
func signIn(t *testing.T, client *webtest.Client, email, password string) {
	t.Helper()
	page := client.Get("/admin/login").AssertOK()
	m := tokenField.FindStringSubmatch(page.Body)
	if m == nil {
		t.Fatalf("no sign-in form at /admin/login:\n%s", page.Body)
	}
	form := url.Values{"_token": {html.UnescapeString(m[1])}, "email": {email}, "password": {password}}
	client.WithoutRedirects().Post("/admin/login", form).AssertRedirect("/admin")
}

// submit loads the Iridium form on page and posts it as htmx does: every
// control's value, with changes made to the fields named. The form must
// accept it.
func submit(t *testing.T, client *webtest.Client, page string, changes url.Values) *webtest.Response {
	t.Helper()
	res := send(t, client, page, changes).AssertOK()
	if strings.Contains(res.Body, "ir-validation-message-primary") {
		t.Fatalf("POST to the form on %s: the form reports a field error:\n%s", page, res.Body)
	}
	return res
}

// send is submit for a form that may refuse what it gets: it returns the
// response as it is.
func send(t *testing.T, client *webtest.Client, page string, changes url.Values) *webtest.Response {
	t.Helper()
	return sendOn(t, client, page, client.Get(page).AssertOK(), changes)
}

// sendOn is send for a page already loaded: its form keeps the uploads sent
// from it.
func sendOn(t *testing.T, client *webtest.Client, page string, loaded *webtest.Response, changes url.Values) *webtest.Response {
	t.Helper()
	action, values := formOf(t, loaded.Body)
	touched := make([]string, 0, len(changes))
	for name, items := range changes {
		values[name] = items
		touched = append(touched, name)
	}
	meta, err := json.Marshal(formstate.SubmissionMeta{Version: formstate.SubmissionMetaProtocolVersion, Touched: touched})
	if err != nil {
		t.Fatal(err)
	}
	values.Set(form.MetaFieldName, string(meta))
	return client.WithoutRedirects().
		WithHeader("HX-Request", "true").
		WithHeader("HX-Current-URL", "http://localhost"+page).
		WithHeader("X-CSRF-Token", loaded.Header.Get("X-CSRF-Token")).
		Post(action, values)
}

// formOf returns the post target of the Iridium form in body and the values
// a browser would submit from its enabled, named controls.
func formOf(t *testing.T, body string) (string, url.Values) {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var action string
	values := url.Values{}
	var walk func(n *html.Node, inForm bool)
	walk = func(n *html.Node, inForm bool) {
		if n.Type == html.ElementNode {
			attrs := map[string]string{}
			for _, a := range n.Attr {
				attrs[a.Key] = a.Val
			}
			_, disabled := attrs["disabled"]
			name := attrs["name"]
			switch {
			case n.Data == "form" && action == "" && strings.Contains(attrs["hx-post"], "/form/action"):
				action, inForm = attrs["hx-post"], true
			case !inForm || name == "" || disabled:
			case n.Data == "textarea":
				if n.FirstChild != nil {
					values.Add(name, n.FirstChild.Data)
				} else {
					values.Add(name, "")
				}
			case n.Data == "input":
				switch attrs["type"] {
				case "checkbox", "radio":
					if _, checked := attrs["checked"]; checked {
						values.Add(name, cmp.Or(attrs["value"], "on"))
					}
				case "submit", "button", "file", "image", "reset":
				default:
					values.Add(name, attrs["value"])
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, inForm)
		}
	}
	walk(doc, false)
	if action == "" || values.Get(form.StateFieldName) == "" {
		t.Fatalf("no Iridium form in the page:\n%s", body)
	}
	return action, values
}
