package laravelfiles

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/middleware"
	"go.laravel.com/routing"
	"go.laravel.com/storage"
	"go.laravel.com/urls"

	iconfig "github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core/files"

	"github.com/goiridium/iridium-laravel/iridiumtest"
)

// world is a Laravel app with a public, a private and an unserved local
// disk, and an S3 disk on a fake bucket.
type world struct {
	client *laraveltest.Client
	ctx    context.Context
	root   string
	bucket *iridiumtest.FakeS3
	s3URL  string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{root: t.TempDir(), bucket: iridiumtest.NewFakeS3(t, "uploads")}
	w.s3URL = w.bucket.URL()
	disks := map[string]config.Disk{
		"local":  config.LocalDisk{Root: filepath.Join(w.root, "private"), Mount: "/storage/private/local"},
		"public": config.LocalDisk{Root: filepath.Join(w.root, "public"), Mount: "/storage", Public: true},
		"vault":  config.LocalDisk{Root: filepath.Join(w.root, "vault")},
		"s3":     w.bucket.Disk(),
	}
	w.client = laraveltest.New(t, laravel.Options{
		Configure: func(cfg *config.Config, _ *config.Env) {
			for name, disk := range disks {
				cfg.Filesystems.Disks[name] = disk
			}
		},
		Routes: laravel.Routes{Bare: func(route *routing.Router, _ *config.Config) {
			route.Get(RoutePath, Serve).Name(RouteName).Middleware(middleware.ValidateSignature{})
		}},
	}, laraveltest.Env(map[string]string{"APP_ENV": "testing", "APP_URL": "http://localhost"}))
	Configure(config.Filesystems{Default: "local", Disks: disks})
	w.ctx = w.client.Context()
	return w
}

func (w *world) driver(d *Driver) *Driver { return d }

