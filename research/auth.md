> Research report behind [INTEGRATION-PLAN.md](../INTEGRATION-PLAN.md), 2026-12-09: sign-in, sessions and authorization. Read-only research
> against go.laravel.com v0.3.0 and Iridium v0.3.0-alpha.5. Where this report and the plan differ, the plan is right
> (its §13 lists where).

# Iridium × Laravel for Go: authentication, sessions, authorization

Paths: `IR/` is Iridium. Its repo HEAD is tag v0.3.0-alpha.5 (5f7a945), clean and identical to the module copy, so nothing I relied on differs between the two. `LV/` is go.laravel.com@v0.3.0 and `PL/` is the plugin. Nothing was built.

**The finding that shapes everything (Web group).** Laravel saves its session before Iridium runs.
- `Router.Handle` wraps the mux in `web.WrapHandler`, which runs it as a stream after the middleware chain has returned (LV/routing/router.go:152-162; LV/web/standard.go:9-24) [source].
- `StartSession` saves as soon as `next` returns (LV/middleware/session.go:55-70). The kernel writes the response after the chain, with the stream last (LV/web/kernel.go:180,190; LV/web/response.go:325-335) [source].
- So Iridium can **read** Laravel's user, but anything it writes to Laravel's session is lost: login, logout, password change, intended URL, flash. Those APIs also take a `*web.Request`, which Iridium doesn't have (LV/auth/guard.go:121-172) [source].
- Every Laravel-side write must therefore happen in a Laravel handler [inferred].

## 1. Shared sign-in with Laravel as the authority

**How Iridium identifies the user today [source]**
- The session is a gorilla `CookieStore` (IR/core/iridium/app.go:126-127). The cookie `<prefix>session` holds `user_id`, `created_at` and `expires_at` (IR/core/context/ctxbase/cookie.go:94-99).
- `user.SessionUser(values, now)` (IR/core/auth/user/session.go:28-58) checks expiry, `user_id` and `UserFactory`, then calls `GetByID` (:48). That is the only place `GetByID` is called.
- Three callers use it:
  - `RequireUserAccount` sets `ctxkeys.User`, or redirects to `<panel>/login` (IR/network/middleware/require_authentication.go:58,65-103).
  - `ctx.User()` uses `ctxkeys.User` if set, else reads the cookie (IR/core/context/ctxbase/context.go:64-80).
  - `SessionVars.User()` reads only the cookie (IR/core/context/session/session.go:28-38).
- SSE identity (a probe on the root tier: IR/core/panel/panel_resolvable.go:650,665-681) and nav-route tokens (IR/core/panel/panel_nav_route.go:107-119) are built on `ctx.User()`.

**Option A (resolver) vs option B (`LoginAs`) [inferred from the cited code]**

| | A: resolver | B: `LoginAs` |
|---|---|---|
| Security | One authority. Laravel's logout, password fingerprint (LV/auth/guard.go:293-309,542-550) and `Users.Find` filters apply on the next request. | Adds a bearer cookie that Iridium can't revoke (cookie.go:190-193). |
| Session fixation | Laravel regenerates the session ID at login (guard.go:483-489). | Fine: `LoginAs` would issue a fresh cookie, as cookie.go:94 does. |
| Logout | Laravel's logout applies on the next request. | Iridium's logout must also end Laravel's session, which it can't do (see the finding). Otherwise the sync signs the user straight back in. |
| CSRF rotation | Must rotate when the identity changes (below). | Kept (cookie.go:91-92,104). |
| Throttle | Not involved. | Not involved. |
| RefreshSession | A no-op, because there is no `expires_at` (IR/network/middleware/refresh_session.go:63-66). | Two lifetimes to keep aligned. |
| The request that switches users | n/a | The new cookie isn't on that request yet, so B must also inject `ctxkeys.User`, which is A's mechanism anyway. |

**Recommendation: A.** It goes in Iridium core and stays framework-neutral. Config already imports `core/auth/user` (IR/config/config.go:13).
```go
// IR/config/config.go, on IridiumConfig
UserResolver func(r *http.Request) (user.IUser, error) // nil, nil = guest; when set, <prefix>session is never read
LoginURL     func(r *http.Request, returnTo string) string
LogoutURL    func(r *http.Request) string
// IR/core/context/ctxbase
var ErrExternalAuth = errors.New("sign-in is handled outside Iridium")
```
- **`RequireUserAccount` when a resolver is set:**
  - A user goes into `ctxkeys.User`.
  - A guest is sent to `LoginURL(r, page)`, using HX-Redirect for htmx requests as at :18-26. `page` comes from `HX-Current-Url`, as `pageURL` does it (context.go:161-174).
  - A resolver error returns 500.
  - Requests for `<panel>/login` redirect to `LoginURL`.
