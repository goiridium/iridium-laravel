package feature_test

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/database/factories"
	"app/models"
	"app/tests"
)

// The post policy (app/policies) decides what each user sees and does in
// the admin panel, through iridiumlaravel's Page, Record, Row and Bulk.

// password is every newsroom user's password.
const password = "correct horse"

// newsroom is an admin, two authors and a user who hasn't verified their
// email address, with a draft and a published post by each author.
type newsroom struct {
	client                 *laraveltest.Client
	admin, ada, bob, carol models.User
	adaDraft, adaPost      models.Post
	bobDraft, bobPost      models.Post
}

func newNewsroom(t *testing.T, with ...laraveltest.Option) *newsroom {
	t.Helper()
	client := tests.New(t, with...)
	n := &newsroom{client: client}
	hashed, err := hash.Make(client.Context(), password)
	if err != nil {
		t.Fatal(err)
	}
	named := func(name string) func(*models.User) {
		return func(u *models.User) { u.Name, u.Password = name, hashed }
	}
	n.admin = client.Create(factories.User, named("Admin"), func(u *models.User) { u.IsAdmin = true })
	n.ada = client.Create(factories.User, named("Ada"))
	n.bob = client.Create(factories.User, named("Bob"))
	n.carol = client.Create(factories.User.State(factories.Unverified), named("Carol"))
	n.adaDraft = n.post(t, &n.ada, "Ada's draft", false)
	n.adaPost = n.post(t, &n.ada, "Ada's post", true)
	n.bobDraft = n.post(t, &n.bob, "Bob's draft", false)
	n.bobPost = n.post(t, &n.bob, "Bob's post", true)
	return n
}

