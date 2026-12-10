// Package laravelfiles stores Iridium's uploads on Laravel's disks.
//
//	avatars := laravelfiles.Disk("public")
//	FileUpload("Image", avatars).Path("posts")
//
// An upload waits on a private disk ("local" unless TempOn names another)
// until its form is saved, then moves to the field's directory on the disk.
// The model's column holds the file's name there, "<id>.<ext>": a random ID
// and the upload's extension, as Laravel's store names files. The file's
// path on the disk is the field's directory and that name (Path), which is
// what a Laravel handler passes to storage.Use("public").URL.
//
// URL, ColumnURL and DisplayURL give the address a browser shows a stored
// file at, whichever the disk is.
package laravelfiles

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"go.laravel.com/storage"

	"github.com/goiridium/iridium/core/files"
)

// TempPrefix is the directory, on the temp disk, that holds uploads waiting
// for their form to be saved.
const TempPrefix = "iridium-uploads"

// Driver is an Iridium upload driver (files.FilePondDriver) over a Laravel
// disk. Build one with Disk.
type Driver struct {
	disk string
	temp string
	ctx  context.Context
}

var (
	_ files.FilePondDriver = (*Driver)(nil)
	_ files.ContextBinder  = (*Driver)(nil)
	_ files.FileStater     = (*Driver)(nil)
)

// drivers are the disks Disk was given, for Serve and Sweep.
var drivers sync.Map // disk name → temp disk name

// Disk returns a driver storing uploads on the Laravel disk name, as
// configured in config.Filesystems.Disks.
func Disk(name string) *Driver {
	d := &Driver{disk: name, temp: "local"}
	d.register()
	return d
}

// TempOn returns d keeping waiting uploads on the disk name instead of
// "local", Laravel's private disk. With several servers, name a disk they
// share, such as the target disk itself: an upload reaches one server and its
// form's save may reach another.
func (d *Driver) TempOn(name string) *Driver {
	out := *d
	out.temp = name
	out.register()
	return &out
}

func (d *Driver) register() { drivers.Store(d.disk+"\x00"+d.temp, d) }

// Name is the Laravel disk d stores files on.
func (d *Driver) Name() string { return d.disk }

// WithContext returns d bound to ctx, the request's: Laravel finds its disks
// through it. Iridium binds each request's.
func (d *Driver) WithContext(ctx context.Context) files.FilePondDriver {
	out := *d
	out.ctx = ctx
	return &out
}

func (d *Driver) context() context.Context {
	if d.ctx == nil {
		return context.Background()
	}
	return d.ctx
}

func (d *Driver) target() *storage.Disk  { return storage.Use(d.disk) }
func (d *Driver) waiting() *storage.Disk { return storage.Use(d.temp) }

// Path is the path on the disk of the file id stored in directory dir: what
// Laravel's storage takes.
func Path(dir, id string) string {
	return path.Join(strings.Trim(dir, "/"), id)
}

var idPattern = regexp.MustCompile(`^[0-9a-f]{32}(\.[a-z0-9]{1,16})?$`)

// newID is a random file name with the upload's extension, when it has one
// a browser could rely on.
func newID(filename string) (string, error) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	id := hex.EncodeToString(random)
	if ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(filename), ".")); idPattern.MatchString(id + "." + ext) {
		id += "." + ext
	}
	return id, nil
}

// checkID refuses a file ID that d didn't make: the ID names a file on the
// disk, so it must never reach another.
func checkID(id string) error {
	if !idPattern.MatchString(id) {
		return fmt.Errorf("laravelfiles: %q is not a file ID", id)
	}
	return nil
}

// checkDir refuses a directory that leaves the disk's tree.
func checkDir(dir string) error {
	for _, segment := range strings.Split(strings.Trim(dir, "/"), "/") {
		if segment == ".." || segment == "." {
			return fmt.Errorf("laravelfiles: %q is not a directory on the disk", dir)
		}
	}
	return nil
}