- **Identity hygiene:** store the user ID next to the CSRF token. When it changes, do what `LoginUser` does:
  - put a new token in the `X-CSRF-Token` response header (the client picks it up: IR/static/js/components/security.js:35-38);
  - issue new anonymous and form-binding IDs;
  - trigger `ClearHTMXSession`.
- **Elsewhere in core:**
  - `ctx.User()` and `SessionVars.User()` fall back to the resolver.
  - `LoginUser` returns `ErrExternalAuth`.
  - `LogoutUser` clears Iridium's state and redirects to `LogoutURL` (today it redirects to `/login`, cookie.go:214).
- **Files:** config/config.go, network/middleware/require_authentication.go, core/context/ctxbase/{context.go,cookie.go}, core/context/session/session.go, tests, AGENTS.md. Effort **M**.
- **Why it has to be in core [inferred]:**
  - A plugin `AuthMiddleware` that sets `ctxkeys.User` is enough for a prototype; it is the test seam at IR/AGENTS.md:669-677.
  - But `<prefix>session` would still be honoured outside the auth tier and when SSE identifies a stream (panel_resolvable.go:673-681).
  - And a leftover Iridium login page (PL/demo/iridium/panels/admin_panel.go:51) creates sessions that bypass Laravel's `Users` filters.
- **Plugin side (M)** [source+inferred]: `func (p *Plugin) SignInWithLaravel[U auth.Authenticatable](opts ...SignInOption) *Plugin`.
  - It forces the Web group, checks at boot that `m.Web` contains `auth.Session[U]` (`web.Stack` is a slice: LV/web/web.go:193), and sets the three hooks.
  - Its resolver calls `auth.ID(r.Context())`, which never panics (LV/auth/auth.go:86-96). It then calls `auth.User[U]` and recovers its panic on a type mismatch (:68-78).
  - It reuses the user Laravel already loaded, so each request does one user lookup instead of two.
- **Risks [source+inferred]:**
  - SSE rechecks reuse the stream's original request context (panel_resolvable.go:697). Open streams therefore outlive a Laravel logout until they reconnect.
  - `/static/...` is mounted in the same group as the panel (PL/plugin.go:163-169,269-283). Under Web, every asset request:
    - loads the session and the user;
    - saves the session again;
    - becomes Laravel's "previous URL" (LV/middleware/session.go:52-62). htmx GETs do too, because htmx sends no `X-Requested-With`.

    Mount `/static` in the Bare group instead (**S**).

## 2. Sign-in flow
- **Guest to Laravel's login and back:**
  - `ErrUnauthenticated` stores `r.FullURL()` as the intended URL and redirects to the route named `login` (LV/auth/auth.go:127-134; LV/auth/middleware.go:155-159). The session key is unexported (:13) [source].
  - Putting `auth.Authenticate{}` on the whole mount would hand htmx a 302 that it follows, so the login page would render inside the panel. It would also block Iridium's guest pages [inferred].
  - Instead, `LoginURL` points at a plugin "bounce" route outside the mounts, `GET /_iridium/login?to=…`, guarded by `auth.Authenticate{}` [inferred]:
    1. Laravel remembers the bounce URL as the intended URL.
    2. The app's login handler ends with `auth.RedirectIntendedRoute(...)` (LV/auth/middleware.go:136; authentication.md "Attempting a login").
    3. The bounce redirects to `to`, but only if `to` is a local path under a mount.

    This uses public API only.
  - If `auth.ID` is set but the resolver still refuses the user, answer 403. Bouncing would loop.
  - Without a `login` route, Laravel answers 401 (auth.go:128-130). The plugin should check `urls.Has` (LV/urls/urls.go:149) at boot [source].