func (n *newsroom) post(t *testing.T, author *models.User, title string, published bool) models.Post {
	t.Helper()
	p := models.Post{UserID: &author.ID, Title: title, Body: "Body.", Published: published}
	if err := model.Create(n.client.Context(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// as is a browser of its own, signed in as u.
func (n *newsroom) as(u *models.User) *laraveltest.Client {
	return n.client.NewBrowser().ActingAs(u)
}

// exists reports whether p is still in the database.
func (n *newsroom) exists(t *testing.T, p models.Post) bool {
	t.Helper()
	found, err := model.Query[models.Post]().WhereEq("id", p.ID).Exists(n.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func viewPage(p models.Post) string { return fmt.Sprintf("/admin/post/%d/view", p.ID) }
func editPage(p models.Post) string { return fmt.Sprintf("/admin/post/%d/edit", p.ID) }
func deleteRoute(p models.Post) string {
	return fmt.Sprintf("/admin/post/actions/table/actions/%d/delete", p.ID)
}

const bulkDeleteRoute = "/admin/post/table/bulk-actions/delete"

// act loads page and posts values to one of its actions, as htmx does.
func act(t *testing.T, browser *laraveltest.Client, page, action string, values url.Values) *webtest.Response {
	t.Helper()
	loaded := browser.Get(page).AssertOK()
	return browser.WithoutRedirects().
		WithHeader("HX-Request", "true").
		WithHeader("HX-Current-URL", "http://localhost"+page).
		WithHeader("X-CSRF-Token", loaded.Header.Get("X-CSRF-Token")).
		Post(action, values)
}

func ids(posts ...models.Post) url.Values {
	list := make([]string, len(posts))
	for i, p := range posts {
		list[i] = strconv.FormatInt(p.ID, 10)
	}
	return url.Values{"ids": {strings.Join(list, ",")}}
}

func TestUsersWhoMayNotSeeThePostsDont(t *testing.T) {
	n := newNewsroom(t)
	carol := n.as(&n.carol)

	carol.Get("/admin").AssertOK().AssertDontSee(`href="/admin/post"`)
	carol.Get("/admin/post").AssertStatus(403)
	carol.Get("/admin/post/create").AssertStatus(403)
	carol.Get(viewPage(n.adaPost)).AssertStatus(403)

	n.as(&n.ada).Get("/admin").AssertOK().AssertSee(`href="/admin/post"`)
}

func TestAuthorsSeePublishedPostsAndTheirOwnDrafts(t *testing.T) {
	n := newNewsroom(t)
	ada := n.as(&n.ada)

	ada.Get("/admin/post").AssertOK().
		AssertSee("Ada&#39;s draft").AssertSee("Ada&#39;s post").AssertSee("Bob&#39;s post").
		AssertDontSee("Bob&#39;s draft")
	ada.Get(viewPage(n.bobPost)).AssertOK()
	// Another author's draft isn't there for Ada at all.
	ada.Get(viewPage(n.bobDraft)).AssertStatus(404)
}

func TestAuthorsChangeOnlyTheirOwnPosts(t *testing.T) {
	n := newNewsroom(t)
	ada := n.as(&n.ada)
	editButton := func(p models.Post) string { return viewPage(p) + "/header-actions/edit" }

	ada.Get(editPage(n.adaPost)).AssertOK()
	ada.Get(viewPage(n.adaPost)).AssertOK().AssertSee(editButton(n.adaPost))

	ada.Get(editPage(n.bobPost)).AssertStatus(403)
	ada.Get(viewPage(n.bobPost)).AssertOK().AssertDontSee(editButton(n.bobPost))
	act(t, ada, viewPage(n.bobPost), editButton(n.bobPost), url.Values{}).AssertStatus(403)
}

func TestAuthorsDeleteOnlyTheirOwnPosts(t *testing.T) {
	n := newNewsroom(t)
	ada := n.as(&n.ada)

	list := ada.Get("/admin/post").AssertOK()
	list.AssertSee(deleteRoute(n.adaDraft)).AssertSee(deleteRoute(n.adaPost)).AssertDontSee(deleteRoute(n.bobPost))

	act(t, ada, "/admin/post", deleteRoute(n.bobPost), url.Values{"_row_index": {"0"}}).AssertStatus(403)
	if !n.exists(t, n.bobPost) {
		t.Fatal("Ada deleted Bob's post")
	}
	act(t, ada, "/admin/post", deleteRoute(n.adaDraft), url.Values{"_row_index": {"0"}}).AssertOK()
	if n.exists(t, n.adaDraft) {
		t.Fatal("Ada's draft is still there")
	}
}

func TestBulkDeleteNeedsEverySelectedPost(t *testing.T) {
	n := newNewsroom(t)
	ada := n.as(&n.ada)

	act(t, ada, "/admin/post", bulkDeleteRoute, ids(n.adaDraft, n.bobPost)).AssertStatus(403)
	if !n.exists(t, n.adaDraft) || !n.exists(t, n.bobPost) {
		t.Fatal("a refused selection deleted posts")
	}
	act(t, ada, "/admin/post", bulkDeleteRoute, ids(n.adaDraft, n.adaPost)).AssertOK()
	if n.exists(t, n.adaDraft) || n.exists(t, n.adaPost) {
		t.Fatal("Ada's posts are still there")
	}
}

func TestAdminsMayDoAnything(t *testing.T) {
	n := newNewsroom(t)
	admin := n.as(&n.admin)

	admin.Get("/admin/post").AssertOK().AssertSee("Bob&#39;s draft").AssertSee(deleteRoute(n.bobDraft))
	admin.Get(editPage(n.bobDraft)).AssertOK()
	act(t, admin, "/admin/post", bulkDeleteRoute, ids(n.adaDraft, n.bobDraft)).AssertOK()
	if n.exists(t, n.adaDraft) || n.exists(t, n.bobDraft) {
		t.Fatal("the admin's bulk delete left posts")
	}
}

func TestPostsKeepTheirAuthor(t *testing.T) {
	n := newNewsroom(t)
	ada := n.as(&n.ada)

	// A post created in the panel is its user's (models.Post's Creating).
	submit(t, ada.Client, "/admin/post/create", url.Values{"Title": {"Ada's new post"}, "Body": {"Fresh."}})
	created, err := model.Query[models.Post]().WhereEq("title", "Ada's new post").First(n.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if created.UserID == nil || *created.UserID != n.ada.ID {
		t.Fatalf("the new post's author is %v, want Ada (%d)", created.UserID, n.ada.ID)
	}

	// Editing doesn't drop the author, a column the form doesn't show.
	submit(t, ada.Client, editPage(n.adaPost), url.Values{"Title": {"Ada's post, edited"}})
	edited, err := model.Query[models.Post]().Find(n.client.Context(), n.adaPost.ID)
	if err != nil {
		t.Fatal(err)
	}
	if edited.Title != "Ada's post, edited" || edited.UserID == nil || *edited.UserID != n.ada.ID {
		t.Fatalf("after editing: title %q, author %v", edited.Title, edited.UserID)
	}
}

func TestDeletingAPostAsksForThePassword(t *testing.T) {
	n := newNewsroom(t)
	ada := n.as(&n.ada)
	modal := func(p models.Post) string { return viewPage(p) + "/header-actions/delete/modal/form" }
	confirm := func(p models.Post, typed string) *webtest.Response {
		return send(t, ada.Client, modal(p), url.Values{"current_password": {typed}})
	}

	ada.Get(viewPage(n.adaPost)).AssertOK().AssertSee(modal(n.adaPost))
	ada.Get(viewPage(n.bobPost)).AssertOK().AssertDontSee(modal(n.bobPost))
	ada.WithHeader("HX-Request", "true").Get(modal(n.bobPost)).AssertStatus(403)

	confirm(n.adaPost, "not my password").AssertStatus(422).AssertSee("The password is incorrect.")
	if !n.exists(t, n.adaPost) {
		t.Fatal("a wrong password deleted the post")
	}
	confirm(n.adaPost, password).AssertOK().AssertHeader("HX-Redirect", "/admin/post")
	if n.exists(t, n.adaPost) {
		t.Fatal("the post is still there")
	}
}

func TestWrongPasswordsAreThrottled(t *testing.T) {
	n := newNewsroom(t)
	ada := n.as(&n.ada)
	modal := viewPage(n.adaDraft) + "/header-actions/delete/modal/form"

	for range 5 {
		send(t, ada.Client, modal, url.Values{"current_password": {"guess"}}).AssertStatus(422)
	}
	// Even the right password waits now.
	send(t, ada.Client, modal, url.Values{"current_password": {password}}).
		AssertStatus(422).AssertSee("Too many attempts.")
	if !n.exists(t, n.adaDraft) {
		t.Fatal("the post was deleted while the user was throttled")
	}
}

// Each try counts before its password is checked, so tries sent at once
// can't all slip past the limit while their hashes are checked.
func TestWrongPasswordsSentAtOnceStayWithinTheLimit(t *testing.T) {
	n := newNewsroom(t)
	modal := viewPage(n.adaDraft) + "/header-actions/delete/modal/form"

	browsers := make([]*laraveltest.Client, 12)
	loaded := make([]*webtest.Response, len(browsers))
	for i := range browsers {
		browsers[i] = n.as(&n.ada)
		loaded[i] = browsers[i].Get(modal).AssertOK()
	}
	answers := make([]*webtest.Response, len(browsers))
	var sent sync.WaitGroup
	for i, browser := range browsers {
		sent.Go(func() {
			answers[i] = sendOn(t, browser.Client, modal, loaded[i], url.Values{"current_password": {"guess"}})
		})
	}
	sent.Wait()

	checked := 0
	for _, answer := range answers {
		answer.AssertStatus(422)
		switch {
		case strings.Contains(answer.Body, "The password is incorrect."):
			checked++
		case !strings.Contains(answer.Body, "Too many attempts."):
			t.Fatalf("a try got neither the wrong password's error nor the limit's:\n%s", answer.Body)
		}
	}
	if checked != 5 {
		t.Errorf("%d of %d tries sent at once had their password checked, want the limit's 5", checked, len(browsers))
	}
}
