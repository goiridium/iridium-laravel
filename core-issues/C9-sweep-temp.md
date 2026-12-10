# Files: sweep abandoned uploads once, on the app's schedule

## What happens

Uploads wait in a temp directory until their form is saved. Iridium's janitor deletes the abandoned ones: a goroutine
`StartJanitor` starts, which walks the directory on its own timer (`core/files/janitor.go:76-92`). An app that
schedules its own work, such as a Laravel for Go app with a scheduler, or several processes sharing one directory,
can't run the sweep on that schedule: it is reachable only through the goroutine. The sweep also leaves empty
directories behind, and walks with `filepath.Walk`, which stats every entry.

## Proposal

```go
// core/files

// SweepTemp deletes the files under root, the temp-upload directory, last
// changed more than olderThan ago, and the emptied directories below root:
// uploads abandoned before their form was saved. It is the janitor's sweep,
// run once, for an app that schedules it itself (one sweep per server, as
// each server keeps its own uploads). A missing root has nothing to sweep.
func SweepTemp(root string, olderThan time.Duration) error
```

The janitor calls it, so both run the same sweep. Along the way:

- `filepath.WalkDir`, stating only files;
- directories emptied by the sweep are removed, deepest first, unless they changed since the cutoff (an upload may be
  about to land in one);
- errors are joined and returned, rather than logged one by one, so a scheduler can report them.

## Options

- **Export the janitor's interval.** It would still be a goroutine per process, which an app with its own scheduler
  doesn't want.
- **Copy the sweep into the plugin.** About 20 lines, but the plugin and core would drift on what counts as
  abandoned.

## Tests

`core/files/context_test.go`, `TestSweepTempRemovesOnlyOldUploads`: old files and their emptied directories go, new
files and their directories stay, and a missing root is not an error.

## Size and files

S: `core/files/janitor.go` (about 50 lines) and a test.