- **The reverse, for apps that keep Iridium's login page:** use own-session mode in the Bare group [source+inferred].
  - Laravel routes can accept Iridium's user through `auth.Via[U]`, given a function that reads `auth.Store` and calls `SessionUserContext` (§3).
  - `Via` rejects guests with `ErrUnauthenticated` (LV/auth/middleware.go:78-120), so the app also needs a Laravel `login` route that redirects to `/admin/login`.
  - Iridium's login page always lands on `/` (IR/core/page/example/login.go:68) [source]. Core should honour a local `?return=` (**S**).
- **Logout:**
  - Started in Laravel: the next Iridium request sees a guest. That is immediate with server-side session drivers, but not with the cookie driver (session.md "Regenerating the session ID") [docs].
  - Started in Iridium: `LogoutURL` returns a `urls.TemporarySignedRoute` (urls.go:170) bound to the user's ID. Its Laravel handler checks the signature and `auth.ID`, then calls `auth.Logout`. That rotates the remember token and invalidates the session (guard.go:153,407-426) [source+inferred].
- **Remember me:** Laravel's 400-day `remember_web` cookie (authentication.md "Remembering users") also restores sessions on Iridium requests, because the restore runs in middleware (guard.go:312-330) [docs+source]. Iridium has no remember-me of its own.
- **Session lifetime:**
  - Laravel uses `SESSION_LIFETIME` minutes of inactivity, 120 by default, and documents no absolute cap (session.md "Configuration") [docs].
  - Every Web-group Iridium request saves the session again, which keeps it alive. A long-running SSE stream does not [source].
  - Iridium's 8-hour `SessionMaxAge` and 24-hour refresh cap (IR/config/config.go:533-538; refresh_session.go:14-16) stop applying [inferred].
- **Email verification:** add an option, `func VerifiedEmail() SignInOption` [source+docs].
  - With it, the resolver treats unverified users as guests, and the bounce route adds `auth.RequireVerifiedEmail{}`.
  - That middleware remembers the bounce and redirects to `verification.notice`, or answers 403 if that route doesn't exist (LV/auth/middleware.go:59-76).
  - After verifying, `RedirectIntended` brings the user back (verification.md "Verifying the email").
  - `U` must implement `MustVerifyEmail` or Laravel panics (guard.go:475-478), so check this at boot.

## 3. A generic user adapter
- **Where Iridium looks users up [source]:**
  - `GetByID` is called only in `SessionUser` (session.go:48), which is reached from require_authentication.go:86, context.go:75 and session/session.go:33.
  - `GetByIdentifier` is called only in `checkCredentials` (cookie.go:128), under `LoginUser`.
  - All of these have the request at hand. The context is simply dropped at the `SessionUser`/`IUser` boundary.
  - Under option A neither lookup runs, because the resolver wraps the user Laravel already loaded. The lookups matter only in own-session mode [inferred].
- **What Laravel needs to look a user up [source]:**
  - `Users[U].Find(ctx, id string)` and `FindForLogin(ctx, login)` (LV/auth/users.go:23-37).
  - `ModelUsers` uses `model.Find[U]` (:70-82), which panics when the context doesn't carry the app (LV/internal/scope/scope.go:24-35). The kernel adds the app to every request, Bare included (LV/web/kernel.go:346-350).
  - The unexported `usersOf` picks the app's provider (guard.go:187-197), so the app has to pass its provider to the plugin.
- **Core change (S):**
  ```go
  // IR/core/auth/user
  type ContextLookup interface {
  	GetByIDContext(ctx context.Context, id uint) (IUser, error)
  	GetByIdentifierContext(ctx context.Context, identifier string) (IUser, error)
  }
  func SessionUserContext(ctx context.Context, values map[any]any, now time.Time) (IUser, error)
  ```
  Core uses these whenever the user type implements them, passing `r.Context()` at the four call sites.
- **Plugin (S):**
  ```go
  type User[U auth.Authenticatable] struct{ Model *U }
  func (p *Plugin) Users[U auth.Authenticatable](users auth.Users[U], identifier func(*U) string) *Plugin
  func UserOf[U auth.Authenticatable](p user.Provider) (*U, bool)
  ```
  - `GetID` parses `AuthIdentifier()`, and `GetPasswordHash` returns `AuthPassword()`.
  - The context-aware lookups call `users`, defaulting to `ModelUsers`. The context-free lookups return an error.
  - `Users` sets `user.UserFactory` directly (IR/core/auth/user/user_resolver.go:5-7), because `RegisterType` can't carry configuration.
  - If `*U` already implements `IUser` (as PL/demo/models/user_iridium.go does), the resolver returns it unwrapped, so `ctx.UserAs[*models.User]()` keeps working.
  - The adapter deliberately has no `PasswordHashUpdater` (see §6).
  - Only numeric user keys work: `GetID()` returns a `uint`, while `AuthIdentifier()` is text (users.go:137-150) [inferred].