func checkOwner(owner string) error {
	owner = strings.TrimSpace(owner)
	if owner == "" || owner == "." || owner == ".." || strings.ContainsAny(owner, `/\`) {
		return errors.New("laravelfiles: invalid draft owner")
	}
	return nil
}

func tempDir(dir string) string { return path.Join(TempPrefix, strings.Trim(dir, "/")) }

func draftDir(dir, owner string) string { return path.Join(tempDir(dir), ".drafts", owner) }

func (d *Driver) Process(uploads []*files.FileMetadata, tmpDirectory string) (string, error) {
	if err := checkDir(tmpDirectory); err != nil {
		return "", err
	}
	return d.store(uploads, tempDir(tmpDirectory))
}

func (d *Driver) ProcessForOwner(uploads []*files.FileMetadata, tmpDirectory, owner string) (string, error) {
	if err := checkDir(tmpDirectory); err != nil {
		return "", err
	}
	if err := checkOwner(owner); err != nil {
		return "", err
	}
	return d.store(uploads, draftDir(tmpDirectory, owner))
}

// store writes the one upload of a FilePond request under dir on the temp
// disk.
func (d *Driver) store(uploads []*files.FileMetadata, dir string) (string, error) {
	if len(uploads) != 1 || uploads[0] == nil || uploads[0].FileHeader == nil {
		return "", errors.New("laravelfiles: expected one uploaded file")
	}
	id, err := newID(uploads[0].FilenameUnsafe)
	if err != nil {
		return "", err
	}
	body, err := uploads[0].FileHeader.Open()
	if err != nil {
		return "", err
	}
	defer body.Close()
	if err := d.waiting().WriteStream(d.context(), path.Join(dir, id), body); err != nil {
		return "", fmt.Errorf("laravelfiles: storing an upload on disk %q: %w", d.temp, err)
	}
	return id, nil
}

func (d *Driver) MoveProcessed(id, dir string) error {
	return d.promote(id, dir, tempDir(dir))
}

func (d *Driver) MoveProcessedForOwner(id, dir, owner string) error {
	if err := checkOwner(owner); err != nil {
		return err
	}
	return d.promote(id, dir, draftDir(dir, owner))
}

// promote moves the waiting upload id from from on the temp disk to dir on
// the disk.
func (d *Driver) promote(id, dir, from string) error {
	if err := checkID(id); err != nil {
		return err
	}
	if err := checkDir(dir); err != nil {
		return err
	}
	ctx := d.context()
	destination := Path(dir, id)
	if stored, err := d.target().Exists(ctx, destination); err != nil {
		return err
	} else if stored {
		return files.ErrAlreadyStored
	}
	source := path.Join(from, id)
	if d.temp == d.disk {
		return d.target().Move(ctx, source, destination)
	}
	return d.waiting().MoveToDisk(ctx, source, d.target(), destination)
}

func (d *Driver) Revert(id, tmpDirectory string) error {
	return d.discard(id, tmpDirectory, tempDir(tmpDirectory))
}

func (d *Driver) RevertForOwner(id, tmpDirectory, owner string) error {
	if err := checkOwner(owner); err != nil {
		return err
	}
	return d.discard(id, tmpDirectory, draftDir(tmpDirectory, owner))
}

func (d *Driver) discard(id, dir, from string) error {
	if err := checkID(id); err != nil {
		return err
	}
	if err := checkDir(dir); err != nil {
		return err
	}
	return ignoreMissing(d.waiting().Delete(d.context(), path.Join(from, id)))
}

// Load serves the stored file id to the uploader, after Iridium's own
// checks: images, PDFs and plain text inline, anything else as a download.
func (d *Driver) Load(w http.ResponseWriter, r *http.Request, id, dir string) error {
	if err := checkID(id); err != nil {
		return err
	}
	if err := checkDir(dir); err != nil {
		return err
	}
	file, err := d.target().ReadStream(r.Context(), Path(dir, id))
	if err != nil {
		return err
	}
	defer file.Close()
	disposition := "attachment"
	if servedInline(id) {
		disposition = "inline"
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": id}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	if file.ContentType != "" {
		w.Header().Set("Content-Type", file.ContentType)
	}
	http.ServeContent(w, r, id, file.LastModified, file)
	return nil
}

// servedInline reports whether a stored file may show in the browser rather
// than download: raster images, PDFs and plain text, as Iridium's own driver.
func servedInline(name string) bool {
	contentType, _, _ := mime.ParseMediaType(mime.TypeByExtension(path.Ext(name)))
	switch {
	case contentType == "image/svg+xml":
		return false
	case strings.HasPrefix(contentType, "image/"), contentType == "application/pdf", contentType == "text/plain":
		return true
	}
	return false
}

func (d *Driver) Delete(id, dir string) error {
	if err := checkID(id); err != nil {
		return err
	}
	if err := checkDir(dir); err != nil {
		return err
	}
	return ignoreMissing(d.target().Delete(d.context(), Path(dir, id)))
}

// FindFileByUUID returns the disk path and name of the stored file id in the
// first of dirs holding it.
func (d *Driver) FindFileByUUID(id string, dirs ...string) (string, string, error) {
	if err := checkID(id); err != nil {
		return "", "", err
	}
	for _, dir := range dirs {
		if checkDir(dir) != nil {
			continue
		}
		if _, err := d.StatStorageFile(id, dir); err == nil {
			return Path(dir, id), id, nil
		}
	}
	return "", "", fmt.Errorf("laravelfiles: no stored file %q: %w", id, fs.ErrNotExist)
}

// StatStorageFile looks up one stored file, for Iridium's checks of the
// files a form references.
func (d *Driver) StatStorageFile(id, dir string) (*files.FileReadData, error) {
	if checkID(id) != nil || checkDir(dir) != nil {
		return nil, files.ErrNotStored
	}
	meta, err := d.target().Stat(d.context(), Path(dir, id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, files.ErrNotStored
	}
	if err != nil {
		return nil, err
	}
	return readData(id, meta), nil
}

func readData(id string, meta storage.Metadata) *files.FileReadData {
	return &files.FileReadData{Name: id, Size: meta.Size, MIME: meta.ContentType, Extension: path.Ext(id)}
}

func (d *Driver) ListStorageFiles(dir string) (map[string]*files.FileReadData, error) {
	if err := checkDir(dir); err != nil {
		return nil, err
	}
	return list(d.context(), d.target(), strings.Trim(dir, "/"))
}

func (d *Driver) ListTempFiles(tmpDirectory string) (map[string]*files.FileReadData, error) {
	if err := checkDir(tmpDirectory); err != nil {
		return nil, err
	}
	return list(d.context(), d.waiting(), tempDir(tmpDirectory))
}

func (d *Driver) ListTempFilesForOwner(tmpDirectory, owner string) (map[string]*files.FileReadData, error) {
	if err := checkDir(tmpDirectory); err != nil {
		return nil, err
	}
	if err := checkOwner(owner); err != nil {
		return nil, err
	}
	return list(d.context(), d.waiting(), draftDir(tmpDirectory, owner))
}

func (d *Driver) CountStorageFiles(dir string) (int, error) {
	listed, err := d.ListStorageFiles(dir)
	return len(listed), err
}

func (d *Driver) CountTmpFiles(tmpDirectory string) (int, error) {
	listed, err := d.ListTempFiles(tmpDirectory)
	return len(listed), err
}

// list describes the files this package stored directly in dir on disk.
func list(ctx context.Context, disk *storage.Disk, dir string) (map[string]*files.FileReadData, error) {
	out := map[string]*files.FileReadData{}
	for file, err := range disk.Files(ctx, dir) {
		if errors.Is(err, fs.ErrNotExist) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		id := path.Base(file)
		if checkID(id) != nil {
			continue
		}
		meta, err := disk.Stat(ctx, file)
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed since it was listed
		}
		if err != nil {
			return nil, err
		}
		out[id] = readData(id, meta)
	}
	return out, nil
}

func ignoreMissing(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
