package iridiumlaravel

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/storage"

	"github.com/goiridium/iridium-laravel/iridiumtest"
	"github.com/goiridium/iridium-laravel/laravelfiles"
)

// filesClient is an app with a disk Laravel doesn't serve, whose files
// laravelfiles links to through the plugin's file route.
func filesClient(t *testing.T) (client *laraveltest.Client, vault string) {
	t.Helper()
	vault = t.TempDir()
	return iridiumtest.New(t, laravel.Options{
		Packages: []laravel.Package{New(AdminApp)},
		Configure: func(cfg *config.Config, _ *config.Env) {
			cfg.Filesystems.Disks["vault"] = config.LocalDisk{Root: vault}
		},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite:storage/test.sqlite"})), vault
}

const storedID = "0123456789abcdef0123456789abcdef.png"

func TestTheFileRouteServesSignedLinksOnly(t *testing.T) {
	client, _ := filesClient(t)
	ctx := client.Context()
	if err := storage.Use("vault").Put(ctx, "posts/"+storedID, []byte("picture")); err != nil {
		t.Fatal(err)
	}
	link, err := laravelfiles.Disk("vault").URL(ctx, "posts", storedID)
	if err != nil {
		t.Fatal(err)
	}
	if res := client.Get(link); res.Status != http.StatusOK || res.Body != "picture" {
		t.Errorf("the signed link answered %d %q", res.Status, res.Body)
	}
	unsigned, _ := url.Parse(link)
	unsigned.RawQuery = ""
	if res := client.Get(unsigned.String()); res.Status != http.StatusForbidden {
		t.Errorf("the unsigned link answered %d", res.Status)
	}
}

// The tick sweeps Iridium's own abandoned uploads and laravelfiles' alike.
func TestTheSweepTickDeletesAbandonedUploads(t *testing.T) {
	client, vault := filesClient(t)
	client.Tick("iridium-temp-sweep") // registered, and runs

	ctx := client.Context()
	temp := t.TempDir()
	past := time.Now().Add(-48 * time.Hour)
	iridiums := filepath.Join(temp, "posts", ".drafts", "draft-1", "upload.png")
	if err := os.MkdirAll(filepath.Dir(iridiums), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(iridiums, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(iridiums, past, past); err != nil {
		t.Fatal(err)
	}
	laravelfiles.Disk("vault").TempOn("vault")
	waiting := laravelfiles.TempPrefix + "/posts/.drafts/draft-1/" + storedID
	if err := storage.Use("vault").Put(ctx, waiting, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(vault, waiting), past, past); err != nil {
		t.Fatal(err)
	}

	if err := sweepTick(temp).Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(iridiums); !os.IsNotExist(err) {
		t.Error("Iridium's abandoned upload survived")
	}
	client.Disk("vault").AssertMissing(waiting)
}