// upload is a file as Iridium hands it to a driver.
func upload(t *testing.T, name string, body []byte) []*files.FileMetadata {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(body)
	_ = writer.Close()
	form, err := multipart.NewReader(&buf, writer.Boundary()).ReadForm(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	return []*files.FileMetadata{{FilenameUnsafe: name, SizeBytes: int64(len(body)), MIMEType: http.DetectContentType(body), FileHeader: form.File["file"][0]}}
}

var png = []byte("\x89PNG\r\n\x1a\n not really an image")

var pngID = regexp.MustCompile(`^[0-9a-f]{32}\.png$`)

func TestUploadsWaitOnTheTempDiskUntilSaved(t *testing.T) {
	w := newWorld(t)
	for name, d := range map[string]*Driver{
		"public, waiting on local": Disk("public"),
		"s3, waiting on local":     Disk("s3"),
		"s3, waiting on s3":        Disk("s3").TempOn("s3"),
	} {
		t.Run(name, func(t *testing.T) {
			d := w.driver(d)
			id, err := d.Process(w.ctx, upload(t, "Cat Photo.PNG", png), "posts", "draft-1")
			if err != nil {
				t.Fatal(err)
			}
			if !pngID.MatchString(id) {
				t.Errorf("the upload's ID is %q", id)
			}
			waiting, err := d.ListTempFiles(w.ctx, "posts", "draft-1")
			if err != nil || waiting[id] == nil {
				t.Errorf("draft-1's uploads: %v, %v", waiting, err)
			}
			if others, _ := d.ListTempFiles(w.ctx, "posts", "draft-2"); len(others) != 0 {
				t.Errorf("draft-2 sees %v", others)
			}
			if found, err := d.StatStorageFile(w.ctx, id, "posts"); found != nil || err != nil {
				t.Errorf("an unsaved upload is stored: %v", err)
			}

			if err := d.MoveProcessed(w.ctx, id, "posts", "draft-1"); err != nil {
				t.Fatal(err)
			}
			stored, err := d.StatStorageFile(w.ctx, id, "posts")
			if err != nil || stored.Size != int64(len(png)) || stored.Extension != ".png" {
				t.Errorf("the saved file: %+v, %v", stored, err)
			}
			if exists, _ := storage.Use(d.Name()).Exists(w.ctx, "posts/"+id); !exists {
				t.Error("the file isn't at its path on the disk")
			}
			if waiting, _ := d.ListTempFiles(w.ctx, "posts", "draft-1"); len(waiting) != 0 {
				t.Errorf("the upload still waits: %v", waiting)
			}
			if err := d.MoveProcessed(w.ctx, id, "posts", "draft-1"); !errors.Is(err, files.ErrAlreadyStored) {
				t.Errorf("saving it again: %v", err)
			}
			if listed, err := d.ListStorageFiles(w.ctx, "posts"); err != nil || listed[id] == nil || len(listed) != 1 {
				t.Errorf("the directory holds %v, %v", listed, err)
			}

			if err := d.Delete(w.ctx, id, "posts"); err != nil {
				t.Fatal(err)
			}
			if found, err := d.StatStorageFile(w.ctx, id, "posts"); found != nil || err != nil {
				t.Errorf("a deleted file is stored: %v", err)
			}
			if err := d.Delete(w.ctx, id, "posts"); err != nil {
				t.Errorf("deleting it again: %v", err)
			}
		})
	}
}

func TestRevertDiscardsAWaitingUpload(t *testing.T) {
	w := newWorld(t)
	d := w.driver(Disk("public"))
	id, err := d.Process(w.ctx, upload(t, "a.png", png), "posts", "draft-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Revert(w.ctx, id, "posts", "draft-1"); err != nil {
		t.Fatal(err)
	}
	if waiting, _ := d.ListTempFiles(w.ctx, "posts", "draft-1"); len(waiting) != 0 {
		t.Errorf("a reverted upload waits: %v", waiting)
	}
	if err := d.MoveProcessed(w.ctx, id, "posts", "draft-1"); err == nil {
		t.Error("a reverted upload was saved")
	}
}

func TestRefusesNamesItDidntMake(t *testing.T) {
	w := newWorld(t)
	d := w.driver(Disk("public"))
	for name, err := range map[string]error{
		"move a path":           d.MoveProcessed(w.ctx, "../../.env", "posts", "draft-1"),
		"delete a nested name":  d.Delete(w.ctx, "posts/x.png", "posts"),
		"delete out of tree":    d.Delete(w.ctx, "0123456789abcdef0123456789abcdef.png", "../private"),
		"revert as a path":      d.Revert(w.ctx, "0123456789abcdef0123456789abcdef.png", "posts", "../draft"),
		"move into dot-dot dir": d.MoveProcessed(w.ctx, "0123456789abcdef0123456789abcdef.png", "posts/../../x", "draft-1"),
	} {
		if err == nil {
			t.Errorf("%s: allowed", name)
		}
	}
	if _, err := d.Process(w.ctx, upload(t, "a.png", png), "../outside", "draft-1"); err == nil {
		t.Error("an upload outside the disk's tree was stored")
	}
	if found, err := d.StatStorageFile(w.ctx, "../../etc/passwd", "posts"); found != nil || err != nil {
		t.Errorf("a path looked up: %v", err)
	}
	if _, err := d.ListStorageFiles(w.ctx, "posts/../.."); err == nil {
		t.Error("a directory outside the disk's tree was listed")
	}
}

func TestLoadServesStoredFiles(t *testing.T) {
	w := newWorld(t)
	for _, disk := range []string{"public", "s3"} {
		d := w.driver(Disk(disk))
		image := store(t, w.ctx, d, "photo.png", png)
		page := store(t, w.ctx, d, "page.html", []byte("<script>alert(1)</script>"))

		response := httptest.NewRecorder()
		if err := d.Load(response, httptest.NewRequest(http.MethodGet, "/load", nil).WithContext(w.ctx), image, "posts"); err != nil {
			t.Fatal(err)
		}
		if response.Code != http.StatusOK || response.Body.String() != string(png) ||
			!strings.HasPrefix(response.Header().Get("Content-Disposition"), "inline") {
			t.Errorf("%s: the image: %d %q %q", disk, response.Code, response.Header().Get("Content-Disposition"), response.Body.String())
		}

		// A range, which on S3 reads the object from an offset.
		ranged := httptest.NewRequest(http.MethodGet, "/load", nil).WithContext(w.ctx)
		ranged.Header.Set("Range", "bytes=4-7")
		response = httptest.NewRecorder()
		if err := d.Load(response, ranged, image, "posts"); err != nil {
			t.Fatal(err)
		}
		if response.Code != http.StatusPartialContent || response.Body.String() != string(png[4:8]) {
			t.Errorf("%s: a range: %d %q", disk, response.Code, response.Body.String())
		}

		response = httptest.NewRecorder()
		if err := d.Load(response, httptest.NewRequest(http.MethodGet, "/load", nil).WithContext(w.ctx), page, "posts"); err != nil {
			t.Fatal(err)
		}
		if disposition := response.Header().Get("Content-Disposition"); !strings.HasPrefix(disposition, "attachment") ||
			response.Header().Get("Content-Security-Policy") != "sandbox" {
			t.Errorf("%s: an HTML upload is served as %q", disk, disposition)
		}
	}
}

// store saves an upload in posts on d.
func store(t *testing.T, ctx context.Context, d *Driver, name string, body []byte) string {
	t.Helper()
	id, err := d.Process(ctx, upload(t, name, body), "posts", "draft-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.MoveProcessed(ctx, id, "posts", "draft-1"); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestURLFollowsTheDisk(t *testing.T) {
	w := newWorld(t)
	stored := map[string]string{}
	for _, disk := range []string{"public", "local", "vault", "s3"} {
		stored[disk] = store(t, w.ctx, w.driver(Disk(disk)), "photo.png", png)
	}
	link := func(disk string) string {
		t.Helper()
		got, err := Disk(disk).URL(w.ctx, "posts", stored[disk])
		if err != nil {
			t.Fatalf("%s: %v", disk, err)
		}
		again, _ := Disk(disk).URL(w.ctx, "posts", stored[disk])
		if again != got {
			t.Errorf("%s: a second link differs:\n%s\n%s", disk, got, again)
		}
		return got
	}

	if got := link("public"); !strings.HasSuffix(got, "/storage/posts/"+stored["public"]) {
		t.Errorf("public: %s", got)
	}
	if got := link("local"); !strings.Contains(got, "/storage/private/local/posts/"+stored["local"]) || !strings.Contains(got, "signature=") {
		t.Errorf("local: %s", got)
	}
	if got := link("s3"); !strings.HasPrefix(got, w.s3URL+"/uploads/posts/"+stored["s3"]) || !strings.Contains(got, "X-Amz-Signature=") {
		t.Errorf("s3: %s", got)
	}

	// Through the app: a disk Laravel doesn't serve, and a bucket under
	// Iridium's CSP.
	routed := func(disk string) {
		t.Helper()
		got := link(disk)
		if !strings.Contains(got, "/_iridium/files/"+disk+"/posts/"+stored[disk]) || !strings.Contains(got, "signature=") {
			t.Errorf("%s: %s", disk, got)
			return
		}
		// The whole link: its signature covers the host.
		served := w.client.Get(got)
		if served.Status != http.StatusOK || served.Body != string(png) {
			t.Errorf("%s: the route answered %d %q", disk, served.Status, served.Body)
		}
		u, err := url.Parse(got)
		if err != nil {
			t.Fatal(err)
		}
		query := u.Query()
		query.Set("signature", strings.Repeat("0", 64))
		u.RawQuery = query.Encode()
		if forged := w.client.Get(u.String()); forged.Status != http.StatusForbidden {
			t.Errorf("%s: a forged link answered %d", disk, forged.Status)
		}
	}
	routed("vault")
	withCSP := iconfig.New()
	withCSP.CSPMode = true
	w.ctx = iconfig.NewContext(w.ctx, withCSP)
	routed("s3")

	// A disk no driver stores on isn't served, signed or not.
	other, err := urls.TemporarySignedRoute(w.ctx, RouteName, time.Hour, urls.Params{"disk": "elsewhere", "path": "posts/" + stored["vault"]})
	if err != nil {
		t.Fatal(err)
	}
	if res := w.client.Get(other); res.Status != http.StatusNotFound {
		t.Errorf("another disk's file answered %d", res.Status)
	}
}

func TestSweepDeletesAbandonedUploads(t *testing.T) {
	w := newWorld(t)
	local := w.driver(Disk("public"))
	bucket := w.driver(Disk("s3").TempOn("s3"))
	oldLocal, _ := local.Process(w.ctx, upload(t, "old.png", png), "posts", "draft-1")
	oldBucket, _ := bucket.Process(w.ctx, upload(t, "old.png", png), "posts", "draft-1")
	aged := filepath.Join(w.root, "private", TempPrefix, "posts", ".drafts", "draft-1", oldLocal)
	past := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(aged, past, past); err != nil {
		t.Fatal(err)
	}
	w.bucket.Age(TempPrefix, 48*time.Hour)
	freshLocal, _ := local.Process(w.ctx, upload(t, "new.png", png), "posts", "draft-1")
	freshBucket, _ := bucket.Process(w.ctx, upload(t, "new.png", png), "posts", "draft-1")

	if err := Sweep(w.ctx, 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	left, _ := local.ListTempFiles(w.ctx, "posts", "draft-1")
	if left[oldLocal] != nil || left[freshLocal] == nil {
		t.Errorf("the local temp disk holds %v", left)
	}
	if w.bucket.Has(TempPrefix+"/posts/.drafts/draft-1/"+oldBucket) || !w.bucket.Has(TempPrefix+"/posts/.drafts/draft-1/"+freshBucket) {
		t.Error("the bucket's abandoned upload wasn't the only one swept")
	}
}
