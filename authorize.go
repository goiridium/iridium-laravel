package iridiumlaravel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"

	"go.laravel.com/auth"

	"github.com/goiridium/iridium/core"
	"github.com/goiridium/iridium/core/auth/user"
	"github.com/goiridium/iridium/core/context/ctxbase"
	"github.com/goiridium/iridium/core/context/ctxpanel"
	"github.com/goiridium/iridium/core/context/ctxtable"
)

// Allows reports whether the panels' user of ctx's request may do what a
// Laravel ability allows, as auth.Allows does: a guest is refused unless the
// ability is an auth.GuestAbility. It works under SignInWithLaravel and
// Users alike, since it asks Iridium for the user. A denial is false, and so
// are an ability's other errors and panics, which are logged.
//
//	if iridiumlaravel.Allows(ctx, policies.PublishPost(post)) { ... }
func Allows[U any, A ~func(context.Context, *U) error](ctx ctxbase.CustomContext, ability A) bool {
	return check(ctx, func() A { return ability })
}

// For is an Iridium callback (CanAccess, Can) that allows the requests an
// ability allows, for a callback whose context type is C:
//
//	table.HeaderActions(export.Can(iridiumlaravel.For[*ctxtable.Table[models.Post]](policies.ExportPosts())))
//
// Page is For on a page's context, the most common case.
func For[C ctxbase.CustomContext, U any, A ~func(context.Context, *U) error](ability A) func(C) bool {
	return func(ctx C) bool { return Allows(ctx, ability) }
}

// Page is the CanAccess of a page, a resource or a navigation group that
// allows the requests an ability allows, such as a policy's viewAny or
// create ability:
//
//	resource.CanAccess(iridiumlaravel.Page(policies.ViewAnyPost()))
func Page[U any, A ~func(context.Context, *U) error](ability A) func(*ctxpanel.PanelPage) bool {
	return For[*ctxpanel.PanelPage](ability)
}

// Record is the CanAccess of a record page, or the Can of a record page's
// header action, that allows the requests a policy's ability allows for the
// page's record:
//
//	edit.CanAccess(iridiumlaravel.Record(policies.UpdatePost))
//
// A page without its record is refused.
func Record[T core.Model, U any, A ~func(context.Context, *U) error](ability func(*T) A) func(*ctxpanel.PanelPageRecord[T]) bool {
	return func(ctx *ctxpanel.PanelPageRecord[T]) bool {
		model, ok := ctx.GetModel()
		return ok && check(ctx, func() A { return ability(model) })
	}
}

// Row is the Can of a table's row action, or of a grouped action's menu
// entry, that allows the requests a policy's ability allows for the row's
// record. The button is left off the rows it refuses, so the ability runs
// once for each row shown: an ability that queries the database costs a
// query a row.
//
//	RowAction("Delete").Can(iridiumlaravel.Row(policies.DeletePost))
func Row[T core.Model, U any, A ~func(context.Context, *U) error](ability func(*T) A) func(*ctxtable.TableRowAction[T]) bool {
	return func(ctx *ctxtable.TableRowAction[T]) bool {
		return ctx.Model != nil && check(ctx, func() A { return ability(ctx.Model) })
	}
}

// Bulk is the Can of a table's bulk action that allows a request only if it
// selects records and a policy's ability allows every one of them. The
// button shows whatever is selected, and the action refuses (403) a
// selection with a record the ability refuses.
//
//	BulkAction("Delete").Can(iridiumlaravel.Bulk(policies.DeletePost))
func Bulk[T core.Model, U any, A ~func(context.Context, *U) error](ability func(*T) A) func(*ctxtable.TableBulkAction[T]) bool {
	return func(ctx *ctxtable.TableBulkAction[T]) bool {
		if len(ctx.Models) == 0 {
			return false
		}
		for i := range ctx.Models {
			model := &ctx.Models[i]
			if !check(ctx, func() A { return ability(model) }) {
				return false
			}
		}
		return true
	}
}

// check runs the ability made by ability (a policy's function, which can
// panic too) for the panels' user of ctx's request.
func check[U any, A ~func(context.Context, *U) error](ctx ctxbase.CustomContext, ability func() A) (allowed bool) {
	r := ctx.GetRequest()
	defer func() {
		if p := recover(); p != nil {
			slog.ErrorContext(r.Context(), "iridium: a Laravel ability panicked, so the request is refused",
				"panic", p, "path", r.URL.Path)
			allowed = false
		}
	}()
	u, err := userOf[U](ctx)
	if err == nil {
		err = auth.AuthorizeFor(r.Context(), u, ability())
	}
	if err == nil {
		return true
	}
	if _, denied := errors.AsType[*auth.Denial](err); !denied {
		slog.ErrorContext(r.Context(), "iridium: a Laravel ability failed, so the request is refused",
			"error", err, "path", r.URL.Path)
	}
	return false
}

// laravelModel is Iridium's user wrapping a Laravel user: *User[U].
type laravelModel interface{ laravelModel() any }

func (u *User[U]) laravelModel() any { return u.Model }

// userOf is the Laravel user behind the panels' user of ctx's request: nil
// for a guest, and an error for a user of another type.
func userOf[U any](ctx ctxbase.CustomContext) (*U, error) {
	found, ok := ctx.User()
	if !ok || user.IsNil(found) {
		return nil, nil
	}
	// A user type whose pointer is Iridium's user is the user itself.
	if u, ok := any(found).(*U); ok {
		return u, nil
	}
	if u, ok := found.(laravelModel); ok {
		if model, ok := u.laravelModel().(*U); ok && model != nil {
			return model, nil
		}
	}
	return nil, fmt.Errorf("the panels' user is a %T, but the ability takes a *%s", found, reflect.TypeFor[U]())
}
