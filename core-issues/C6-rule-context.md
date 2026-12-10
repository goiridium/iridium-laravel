# Forms: a rule's request context

## What happens

A field rule gets an `ctxrules.ICtxRule` (`core/context/ctxrules/rules.go:5`): the form's other values and
formatting helpers, but not the request. A rule that needs the database, the signed-in user or the request's language
has no supported way to reach them. Every rule context the form engine builds does carry the request (its
`GetRequest() *http.Request`), so a rule can type-assert for it, but that is not part of any contract and could stop
working silently.

The Laravel for Go plugin's `laravelrules.Check` needs it: Laravel's `Unique` and `Exists` rules query the database the
request's context carries.

## Proposal

```go
// core/context/ctxrules

// RequestContexter is implemented by rule contexts that know the request a
// rule runs for. Every context the form engine hands a rule does.
type RequestContexter interface {
	GetRequest() *http.Request
}

// Context returns the context of the request a rule runs for, so that a rule
// can reach what the app keeps there: a database connection, the signed-in
// user, the request's language. It is context.Background() when ctx knows no
// request.
func Context(ctx ICtxRule) context.Context
```

A rule then writes:

```go
func(ctx ctxrules.ICtxRule, value []string) error {
	return checkUnique(ctxrules.Context(ctx), value)
}
```

## Options

- **Add `Context()` to `ICtxRule`.** Cleaner, but it breaks every implementation of the interface outside core, such
  as test doubles. The helper keeps the interface as it is.
- **Pass a `context.Context` to the rule function.** It changes every rule's signature.

## Tests

`core/context/ctxrules/rules_test.go`: `Context` returns the request's context for a rule context that has a request,
and `context.Background()` for one that doesn't.

## Size and files

S: `core/context/ctxrules/rules.go` (about 20 lines) and a test.
