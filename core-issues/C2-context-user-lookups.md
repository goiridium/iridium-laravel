# Auth: user lookups with the request's context

## What happens

`user.IUser`'s lookups take no context: `GetByID(id uint)` and `GetByIdentifier(identifier string)`
(`core/auth/user/user.go:9-10`). A user type whose storage is reached through the request's context can't implement
them properly. Examples:
- an ORM that finds its connection, tenant or transaction in the context, as Laravel for Go's `model` package does
  through `db.From(ctx)`;
- any lookup that should stop when the request is cancelled, or show up in the request's trace.

Such a type has to keep a second database handle of its own for these two methods.

All four calls have the request at hand:

| Lookup | Called from |
|---|---|
| `GetByID` | `user.SessionUser` (`core/auth/user/session.go:48`), itself called by `RequireUserAccount` (`network/middleware/require_authentication.go:86`), `ctx.User()` (`core/context/ctxbase/context.go:75`) and `SessionVars.User()` (`core/context/session/session.go:33`) |
| `GetByIdentifier` | `checkCredentials`, for `LoginUser` (`core/context/ctxbase/cookie.go:128`) |

## Proposal

An optional interface, checked on the registered user type:

```go
// core/auth/user

// ContextLookup is implemented by user types whose lookups need the request's
// context. When the registered type implements it, Iridium calls these
// instead of GetByID and GetByIdentifier.
type ContextLookup interface {
	GetByIDContext(ctx context.Context, id uint) (IUser, error)
	GetByIdentifierContext(ctx context.Context, identifier string) (IUser, error)
}

// SessionUserContext is SessionUser, looking the user up with ctx.
func SessionUserContext(ctx context.Context, values map[any]any, now time.Time) (IUser, error)
```

- `SessionUser(values, now)` stays, as `SessionUserContext(context.Background(), values, now)`.
- The three `SessionUser` callers pass `r.Context()`, and `checkCredentials` passes `c.Request.Context()`.
- `SessionUserContext` keeps every check `SessionUser` makes: the expiry, a non-zero ID, and the found user's ID
  matching.
- `IUser` keeps its two methods, so every existing user type compiles. A type that implements `ContextLookup` still
  has them, but core no longer calls them; they may simply return an error.

## Options

- **A. An optional interface (recommended).** It breaks nothing. Its one wart is the two context-free methods a
  context-only type must still carry.
- **B. Change `IUser`'s methods to take a context.** That is cleaner, but every app's user type changes, and it needs
  a MIGRATING.md entry. It would make sense later, folded into another breaking change to `IUser`.

## Tests

- A user type that implements `ContextLookup` receives the request's context, carrying a value a middleware set, on
  each of the four paths: `RequireUserAccount`, `ctx.User()`, `SessionVars.User()` and `LoginUser`.
- A type without it behaves as today.
- `SessionUser` and `SessionUserContext` agree on expired, anonymous and missing-user sessions.

## Size and files

S. The files are `core/auth/user/{user.go,session.go}`, the four call sites, and tests. It breaks nothing.

Context: the Laravel for Go plugin, goiridium/iridium-laravel. Its own-session mode and its demo look users up
through Laravel's `model` package, which needs the request's context. Until this lands, the demo captures the app's
context when the app builds. That serves one app per process, but a test binary builds an app per test client, so a
sign-in can look in another test's database. Shared sign-in (C1) doesn't need this change, because its resolver
already gets the request.

## Built

On the local branch `claude/laravel-hooks`, uncommitted, as proposed, plus two helpers that use a type's context
lookups when it has them and its plain ones otherwise: `user.LookupByID(ctx, u, id)` and
`user.LookupByIdentifier(ctx, u, identifier)`.