## 4. Authorization
- **What Laravel offers [source+docs]:**
  - An ability is `auth.Ability[U] func(ctx, *U) error`, built by a constructor that captures the record (LV/auth/policy.go:10-28). A `GuestAbility` also runs for guests (:36-44).
  - Denials are `*Denial{Status, Message}`, made by `Allow`, `Deny`, `DenyAsNotFound` or `DenyWithStatus` (:52-101).
  - `Can` and `Authorize` read the user from the request's guard and panic when there is no guard (:105-128). `Allows` and `AuthorizeFor` take the user as an argument (:130-147).
  - There is no registry and no before-hook; an admin bypass is written as a wrapper function (authorization.md "Writing policies" and "Allowing administrators everything").
- **Iridium's callback types [source]:**
  - Resources, groups and pages: `func(*ctxpanel.PanelPage) bool` (IR/core/resource/resource.go:75; IR/core/page/pages/panel_nav_group.go:87, panel_table_page.go:74, panel_form_page.go:88, custom_panel_page.go:85).
  - Record pages: `func(*ctxpanel.PanelPageRecord[T]) bool`, with the record in `.Model`. A missing record gives 404; returning false gives 403 (pages/panel_form_record_page.go:78-100).
  - Actions: `Can(func(R) bool)` for the route and `HiddenFn`/`DisabledFn(func(B) bool)` for the button (IR/core/action/actions/action_resolvable.go:188,324,339). The contexts R and B are:

    | Action | R (route) | B (button) |
    |---|---|---|
    | Page header | `*ctxpanel.PanelPage` | same |
    | Record page header | `*ctxpanel.PanelPageRecord[T]` (IR/core/page/page_actions.go:13-17) | same |
    | Table row | `*ctxtable.TableRowAction[T]` | same |
    | Bulk | `*ctxtable.TableBulkAction[T]` (records in `.Models`) | `*ctxtable.Table[T]` |
    | Table header | `*ctxtable.Table[T]` (IR/core/table/tableactions/table_actions.go:14-29) | same |
    | Panel header | `*ctxaction.Action` | same |
    | User menu | `*ctxpanel.PanelMenu` (IR/core/panel/constants.go:12-20) | same |

  - All of these satisfy `ctxbase.CustomContext`, which has `GetRequest()` and `User()` (IR/core/context/ctxbase/interface.go:9-17). That is how a helper reaches the request context.
- **Helpers (plugin, S):**
  ```go
  func Allows[U any, A ~func(context.Context, *U) error](ctx ctxbase.CustomContext, ability A) bool
  func For[C ctxbase.CustomContext, U any, A ~func(context.Context, *U) error](ability A) func(C) bool
  func Record[T core.Model, U any, A ~func(context.Context, *U) error](ability func(*T) A) func(*ctxpanel.PanelPageRecord[T]) bool
  func Row[T core.Model, U any, A ~func(context.Context, *U) error](ability func(*T) A) func(*ctxtable.TableRowAction[T]) bool
  func Bulk[T core.Model, U any, A ~func(context.Context, *U) error](ability func(*T) A) func(*ctxtable.TableBulkAction[T]) bool
  ```
  - Usage: `CanAccess(iridiumlaravel.For[*ctxpanel.PanelPage](policies.ViewAnyPost()))` and `edit.CanAccess(iridiumlaravel.Record(policies.UpdatePost))`. `For` needs its context type spelled out.
  - `Allows` passes `ctx.User()` and `GetRequest().Context()` to `auth.Allows`. So it works in Bare mode, and in contexts built on `context.Background()` (IR/core/notification/notification.go:180-181) [inferred].
  - Keeping `A` generic lets a `GuestAbility` see guests. Errors and panics count as a denial and are logged [inferred].
  - Where each ability goes:

    | Ability | Callback |
    |---|---|
    | viewAny | resource or table page `CanAccess` |
    | create | form page `CanAccess` |
    | view, update | record page `CanAccess` |
    | delete | `Can` on the record page header or row action |
    | bulk | bulk action `Can`; its button stays visible and the route refuses (action_resolvable.go:184-187) |

  - Don't use Iridium's `gate`/`policy` packages; they are unsupported during the alpha (IR/AGENTS.md:319-320).
