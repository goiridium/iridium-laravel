# Notifications: the inbox's store in the request's context

## What happens

The persisted notification inbox reaches its store through `PersistedStore[T]` (`core/notification/persisted.go:82`),
whose methods take no context. A store that keeps notifications in the app's database through the request's context,
as Laravel for Go's do (its queries find the database, and the test's transaction, in the context), can only use a
context captured at startup. That is wrong under test, where each test has its own database transaction, and it
loses the request's cancellation and tracing.

The panel's inbox routes and bell (`core/panel/persisted_notifications.go:56-115`, `core/panel/panel_resolvable.go:143`)
and persisted action requests (`core/notification/action_request.go:43`) all have the request at hand, but no way to
give it to the store. `Notification.Persist` (`persisted.go:297`) has no context either.

## Proposal

```go
// core/notification

// StoreBinder is a PersistedStore whose queries run in a context. The centre
// NewPersistedCentre makes binds it to each request's context before using it.
type StoreBinder[T PersistedModel] interface {
	WithContext(ctx context.Context) PersistedStore[T]
}

// ContextBinder is a PersistedCentre whose work runs in a context. Iridium
// binds each request's context, with Bind, before using the centre in that
// request.
type ContextBinder interface {
	WithContext(ctx context.Context) PersistedCentre
}

// Bind returns centre bound to ctx when centre is a ContextBinder, and centre
// as it is otherwise.
func Bind(centre PersistedCentre, ctx context.Context) PersistedCentre

// PersistContext is Persist in ctx, such as the request's or a job's.
func (n *Notification) PersistContext(ctx context.Context, recipients ...user.IUser) error
```

- The centre `NewPersistedCentre` makes is a `ContextBinder`; binding copies it with its store bound, so nothing is
  shared between requests.
- The inbox's list, count, read, read-all, delete and delete-all routes, the bell's unread count and persisted action
  requests bind the request's context.
- A store that isn't a `StoreBinder` is used as it is, so existing stores see no change. `Persist` is unchanged.

## Options

- **Add `ctx` to every `PersistedStore` method.** Clearer, but it breaks every store outside core.
- **Have the store read a context from a global.** That is what an app does today, and it can't tell two tests apart.

## Tests

`core/panel/persisted_notifications_context_test.go`, `TestTheInboxUsesTheRequestsContext`: with a store that counts
bound and unbound calls, the list, count, read, read-all, delete and delete-all routes and `PersistContext` each use
the store bound to their context, and nothing uses it unbound.

## Size and files

S: `core/notification/persisted.go` (about 50 lines), `core/notification/action_request.go` (1),
`core/panel/persisted_notifications.go` (about 20), `core/panel/panel_resolvable.go` (about 5), and a test.
