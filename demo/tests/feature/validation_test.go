package feature_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"go.laravel.com/model"

	"app/models"
)

// posts.StorePost decides what a post may be written with, in the admin
// panel (laravelrules.ValidateWith) as in the app's own handler.

const takenMessage = "The title has already been taken."

func TestThePostFormChecksStorePost(t *testing.T) {
	n := newNewsroom(t)
	admin := n.as(&n.admin)

	// A new post can't take another's title.
	refused := send(t, admin.Client, "/admin/post/create", url.Values{"Title": {"Ada's post"}, "Body": {"Again."}})
	refused.AssertStatus(http.StatusUnprocessableEntity)
	if message := fieldMessage(refused.Body, "Title"); !strings.Contains(message, takenMessage) {
		t.Errorf("the title field shows %q, want %q", message, takenMessage)
	}
	if count := n.count(t, "Ada's post"); count != 1 {
		t.Errorf("%d posts have the title, want 1", count)
	}

	// An edit keeps its own title, but not another post's.
	submit(t, admin.Client, editPage(n.adaPost), url.Values{"Body": {"Edited, title kept."}})
	refused = send(t, admin.Client, editPage(n.adaPost), url.Values{"Title": {"Bob's post"}})
	refused.AssertStatus(http.StatusUnprocessableEntity)
	if message := fieldMessage(refused.Body, "Title"); !strings.Contains(message, takenMessage) {
		t.Errorf("renaming to a taken title shows %q", message)
	}
	stored, err := model.Find[models.Post](n.client.Context(), n.adaPost.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Title != "Ada's post" || stored.Body != "Edited, title kept." {
		t.Errorf("stored %q / %q", stored.Title, stored.Body)
	}
}

func TestTheStoreHandlerChecksTheSameRules(t *testing.T) {
	n := newNewsroom(t)
	admin := n.as(&n.admin).WithHeader("Accept", "application/json")
	admin.Post("/posts", url.Values{"title": {"Ada's post"}, "body": {"Again."}}).
		AssertStatus(http.StatusUnprocessableEntity).
		AssertSee(takenMessage)
	admin.Post("/posts", url.Values{"title": {"Fresh from the handler"}, "body": {"New."}}).
		AssertStatus(http.StatusCreated)
	if count := n.count(t, "Fresh from the handler"); count != 1 {
		t.Errorf("the handler stored %d posts", count)
	}
}

// The Write page checks each row with StorePost's rules, through
// StorePosts: a row's message lands on that row.
func TestWritingPostsPutsEachMessageOnItsRow(t *testing.T) {
	n := newNewsroom(t)
	admin := n.as(&n.admin)
	rows := url.Values{
		"Posts[0].Title": {"A fresh post"}, "Posts[0].Body": {"First."},
		"Posts[1].Title": {"Bob's post"}, "Posts[1].Body": {"Second."},
	}
	refused := send(t, admin.Client, "/admin/post/write", rows)
	refused.AssertStatus(http.StatusUnprocessableEntity)
	first, second := fieldMessage(refused.Body, "Posts[0].Title"), fieldMessage(refused.Body, "Posts[1].Title")
	if strings.Contains(first, "taken") || !strings.Contains(second, takenMessage) {
		t.Errorf("the second row's message isn't on the second row:\nfirst: %q\nsecond: %q", first, second)
	}
	if count := n.count(t, "A fresh post"); count != 0 {
		t.Errorf("a refused page stored %d posts", count)
	}

	rows.Set("Posts[1].Title", "Another fresh post")
	send(t, admin.Client, "/admin/post/write", rows).AssertOK()
	if n.count(t, "A fresh post") != 1 || n.count(t, "Another fresh post") != 1 {
		t.Error("the Write page didn't store both posts")
	}
}

// count is how many posts have title.
func (n *newsroom) count(t *testing.T, title string) int {
	t.Helper()
	count, err := model.Query[models.Post]().WhereEq("title", title).Count(n.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	return count
}

// fieldMessage is the validation message Iridium shows under the field named
// path, in a re-rendered form.
func fieldMessage(body, path string) string {
	start := strings.Index(body, `name="`+path+`"`)
	if start < 0 {
		return ""
	}
	rest := body[start+1:]
	if end := strings.Index(rest, ` name="`); end >= 0 {
		rest = rest[:end]
	}
	if i := strings.Index(rest, "ir-validation-message"); i >= 0 {
		return stripTags(rest[i:])
	}
	return ""
}

// stripTags is markup's text.
func stripTags(markup string) string {
	var b strings.Builder
	inTag := false
	for _, r := range markup {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		case !inTag:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}
