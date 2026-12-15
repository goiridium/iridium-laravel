# Iridium core issues

The hooks the plugin needs from [goiridium/iridium](https://github.com/goiridium/iridium). They began as these drafts,
none filed; [goiridium/iridium#89](https://github.com/goiridium/iridium/pull/89) added them, reworked into
Iridium's own design, and [goiridium/iridium#90](https://github.com/goiridium/iridium/pull/90) built on it. Both
are in Iridium `v0.4.0-alpha.1`; `ctxrules.PathOf` (C16, no draft) followed in `v0.4.0-alpha.2`. Each is
framework-neutral: core never imports Laravel. The drafts stay as the record of what the plugin asked for and why;
where #89 differs, the table says how.

| # | Draft | Needed by | Where |
|---|---|---|---|
| C1 | [Auth: let an app say who the signed-in user is](C1-external-sign-in.md) | `SignInWithLaravel` | #89, as `config.IridiumConfig.Guard`: a `guard.Guard` (`User`, `LoginURL`, `Logout`) |
| C2 | [Auth: user lookups with the request's context](C2-context-user-lookups.md) | `Users`, `SignInWithLaravel` | #89, as `user.Provider` (`FindByID(ctx, id)`, `FindByIdentifier`) for `sessionguard`; user IDs are strings |
| C3 | [Auth: send a guest back to the page they asked for after signing in](C3-login-return-page.md) | sign-in | #89, through the guard's `LoginURL(r, panelPath, returnTo)` |
| C5 | [Forms: a form-level `Validate` hook that can fail fields](C5-form-validate-hook.md) | `laravelrules` | Dropped: `laravelrules` checks through field rules (C6), memoised per request, and `BeforeAction` |
| C6 | [Forms: a rule's request context](C6-rule-context.md) | `laravelrules` | #89: a rule gets `*ctxform.Field`, with `FieldPath()`, and messages through `rules.Message` |
| C7 | [Files: the request's context for drivers, and one-file lookups](C7-file-driver-context-and-stat.md) | `laravelfiles` | #89: `files.FilePondDriver` takes a context and an owner; `StatStorageFile` is part of it |
| C9 | [Files: sweep abandoned uploads once, on the app's schedule](C9-sweep-temp.md) | the upload sweep | #89 |
| C10 | [SSE: carry sends between processes](C10-broker-relay.md) | `RelayDatabase` | #89, on the app's own broker (`app.Broker()`), not a global |
| C11 | [Middleware: hand recovered panics to the app's error reporting](C11-panic-reporter.md) | Laravel's error reporting | #89, as `config.ErrorReporter`, which also gets callbacks' errors (`report.Panic` for panics) |
| C15 | [Notifications: the inbox's store in the request's context](C15-inbox-context.md) | `Notifications` | #89: the store's methods and `Persist(ctx, ...)` take the context |

#89 also brings what the drafts didn't ask for, which the plugin now uses: `auth.Response` for access checks (C4 of
the plan: a denial keeps its message and status), `config.ParseEnv`, per-app state in place of globals, and
`gormdriver.New[T](db)`. #90 has callbacks return `(value, error)`.

Code references in the drafts are to Iridium `v0.3.0-alpha.5` (5f7a94522). The plan's other core changes (§7): C8 is
covered by the plugin's file route, C12 by the plugin's own templates, C14 waits on Q9, and C13 was dropped, since the
plugin hands Iridium Laravel's client address.
