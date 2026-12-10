package feature_test

import (
	"net/url"
	"os"
	"strings"
	"testing"

	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"github.com/goiridium/iridium/core/form"

	"github.com/goiridium/iridium-laravel/iridiumtest"

	"app/database/factories"
	"app/models"
	"app/tests"
)

// A post's image is stored on a Laravel disk through laravelfiles: public,
// or the disk POST_IMAGES_DISK names. With POST_IMAGES_DISK=s3 and no
// AWS_BUCKET, these tests run on a fake bucket:
//
//	POST_IMAGES_DISK=s3 go test ./tests/feature -run Image

// imagesApp is the app on disks of its own, so a test leaves nothing in
// storage/, with a signed-in admin.
func imagesApp(t *testing.T) (*laraveltest.Client, *webtest.Client) {
	t.Helper()
	var client *laraveltest.Client
	switch disk := models.ImagesDisk(); {
	case disk == "s3" && os.Getenv("AWS_BUCKET") == "":
		client = tests.New(t, laraveltest.FakeDisk("local"), laraveltest.Env(iridiumtest.NewFakeS3(t, "demo-images").Env()))
	case disk == "s3":
		client = tests.New(t, laraveltest.FakeDisk("local"))
	default:
		client = tests.New(t, laraveltest.FakeDisk("local", disk))
	}
	admin := client.Create(factories.User, func(u *models.User) { u.IsAdmin = true })
	return client, client.NewBrowser().ActingAs(&admin).Client
}

// uploadImage loads page and uploads an image to its form, as the uploader
// does: it returns the loaded page, whose form holds the upload, and the
// upload's ID.
func uploadImage(t *testing.T, browser *webtest.Client, page string) (*webtest.Response, string) {
	t.Helper()
	loaded := browser.Get(page).AssertOK()
	action, values := formOf(t, loaded.Body)
	res := browser.WithHeader("X-CSRF-Token", loaded.Header.Get("X-CSRF-Token")).
		WithHeader("Upload-File-Name", "Image").
		Upload(strings.Replace(action, "/form/action", "/form/upload", 1),
			url.Values{form.StateFieldName: {values.Get(form.StateFieldName)}},
			webtest.FakeImage("Image", "cat.png", 4, 4)).
		AssertOK()
	return loaded, strings.TrimSpace(res.Body)
}

// postWithImage creates a post with an image in the admin panel.
func postWithImage(t *testing.T, client *laraveltest.Client, browser *webtest.Client, title string) models.Post {
	t.Helper()
	loaded, id := uploadImage(t, browser, "/admin/post/create")
	res := sendOn(t, browser, "/admin/post/create", loaded, url.Values{"Title": {title}, "Body": {"With a picture."}, "Image": {id}}).AssertOK()
	if strings.Contains(res.Body, "ir-validation-message-primary") {
		t.Fatalf("the form refused the post:\n%s", res.Body)
	}
	post, err := model.Query[models.Post]().WhereEq("title", title).First(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if post.Image != id {
		t.Fatalf("the post's image is %q, want the upload %q", post.Image, id)
	}
	return post
}

func TestAPostKeepsItsImageOnTheDisk(t *testing.T) {
	client, browser := imagesApp(t)
	post := postWithImage(t, client, browser, "Pictured")
	disk := client.Disk(models.ImagesDisk())
	disk.AssertExists(post.ImagePath())

	// The table shows it, and the edit form's uploader holds it.
	if list := browser.Get("/admin/post").AssertOK(); !strings.Contains(list.Body, post.ImagePath()) {
		t.Errorf("the table doesn't show %s", post.ImagePath())
	}
	if edit := browser.Get(editPage(post)).AssertOK(); !strings.Contains(edit.Body, post.Image) {
		t.Errorf("the edit form doesn't hold %s", post.Image)
	}

	// Removing it in the form deletes the file once the post is saved.
	submit(t, browser, editPage(post), url.Values{"Image": {""}})
	saved, err := model.Find[models.Post](client.Context(), post.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Image != "" {
		t.Errorf("the post still has image %q", saved.Image)
	}
	disk.AssertMissing(post.ImagePath())
}

func TestDeletingAPostDeletesItsImage(t *testing.T) {
	client, browser := imagesApp(t)
	post := postWithImage(t, client, browser, "Short-lived")
	if err := model.Delete(client.Context(), &post); err != nil {
		t.Fatal(err)
	}
	client.Disk(models.ImagesDisk()).AssertMissing(post.ImagePath())
}

func TestTheTempSweepRunsInServers(t *testing.T) {
	client, browser := imagesApp(t)
	uploadImage(t, browser, "/admin/post/create")
	client.Tick("iridium-temp-sweep")
}
