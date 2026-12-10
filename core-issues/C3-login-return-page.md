# Auth: send a guest back to the page they asked for after signing in

## What happens

`RequireUserAccount` sends a guest to `<panel>/login` and forgets the page they asked for
(`network/middleware/require_authentication.go:58`). After signing in, the example login form sends everyone to
the panel's root (`core/page/example/login.go:68`). A user who follows a link to `/admin/orders/42/edit` lands on the
dashboard and has to find the order again. The same happens when a session expires mid-task: the user signs in and
loses their place.

## Proposal

`RequireUserAccount` adds the page to the login URL, and the login page has a way to read it back:

```go
// network/middleware: a guest asking for /admin/orders/42/edit goes to
// /admin/login?return=%2Fadmin%2Forders%2F42%2Fedit

// core/context/ctxbase

// ReturnPage is the page a login page sends the user back to once they have
// signed in: the ?return= that RequireUserAccount added, if it is a local path
// within the panel. A form posted from the login page carries the page's URL in
// HX-Current-Url, whose ?return= counts too.
func (a *Context) ReturnPage() (page string, ok bool)
```

The example login form uses it:

```go
if page, ok := ctx.ReturnPage(); ok {
	ctx.HardRedirectRaw(page)
	return nil
}
ctx.HardRedirect("/")
```

What `RequireUserAccount` records:

- for an htmx request, the page it was made from (`HX-Current-Url`, when it is on this host);
- for a GET or HEAD, the page asked for, path and query, from the request line (the panel strips its prefix from
  `r.URL`);
- for anything else, nothing: a POST's route may answer only POST, so the user returns to the panel's root.

The panel's root adds no `?return=`, so the common case keeps today's URL.

`ReturnPage` refuses anything that could leave the site or the panel: a scheme or host, `//` or `\` prefixes, user
info, an opaque URL, dot segments (plain or escaped), and a path outside the panel's prefix. So `?return=` is not an
open redirect.

## Options

- **A cookie holding the page.** It survives a login form that loses the query string, but it is state to clear and
  it can leak between tabs. The query string is visible, bookmarkable and per tab.
- **Leave it to each app's login page.** Every app would reimplement the same open-redirect checks; the checks
  belong next to the middleware that writes the parameter.

## Tests

- `network/middleware/login_return_test.go`: a guest's GET, an htmx request and a POST each go to the login page with
  the right `?return=`, or none.
- `core/context/ctxbase/return_page_test.go`: `ReturnPage` accepts pages in the panel and refuses other sites, `//`
  and `\` prefixes, dot segments plain and escaped, `javascript:` URLs, line breaks and paths outside the panel; it
  reads `HX-Current-Url` for a form posted from the login page, and ignores another site's.
- `core/page/example/login_return_test.go`: signing in on the example login page returns to the page asked for.

## Size and files

S: `network/middleware/require_authentication.go` (about 40 lines), `core/context/ctxbase/return_page.go` (new, about
50), `core/page/example/login.go` (4), and the three tests.
