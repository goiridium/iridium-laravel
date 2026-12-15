package laravelfiles

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"sync/atomic"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/storage"
	"go.laravel.com/urls"
	"go.laravel.com/web"

	iconfig "github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core"
	"github.com/goiridium/iridium/core/context/ctxdriver"
	"github.com/goiridium/iridium/core/context/ctxform"
)

// RouteName and RoutePath are the plugin's file route, which streams a
// stored file at a link URL signed.
const (
	RouteName = "iridium.files"
	RoutePath = "/_iridium/files/{disk}/{path...}"
)

// filesystems is the app's disk configuration, which the plugin hands over
// as it registers.
var filesystems atomic.Pointer[config.Filesystems]

// Configure gives the package the app's disks, so URL knows each one's kind.
// The plugin calls it as it registers.
func Configure(fs config.Filesystems) { filesystems.Store(&fs) }

func diskConfig(name string) config.Disk {
	if fs := filesystems.Load(); fs != nil {
		return fs.Disks[name]
	}
	return nil
}

// URL returns the address a browser shows the stored file id in dir at:
//
//   - on a public local disk, its public URL (/storage/...);
//   - on a private local disk Laravel serves (one with a Mount), a signed
//     temporary URL;
//   - in a bucket, its URL when the disk sets one, else a presigned URL;
//     but the plugin's file route, signed, when Iridium's CSP is on (it lets
//     images load from the app's own origin only);
//   - on a local disk Laravel doesn't serve, the plugin's file route, signed.
//
// A signed link lasts to the end of the next hour, so a page shows the same
// link for an hour, and a browser can cache the file.
func (d *Driver) URL(ctx context.Context, dir, id string) (string, error) {
	if err := checkID(id); err != nil {
		return "", err
	}
	if err := checkDir(dir); err != nil {
		return "", err
	}
	p := Path(dir, id)
	disk := storage.Use(d.disk)
	until := time.Now().Truncate(time.Hour).Add(2 * time.Hour)
	switch c := diskConfig(d.disk).(type) {
	case config.LocalDisk:
		switch {
		case c.Mount != "" && c.Public:
			return disk.URL(ctx, p)
		case c.Mount != "":
			return disk.TemporaryURL(ctx, p, time.Until(until))
		}
	case config.S3Disk:
		switch {
		case iconfig.From(ctx).CSPMode:
		case c.URL != "":
			return disk.URL(ctx, p)
		default:
			return disk.TemporaryURL(ctx, p, time.Until(until))
		}
	case config.CloudDisk, config.ReadThroughDisk:
		if !iconfig.From(ctx).CSPMode {
			return disk.TemporaryURL(ctx, p, time.Until(until))
		}
	}
	return urls.TemporarySignedRouteUntil(ctx, RouteName, until, urls.Params{"disk": d.disk, "path": p})
}

// ColumnURL is an ImageColumn's StateFn showing the files a column holds,
// stored by d in dir:
//
//	ImageColumn("Image").StateFn(laravelfiles.ColumnURL[models.Post](images, "posts"))
//
// A file it can't link fails the request, as a callback's error does.
func ColumnURL[T core.Model](d *Driver, dir string) func(value string, ctx *ctxdriver.TableCell[T]) (string, error) {
	return func(value string, ctx *ctxdriver.TableCell[T]) (string, error) {
		return d.shown(ctx.GetRequest(), dir, value)
	}
}

// DisplayURL is a DisplayImage's URLFn showing the file a field holds,
// stored by d in dir. A file it can't link fails the request.
func DisplayURL[T core.Model](d *Driver, dir string) func(value string, ctx *ctxform.Field[T]) (string, error) {
	return func(value string, ctx *ctxform.Field[T]) (string, error) {
		return d.shown(ctx.GetRequest(), dir, value)
	}
}

// shown is URL for a page: nothing for an empty value.
func (d *Driver) shown(r *http.Request, dir, id string) (string, error) {
	if id == "" || r == nil {
		return "", nil
	}
	link, err := d.URL(r.Context(), dir, id)
	if err != nil {
		return "", fmt.Errorf("laravelfiles: linking %s on disk %q: %w", Path(dir, id), d.disk, err)
	}
	return link, nil
}

// Serve is the plugin's file route: it streams a file this package stored on
// a disk Disk was given, at a link URL signed (the route checks the
// signature first). It answers 404 for anything else.
func Serve(r *web.Request) *web.Response {
	disk, p := r.PathValue("disk"), r.PathValue("path")
	if !known(disk) || checkID(path.Base(p)) != nil || checkDir(path.Dir(p)) != nil {
		return web.Abort(http.StatusNotFound)
	}
	return web.DiskFile(storage.Use(disk), p)
}

// known reports whether Disk was given the disk name.
func known(name string) bool {
	found := false
	drivers.Range(func(_, v any) bool {
		found = v.(*Driver).disk == name
		return !found
	})
	return found
}