- **What a bool loses [source+inferred]:**
  - The Denial's status is dropped, so `DenyAsNotFound` becomes 403. An optional core `CanAccessErr` would keep it (**S**).
  - A row action's `Can` runs on every rendered row (action_resolvable.go:184-187), so abilities that query the database cost one query per row.
- **Row visibility:**
  - Laravel scopes are plain `func(*model.Builder[T]) *model.Builder[T]` functions applied per query; there are no global scopes (models.md "Scopes"; LV/model/query.go:510). Iridium's GORM driver can't run them [docs+source].
  - Use `DriverFn` (IR/core/table/table_definition.go:391) to return a new `gormdriver.New[T]().WithGlobalQuery(...)` on each request, since `WithGlobalQuery` mutates its receiver (IR/core/driver/gormdriver/driver.go:216-223) [source].
  - Give that driver to the model's tables, forms and actions alike (IR/AGENTS.md:337-362) [source].
  - A future Laravel model driver should accept a Laravel scope [inferred].

## 5. CSRF and cookies
- **Keeping Iridium's CSRF and skipping Laravel's is sound [source+docs]:**
  - Iridium requires `X-CSRF-Token` to match the token in its encrypted `<prefix>csrf` cookie on every unsafe method (IR/network/middleware/csrf.go:63-80), and its cookies are SameSite=Strict (IR/config/config.go:431-436).
  - Laravel's check reads the same header but compares it with Laravel's own session token (LV/middleware/csrf.go:110,128). Requests without `Sec-Fetch-Site` (plain HTTP, older browsers: csrf.md "Sending the token") would get 403 on every Iridium post.
  - The one gap, rotation at sign-in and sign-out, is covered by §1's identity-change rotation.
- **What `EncryptCookies` touches [source]:**
  - The kernel copies `hr.Cookies()` into the request's own state (LV/web/kernel.go:310-316,337). `EncryptCookies` decrypts that copy, and `SetCookies` replaces only that state (LV/middleware/cookies.go:34-47; LV/web/request.go:612-621).
  - `WrapHandler` passes `r.Request` to Iridium with its `Cookie` header untouched (standard.go:20).
  - On the way out, it encrypts only `res.Cookies()` (cookies.go:51-60). Iridium's `Set-Cookie` headers are written later, by the stream.
- **Stable behaviour or accident?**
  - The outgoing side is by design. standard.go:9-12 documents it, and cookies.md "Cookies and encryption" says "`EncryptCookies` encrypts only the cookies on responses that pass back through it" [docs].
  - The incoming side is incidental and undocumented. Standard handlers even see Laravel's own cookies still encrypted. A future fix that writes decrypted values back into the header would drop Iridium's cookies [inferred].
- **Recommendation (S) [source+inferred]:**
  - Add these to `EncryptCookies.Except`:
    - `<prefix>session`, `<prefix>csrf` and `<prefix>anon-id` (IR/config/config.go:473-499);
    - `iridium-locale` (IR/i18n/translator.go:16), which JavaScript writes (IR/static/js/utils/i18n.js:226).
  - This weakens nothing. The session and CSRF cookies are already encrypted and signed with Iridium's keys (app.go:127), and the anonymous ID isn't secret (cookie.go:218-222).
  - In `Registrar.Middleware` (LV/package.go:145), find the `EncryptCookies` in `m.Web` and `Replace` it with a clone whose `Except` is extended (LV/web/web.go:215-227).
  - Package changes run before the app's own change (LV/laravel.go:1021-1026), and cookies.md "Excluding cookies from encryption" tells apps to call `m.Replace(...)`, which would drop the merge. So also:
    - export `func CookieNames(cfg *config.IridiumConfig) []string` for apps to include;
    - add a route middleware that warns once when the raw header carries `<prefix>session` but `r.Cookie` can't see it.

