package iridiumlaravel

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"

	"go.laravel.com/auth"

	iauth "github.com/goiridium/iridium/bootstrap/auth"
	"github.com/goiridium/iridium/core"
	"github.com/goiridium/iridium/core/auth/user"
	"github.com/goiridium/iridium/core/context/ctxbase"
	"github.com/goiridium/iridium/core/context/ctxpanel"
	"github.com/goiridium/iridium/core/context/ctxtable"
)

// Allows is Iridium's answer for whether the panels' user of ctx's request
// may do what a Laravel ability allows, as auth.Allows decides: a guest is
// refused unless the ability is an auth.GuestAbility. It works under
// SignInWithLaravel and Users alike, since it asks Iridium for the user.
//
// A denial keeps its message and status: auth.Deny is answered with 403 and
// its message, auth.DenyAsNotFound with 404 (and leaves a page out of the
// navigation), auth.DenyWithStatus with its status. An ability's other
// errors, and its panics, are the error, with a denial: Iridium fails the
// request with it, and never allows it.
//
//	answer, err := iridiumlaravel.Allows(ctx, policies.PublishPost(post))
//	if err != nil {
//		return err
//	}
//	if answer.Allowed { ... }
func Allows[U any, A ~func(context.Context, *U) error](ctx ctxbase.CustomContext, ability A) (iauth.Response, error) {
	return check(ctx, func() A { return ability })
}

// For is an Iridium Authorize callback that allows the requests an ability
// allows, for a callback whose context type is C:
//
//	table.HeaderActions(export.Authorize(iridiumlaravel.For[*ctxtable.Table[models.Post]](policies.ExportPosts())))
//
// Page is For on a page's context, the most common case.
func For[C ctxbase.CustomContext, U any, A ~func(context.Context, *U) error](ability A) func(C) (iauth.Response, error) {
	return func(ctx C) (iauth.Response, error) { return Allows(ctx, ability) }
}

// Page is the Authorize of a page, a resource or a navigation group that
// allows the requests an ability allows, such as a policy's viewAny or
// create ability:
//
//	resource.Authorize(iridiumlaravel.Page(policies.ViewAnyPost()))
func Page[U any, A ~func(context.Context, *U) error](ability A) func(*ctxpanel.PanelPage) (iauth.Response, error) {
	return For[*ctxpanel.PanelPage](ability)
}

// Record is the Authorize of a record page, or of a record page's header
// action, that allows the requests a policy's ability allows for the page's
// record:
//
//	edit.Authorize(iridiumlaravel.Record(policies.UpdatePost))
//
// A page without its record is refused as not found.
func Record[T core.Model, U any, A ~func(context.Context, *U) error](ability func(*T) A) func(*ctxpanel.PanelPageRecord[T]) (iauth.Response, error) {
	return func(ctx *ctxpanel.PanelPageRecord[T]) (iauth.Response, error) {
		model, ok := ctx.GetModel()
		if !ok {
			return iauth.DenyAsNotFound(), nil
		}
		return check(ctx, func() A { return ability(model) })
	}
}

// Row is the Authorize of a table's row action, or of a grouped action's
// menu entry, that allows the requests a policy's ability allows for the
// row's record. The button is left off the rows it refuses, so the ability
// runs once for each row shown: an ability that queries the database costs
// a query a row.
//
//	RowAction("Delete").Authorize(iridiumlaravel.Row(policies.DeletePost))
func Row[T core.Model, U any, A ~func(context.Context, *U) error](ability func(*T) A) func(*ctxtable.TableRowAction[T]) (iauth.Response, error) {
	return func(ctx *ctxtable.TableRowAction[T]) (iauth.Response, error) {
		if ctx.Model == nil {
			return iauth.DenyAsNotFound(), nil
		}
		return check(ctx, func() A { return ability(ctx.Model) })
	}
}

// Bulk is the Authorize of a table's bulk action that allows a request only
// if it selects records and a policy's ability allows every one of them.
// The button shows whatever is selected, and the action refuses a selection
// with a record the ability refuses, with that record's denial.
//
//	BulkAction("Delete").Authorize(iridiumlaravel.Bulk(policies.DeletePost))
func Bulk[T core.Model, U any, A ~func(context.Context, *U) error](ability func(*T) A) func(*ctxtable.TableBulkAction[T]) (iauth.Response, error) {
	return func(ctx *ctxtable.TableBulkAction[T]) (iauth.Response, error) {
		if len(ctx.Models) == 0 {
			return iauth.Deny(""), nil
		}
		for i := range ctx.Models {
			model := &ctx.Models[i]
			if answer, err := check(ctx, func() A { return ability(model) }); err != nil || !answer.Allowed {
				return answer, err
			}
		}
		return iauth.Allow(), nil
	}
}

// check runs the ability made by ability (a policy's function, which can
// panic too) for the panels' user of ctx's request. An error, or a panic, is
// returned with a denial.
func check[U any, A ~func(context.Context, *U) error](ctx ctxbase.CustomContext, ability func() A) (answer iauth.Response, err error) {
	r := ctx.GetRequest()
	defer func() {
		if p := recover(); p != nil {
			answer, err = iauth.Deny(""), fmt.Errorf("iridium: a Laravel ability panicked: %v", p)
		}
	}()
	u, err := userOf[U](ctx)
	if err == nil {
		err = auth.AuthorizeFor(r.Context(), u, ability())
	}
	if err == nil {
		return iauth.Allow(), nil
	}
	if denial, ok := errors.AsType[*auth.Denial](err); ok {
		return denied(denial), nil
	}
	return iauth.Deny(""), fmt.Errorf("iridium: checking a Laravel ability: %w", err)
}

// denied is Iridium's denial for Laravel's: its message, and its status.
func denied(d *auth.Denial) iauth.Response {
	switch d.Status {
	case 0, http.StatusForbidden:
		return iauth.Deny(d.Message)
	case http.StatusNotFound:
		return iauth.DenyAsNotFound(d.Message)
	}
	return iauth.DenyWithStatus(d.Status, d.Message)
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
