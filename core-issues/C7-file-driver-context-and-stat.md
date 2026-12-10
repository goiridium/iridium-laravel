# Files: the request's context for drivers, and one-file lookups

## What happens

### 1. A driver can't take the request's context

`FilePondDriver`'s methods take no context (`core/files/interfaces.go:18-57`); only `Load` gets the request.

Some drivers can't be written that way:
- one whose storage is reached through the request's context, such as a tenant's disk or a storage registry kept in
  the context (Laravel for Go's `storage.Use` is one);
- a network store whose calls should stop when the request is cancelled.

The workaround is to build the store once at boot. That loses per-request configuration and cancellation.

### 2. Core lists a whole directory to check one file

To check one file ID, core lists the field's whole storage directory:

- **Every render of an upload field:** `core/field/fields/file_upload_resolvers.go:71`. It then keeps only the
  referenced IDs, through `referencedFiles` (`file_upload_concrete.go:496-504`).
- **Every submit:** `core/form/form_resolvers.go:200` and `:227`.
- **Reference checks:** `core/form/form_state_transport.go:994`, `:1012` and `:1036`, and
  `core/field/fields/file_upload_concrete.go:218`.

On a local disk this is a directory read per call. On object storage (S3, GCS, R2) it is a paginated LIST of every
object under the prefix: a slow, billed request on each render, growing with every upload any record has.

## Proposal

Two optional interfaces in `core/files`. `LocalFileUploader` doesn't change.

```go
// ContextBinder is a driver that needs the request's context. Before each
// call core makes while serving a request, it calls WithContext(r.Context())
// and uses the driver returned.
type ContextBinder interface {
	WithContext(ctx context.Context) FilePondDriver
}

// FileStater looks up one stored file without listing its directory. A file
// that isn't there is (nil, nil).
type FileStater interface {
	StatStorageFile(fileUID, storageDirectory string) (*FileReadData, error)
}
```

Two helpers keep the call sites short:

```go
// Bind returns d bound to ctx when d is a ContextBinder, else d.
func Bind(d FilePondDriver, ctx context.Context) FilePondDriver

// StoredFiles returns the stored files among ids: one StatStorageFile each
// when d is a FileStater, else ListStorageFiles filtered to ids (today's
// behaviour).
func StoredFiles(d FilePondDriver, storageDirectory string, ids ...string) (map[string]*FileReadData, error)
```

**The calls to bind,** each of which has the request:
- `core/form/lifecycle.go:1642` (`ProcessForOwner`) and `:1655` (`Load`);
- `core/form/file_net.go:219` (`RevertForOwner`);
- `core/form/form_resolvers.go:329` (`MoveProcessedForOwner`), and `:338`, `:367` and `:376` (`Delete`);
- every listing above.

**The listings to replace with `StoredFiles`:** the storage listings above, since each needs only the IDs the value
references.

**Left alone:** the temporary-file listings (`form_state_transport.go:1000` and `:1024`, `form_resolvers.go:268`,
`file_upload_concrete.go:214`). Each reads one draft's own directory, which stays small. A `StatTempFileForOwner` can
follow if a driver needs it.

## Options

- **A. Optional interfaces (recommended).** They break nothing, and a driver adds what it needs.
- **B. A context on every `FilePondDriver` method.** That is cleaner, but it breaks every custom driver and needs a
  MIGRATING.md entry. It also does nothing about the listings.

## Tests

- A driver that implements both interfaces sees the request context's value on each bound call.
- The render and submit paths call `StatStorageFile`, never `ListStorageFiles`.
- `LocalFileUploader` behaves as today, including a file that has left storage.

## Size and files

M: about 15 call sites in `core/form` and `core/field/fields`, plus `core/files` and tests. It breaks nothing.

Context: the Laravel for Go plugin, goiridium/iridium-laravel (its plan, Phase 6). It will offer a driver over
Laravel's storage disks, including S3, whose disks are found through the request's context.

## Built

On the local branch `claude/laravel-hooks`, uncommitted, as proposed, with the driver first in `Bind` and `ids`
variadic in `StoredFiles`. Tests: `core/files/context_test.go` and `core/form/file_context_test.go`.