## 6. Throttling and passwords
- **Throttling:**
  - Under option A nothing needs disabling. `LoginUser` refuses, so Iridium's in-memory, per-process throttle (IR/config/login_throttle.go:35-44) never runs.
  - Laravel's `Attempt` doesn't throttle at all (guard.go:369-382). The app's login handler must call `rate.Check`, `Hit` and `Clear` (LV/rate/rate.go:186-205; authentication.md "Throttling login attempts"). Those counts live in the cache, so they are shared across servers (rate-limiting.md "Cache configuration") [source+docs].
  - Laravel pads the timing for unknown accounts (LV/hash/hash.go:180-192). It has nothing like Iridium's bcrypt concurrency cap or login timebox (cookie.go:45-52).
  - In own-session mode, keep Iridium's throttle and don't add Laravel's on top of the same attempt.
  - Keep any group-wide `Throttle` middleware off the mounts. It counts every request per user ID (LV/middleware/throttle.go:126-152), and htmx and SSE traffic would use up the allowance [inferred].
- **Password hashes [source]:**
  - Laravel writes `$2y$` hashes at `BCRYPT_ROUNDS` and wants to rehash anything else (LV/hash/hash.go:128-171).
  - Iridium writes `$2a$` hashes at cost 12, and rehashes any other cost when the user type is a `PasswordHashUpdater` (cookie.go:162-188).
  - Laravel signs the hash into each session (guard.go:542-550), so every rehash signs the user out on their other devices. If `BCRYPT_ROUNDS` isn't 12, the two would keep rehashing each other's hashes.
  - So the adapter has no `PasswordHashUpdater`, and admin forms hash passwords with `hash.Make(ctx, pw)` (hash.go:102).
  - Never change the signed-in user's own password inside Iridium. The session write is lost, so the user gets signed out (guard.go:434-467, plus the finding above).
- **Password reset:** reuse Laravel's `SendResetLink` and `ResetPassword` (LV/auth/passwords.go:47,141). In own-session mode a reset does not end Iridium sessions, because they aren't tied to the hash [inferred].
- **Confirm password:** Laravel for Go has no password confirmation (no match in auth/, middleware/ or docs/) [source].
  - The building blocks are `hash.Check` (hash.go:173-177) and `auth.CurrentPassword` (LV/auth/rule.go:9-40). `auth.CheckPassword` needs a `*web.Request` (guard.go:160).
  - The plugin can offer `ConfirmPassword[U]`: a password field in an action's modal, checked with `hash.Check` and rate-limited per user (**S**).
  - Remembering the confirmation for N minutes can't use Laravel's session, so it would need an Iridium cookie (**M**) [inferred].

## Where the changes land
| Change | Where | Effort | Risk |
|---|---|---|---|
| `UserResolver`, `LoginURL`, `LogoutURL`; CSRF rotation on identity change | Iridium core | M | Missing one of the places that read `<prefix>session` (cookie.go:195,242; context.go:71; session/session.go:29; require_authentication.go:65; refresh_session.go:53) |
| `ContextLookup`; `?return=` on the login page; optional `CanAccessErr` | Iridium core | S each | Open redirect: accept local paths only |
| `SignInWithLaravel`, the bounce and signed logout routes, `/static` mounted Bare | plugin | M | Apps without a `login` route; redirect loops |
| `User[U]`; `EncryptCookies` merge and self-check; authorization helpers; `ConfirmPassword` | plugin | S each | Numeric IDs only; the app's own `Replace`; one query per row |
| Laravel model driver with scopes | plugin | L | README Next #2 |
| An exported intended-URL setter; a package-safe way to add cookie exceptions; an exported lookup through the app's `Users`; a way for standard handlers to write the session | upstream Laravel (flag only) | n/a | n/a |
| `login`, logout and verification routes, throttled with `rate`; policies; `DriverFn` scopes; removing Iridium's login page | app | S | none |

## Open questions for the owner
1. Are UUID or ULID user keys in scope? Core would need string user IDs (L).
2. Should the admin panel accept Laravel's 400-day remember-me, or force a fresh sign-in after N hours?
3. Should the plugin ship Iridium-styled Laravel login and logout pages for apps that have no `login` route?
4. Should own-session mode stay a first-class option, or should shared sign-in be the only mode in the Web group?
5. Must a Laravel logout close open SSE streams? That needs a broker API to drop a user's streams.
6. Is it acceptable to rely on the raw `Cookie` header, with the `Except` list as a safeguard, until Laravel commits to that behaviour?
7. Should Iridium's `gate`/`policy` packages be retired, or reshaped to match Laravel's function-style abilities?

