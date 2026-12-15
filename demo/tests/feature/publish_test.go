package feature_test

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"github.com/goiridium/iridium/network/sse"

	iridiumlaravel "github.com/goiridium/iridium-laravel"

	"app/bootstrap"
	"app/models"
)

// The posts table's Publish publishes the selected drafts on the queue, as a
// batch (iridiumlaravel.DispatchBatch). When it's done, the user who asked
// finds it in their inbox.

const bulkPublishRoute = "/admin/post/table/bulk-actions/publish"

var unreadBadge = regexp.MustCompile(`ir-persisted-notifications-badge[^>]*>\s*(\d+)\s*<`)

// told reports the notifications in u's inbox, as "type: title".
func told(t *testing.T, n *newsroom, u models.User) []string {
	t.Helper()
	type row struct {
		Title string `json:"title"`
		Type  string `json:"type"`
	}
	rows, err := db.Table(iridiumlaravel.NotificationsTable).WhereEq("user_id", u.GetID()).Get[row](n.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, r := range rows {
		out = append(out, r.Type+": "+r.Title)
	}
	return out
}

// broadcasts collects what Iridium's broker sends to pages: a line for each
// message, "user N: content" for one user's (toasts) and "all: key" for
// everyone's (refreshes). The plugin's relay is back with the next test's
// app.
func broadcasts(t *testing.T) func() string {
	t.Helper()
	var mu sync.Mutex
	var got strings.Builder
	broker := bootstrap.Admin().App().Broker()
	broker.Relay(func(e sse.Envelope) {
		mu.Lock()
		defer mu.Unlock()
		if e.UserID != "" {
			fmt.Fprintf(&got, "user %s: %s\n", e.UserID, e.Content)
		} else {
			fmt.Fprintf(&got, "all: %s\n", e.Key)
		}
	})
	t.Cleanup(func() { broker.Relay(nil) })
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		return got.String()
	}
}

func published(t *testing.T, n *newsroom, posts ...models.Post) []bool {
	t.Helper()
	out := make([]bool, len(posts))
	for i, p := range posts {
		found, err := model.Find[models.Post](n.client.Context(), p.ID)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = found.Published
	}
	return out
}

func TestPublishingSelectedPostsRunsAsABatch(t *testing.T) {
	n := newNewsroom(t)
	admin := n.as(&n.admin)
	sent := broadcasts(t)

	act(t, admin, "/admin/post", bulkPublishRoute, ids(n.adaDraft, n.bobDraft)).AssertOK()
	for _, toast := range []string{"Publishing 2 posts", "Published 2 posts"} {
		if !regexp.MustCompile(fmt.Sprintf(`(?m)^user %d: .*%s`, n.admin.ID, toast)).MatchString(sent()) {
			t.Errorf("no %q toast for the admin:\n%s", toast, sent())
		}
	}
	if !strings.Contains(sent(), "all: sync-posts") {
		t.Errorf("the posts table didn't refresh:\n%s", sent())
	}
	// Tests run the queue at once, so the batch is done.
	if got := published(t, n, n.adaDraft, n.bobDraft); got[0] != true || got[1] != true {
		t.Errorf("published: %v", got)
	}
	if got := told(t, n, n.admin); len(got) != 1 || got[0] != "success: Published 2 posts" {
		t.Errorf("the admin's inbox: %q", got)
	}
	home := admin.Get("/admin").AssertOK()
	if m := unreadBadge.FindStringSubmatch(home.Body); m == nil || m[1] != "1" {
		t.Errorf("the bell doesn't count 1 unread: %v", m)
	}
	admin.Get("/admin/ir/notifications").AssertOK().AssertSee("Published 2 posts")
}

func TestAuthorsPublishOnlyTheirOwnDrafts(t *testing.T) {
	n := newNewsroom(t)
	ada := n.as(&n.ada)

	// Bob's post is there for Ada, but not hers to publish.
	act(t, ada, "/admin/post", bulkPublishRoute, ids(n.adaDraft, n.bobPost)).AssertStatus(403)
	if got := published(t, n, n.adaDraft); got[0] {
		t.Error("a refused selection published Ada's draft")
	}
	act(t, ada, "/admin/post", bulkPublishRoute, ids(n.adaDraft, n.adaPost)).AssertOK()
	if got := published(t, n, n.adaDraft); !got[0] {
		t.Error("Ada's draft isn't published")
	}
	if got := told(t, n, n.ada); len(got) != 1 || got[0] != "success: Published 1 post" {
		t.Errorf("Ada's inbox: %q", got)
	}
}

// On a real queue the batch waits for a worker, and the user is told once
// it has run.
func TestAQueuedBatchWaitsForAWorker(t *testing.T) {
	n := newNewsroom(t, laraveltest.Queue("database"))
	admin := n.as(&n.admin)

	act(t, admin, "/admin/post", bulkPublishRoute, ids(n.adaDraft, n.bobDraft)).AssertOK()
	if got := published(t, n, n.adaDraft, n.bobDraft); got[0] || got[1] {
		t.Errorf("published before a worker ran: %v", got)
	}
	if got := told(t, n, n.admin); len(got) != 0 {
		t.Errorf("told before a worker ran: %q", got)
	}
	if res := n.client.Command("queue:work --stop-when-empty"); res.Err != nil {
		t.Fatalf("queue:work: %v\n%s", res.Err, res.Stderr)
	}
	if got := published(t, n, n.adaDraft, n.bobDraft); !got[0] || !got[1] {
		t.Errorf("published after the worker ran: %v", got)
	}
	if got := told(t, n, n.admin); len(got) != 1 || got[0] != "success: Published 2 posts" {
		t.Errorf("the admin's inbox: %q", got)
	}
}
