# Auth: let an app say who the signed-in user is

## What happens

Iridium knows a request's user only from its own `<prefix>session` cookie, which only `ctx.LoginUser` writes. An app
whose users sign in somewhere else has no supported way to tell Iridium who they are. That covers a session kept by
another framework (the Laravel for Go plugin is the first case), an SSO proxy that passes the user in a header, and
mTLS at a reverse proxy.

The closest seam is an auth middleware that sets `ctxkeys.User`, as AGENTS.md shows for tests. It leaves gaps:

- **The cookie still counts.** `ctx.User()` falls back to the cookie when `ctxkeys.User` is unset
  (`core/context/ctxbase/context.go:64-79`). `SessionVars.User()` reads only the cookie
  (`core/context/session/session.go:28-38`), and `RequireUserAccount` reads only the cookie too
  (`network/middleware/require_authentication.go:65-100`). So the identity depends on which path asks.
- **Iridium's own sign-in stays live.** Its login page and `LoginUser` still create cookie sessions. Those sessions
  bypass the external system's rules, such as a disabled account or a changed password.
- **Logout is Iridium's only.** `LogoutUser` clears Iridium's cookie and redirects to `/login`
  (`core/context/ctxbase/cookie.go:194-216`), while the external session goes on.
- **Nothing rotates on a change of identity.** `LoginUser` replaces the CSRF token, the anonymous ID and the session
  that holds the form-binding ID, and clears the htmx session (`cookie.go:89-104`). An external sign-in never calls it,
  so a token issued to one identity stays valid for the next one in that browser.

## Proposal

Three optional settings, plus one error:

```go
// config.IridiumConfig

// UserResolver, when set, is the only source of the request's user. It
// returns the user, or nil and no error for a guest. Iridium then never reads
// a user ID from <prefix>session, and its own login page and LoginUser are off.
UserResolver func(r *http.Request) (user.IUser, error)
// LoginURL is where a guest is sent to sign in, with the page to come back to.
LoginURL func(r *http.Request, returnTo string) string
// LogoutURL is where LogoutUser sends the browser, once Iridium's own state is
// cleared.
LogoutURL func(r *http.Request) string

// core/context/ctxbase
var ErrExternalAuth = errors.New("ctxbase: sign-in is handled outside Iridium")
```

`config` already imports `core/auth/user` (`config/config.go:13`), so this adds no import.

When `UserResolver` is set:

1. **One call per request.** The resolver runs at most once per request, and its answer is kept in the request's
   context.
2. **`RequireUserAccount`.**
   - A user goes into `ctxkeys.User`.
   - A guest goes to `LoginURL(r, page)`. Use `HX-Redirect` for htmx requests, as `redirectToLogin` does
     (`require_authentication.go:18-26`), and take `page` the way `pageURL` does (`context.go:161-175`).
   - A resolver error answers 500.
   - `<panel>/login` redirects to `LoginURL` as well (`loginRoute`, `require_authentication.go:33-42`).
3. **Every other reader uses the resolver, never the cookie's user ID:**
   - `ctx.User()` and `SessionVars.User()`;
   - through `ctx.User()`, the SSE identity check (`core/panel/panel_resolvable.go:660-704`) and nav-route tokens
     (`core/panel/panel_nav_route.go:107-120`).
4. **`LoginUser` and `LogoutUser`.** `LoginUser` returns `ErrExternalAuth`. `LogoutUser` clears Iridium's own state as
   it does today (the CSRF token, the anonymous ID, the htmx session), then redirects to `LogoutURL(r)` instead of
   `/login`.
5. **A change of identity rotates the browser's state.** The CSRF cookie also records the resolved user's ID. A
   request whose resolved user differs from it, whether a sign-in, a sign-out or another user, gets what `LoginUser`
   does:
   - a new CSRF token, sent in `X-CSRF-Token` (the client already picks it up: `static/js/components/security.js:37`);
   - a new anonymous ID and form-binding ID;
   - `ClearHTMXSession`.

   An unsafe request that carries the old token is refused, like any stale token.

These places read `<prefix>session` today, and each needs the check:
- `cookie.go:195` (`LogoutUser`);
- `cookie.go:242` (`GetFormBindingID`, which keeps storing the binding ID but must not treat a `user_id` as signed in);
- `context.go:71`;
- `session/session.go:29`;
- `require_authentication.go:65`;
- `refresh_session.go:53`.

`RefreshSession` then has nothing to renew: with no `expires_at` it already returns (`refresh_session.go:63-65`).

## Options

- **A. A resolver (recommended).** There is one authority, and its logout and account checks apply on the next
  request.
- **B. `LoginAs(user)`.** Iridium would mint its own cookie session from the external sign-in. That gives two sessions
  to keep in step. Iridium's cookie is a bearer token it can't revoke (see `LogoutUser`'s doc comment), so an
  external logout would leave Iridium signed in until the cookie expires. The request that switches users would
  need A's mechanism anyway, because the new cookie isn't on that request yet.
- **C. Only the auth-middleware seam.** It is fine for a prototype, but it leaves every gap above.

## Tests

- **With a resolver:**
  - a user passes `RequireUserAccount`, with `ctxkeys.User` set;
  - a guest goes to `LoginURL`: a 303, or `HX-Redirect` for htmx;
  - a resolver error is a 500;
  - `<panel>/login` redirects to `LoginURL`.
- **A forged cookie is ignored.** With a resolver set, a valid `<prefix>session` cookie naming another user changes
  nothing: not `ctx.User()`, not `SessionVars.User()`, not the SSE identity.
- **`LoginUser` and `LogoutUser`.** `LoginUser` returns `ErrExternalAuth`. `LogoutUser` redirects to `LogoutURL` and
  clears the CSRF and anonymous cookies.
- **A change of identity:**
  - it rotates the CSRF token, the anonymous ID and the form-binding ID, and triggers `ClearHTMXSession`;
  - a POST with the old token is refused with 403.
- **Without a resolver,** behaviour is unchanged: the existing tests pass.

## Limits

An open SSE stream rechecks its identity on a copy of its first request (`panel_resolvable.go:689-700`). A resolver
that reads per-request state therefore keeps its first answer until the stream reconnects, and an external logout
doesn't end open streams by itself. Closing one user's streams is a small change of its own (the plan's C14).

## Size and files

M. The files are `config/config.go`, `network/middleware/require_authentication.go`,
`network/middleware/csrf.go`, `core/context/ctxbase/{context.go,cookie.go}` and `core/context/session/session.go`,
plus AGENTS.md and tests. It breaks nothing.

Context: shared sign-in for the Laravel for Go plugin, goiridium/iridium-laravel (its plan, Phase 2). Its resolver
returns the user Laravel already loaded for the request.

## Built

On the local branch `claude/laravel-hooks`, uncommitted, as proposed. The resolver's once-per-request memo lives in a
new package, `core/auth/external` (`On`, `User`, `WithMemo`, `Identity`), which also refuses a resolved user with ID 0
(`ErrZeroID`). Tests: `core/auth/external/external_test.go`, `core/context/ctxbase/external_auth_test.go`,
`core/context/session/external_auth_test.go` and `network/middleware/external_auth_test.go`.
