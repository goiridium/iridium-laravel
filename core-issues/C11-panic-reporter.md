# Middleware: hand recovered panics to the app's error reporting

## What happens

`middleware.Recovery` logs every panic it recovers and answers 500 (`network/middleware/panic_catch.go:22`). An app
with its own error reporting, such as Sentry or Laravel for Go's `laravel.Report`, never hears of them: the panic is a
log line, without the request it happened in. Separately, `sse.send` logs a marshalling error with the standard
library's `log.Printf` (`network/sse/sse.go:728`), so that line skips Iridium's logger and whatever the app routed it
to.

## Proposal

```go
// network/middleware

// OnPanic has Recovery hand each panic it recovers to report, with the
// request, the value the handler panicked with and the stack, instead of
// logging it: an app passes its panics to its own error reporting. A report
// that panics too is logged with the panic. A nil report restores the log.
func OnPanic(report func(r *http.Request, value any, stack []byte))
```

- It is a setter rather than a variable: `Recovery` reads it on every panic, and an atomic pointer keeps setting it
  race-free.
- A report replaces the log line instead of adding to it, since the app's reporter usually logs the error itself.
- `Recovery`'s response is unchanged: a 500, or an aborted connection once part of the response has gone out.

`sse.send` logs through `logger.Error`, like the rest of the package.

## Options

- **A field on `IridiumConfig`.** Config is read at startup; a reporter is wired by code, often by a library such as
  the Laravel plugin, which doesn't own the config.
- **Wrap `Recovery` in the app.** An app can't: panels mount `Recovery` themselves, and a recovered panic never reaches
  an outer handler.

## Tests

`network/middleware/panic_report_test.go`, `TestOnPanicHandsPanicsToTheApp`: the report gets the request, the value
and a stack; a panicking report is logged with the panic; a nil report restores the log line; the response is a 500
either way.

## Size and files

S: `network/middleware/panic_catch.go` (about 35 lines), `network/sse/sse.go` (1), and a test.
