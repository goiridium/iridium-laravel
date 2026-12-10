# Iridium core issues, drafted

Drafts for the owner to review and file on [goiridium/iridium](https://github.com/goiridium/iridium/issues). None is
filed. Each is framework-neutral: core never imports Laravel, and every hook is optional, so an app that doesn't use
it sees no change.

| # | Draft | Needed by | Size |
|---|---|---|---|
| C1 | [Auth: let an app say who the signed-in user is](C1-external-sign-in.md) | Phase 2, shared sign-in | M |
| C2 | [Auth: user lookups with the request's context](C2-context-user-lookups.md) | own-session mode; Phase 1's demo | S |
| C5 | [Forms: a form-level `Validate` hook that can fail fields](C5-form-validate-hook.md) | Phase 5, validation | S–M |
| C7 | [Files: the request's context for drivers, and one-file lookups](C7-file-driver-context-and-stat.md) | Phase 6, files | M |
| C10 | [SSE: carry sends between processes](C10-broker-relay.md) | Phase 4, live updates | S |
| C3 | [Auth: send a guest back to the page they asked for after signing in](C3-login-return-page.md) | Phase 2; own-session mode | S |
| C6 | [Forms: a rule's request context](C6-rule-context.md) | Phase 5, `laravelrules.Check` | S |
| C9 | [Files: sweep abandoned uploads once, on the app's schedule](C9-sweep-temp.md) | Phase 6, the upload sweep | S |
| C11 | [Middleware: hand recovered panics to the app's error reporting](C11-panic-reporter.md) | Phase 8 | S |
| C15 | [Notifications: the inbox's store in the request's context](C15-inbox-context.md) | Phase 7, the inbox | S |

Phases are those of [INTEGRATION-PLAN.md](../INTEGRATION-PLAN.md). Code references are to Iridium `v0.3.0-alpha.5`
(5f7a94522). Every change is built, with its tests, on the local branch `claude/laravel-hooks`, uncommitted.

The plan's other core changes (§7) are not needed now: C4 (a denial keeps its status) is optional, C8 is covered by
the plugin's file route, C12 by the plugin's own templates, and C14 waits on Q9. C13 was dropped, since the plugin
hands Iridium Laravel's client address.
