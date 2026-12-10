// Package laravelrules checks Iridium forms with Laravel for Go's validation.
//
// ValidateWith checks a whole submitted form with one of the app's own form
// structs, the one its Laravel handlers validate (r.Validate[StorePost]()), so
// the rules have one home:
//
//	Form(d).Validate(laravelrules.ValidateWith[models.Post, posts.StorePost]())
//
// Each of Laravel's messages lands on the Iridium field it names, a
// repeater row's on that row. Check puts Laravel's rules on one field, for
// feedback while the user types.
package laravelrules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"go.laravel.com/auth"
	"go.laravel.com/validation"
	"go.laravel.com/web"

	"github.com/goiridium/iridium/core/context/ctxform"
	"github.com/goiridium/iridium/core/form"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
)

// Option changes how ValidateWith fills and checks the form struct.
type Option interface{ option() }

type mapOption[M, F any] struct{ fn func(m *M, f *F) }
type prepareOption[M, F any] struct {
	fn func(ctx *ctxform.FormSubmit[M], f *F) error
}
type authorizeOption struct{}

func (mapOption[M, F]) option()     {}
func (prepareOption[M, F]) option() {}
func (authorizeOption) option()     {}

// Map fills the form struct from the submitted model where copying fields of
// the same Go name doesn't: it runs after the copy. A field Map fills under
// another name has its messages shown as the form's, since no Iridium field
// has that name.
func Map[M, F any](fn func(m *M, f *F)) Option { return mapOption[M, F]{fn} }

// Prepare sets what the form struct's rules need besides the submitted
// values, such as the record a Unique rule ignores:
//
//	laravelrules.Prepare(func(ctx *ctxform.FormSubmit[models.Post], f *posts.StorePost) error {
//		f.Post, _ = ctx.Record() // nil on a create form
//		return nil
//	})
//
// An error from it stops the submit.
func Prepare[M, F any](fn func(ctx *ctxform.FormSubmit[M], f *F) error) Option {
	return prepareOption[M, F]{fn}
}

// Authorize calls the form struct's Authorize(r *web.Request) error before
// its rules, as Laravel's handlers do; a denial stops the submit with its
// message. It is off by default: Authorize methods often read the route's
// parameters, which Iridium's routes don't carry.
func Authorize() Option { return authorizeOption{} }

// rulesForm is a form struct whose rules ValidateWith can run. Laravel calls
// a Rules(*web.Request) method only with its own, unexported, resolver.
type rulesForm interface{ Rules() validation.Rules }

// ValidateWith returns a form Validate hook that checks the submitted form
// with the app's form struct F:
//
//  1. the submitted model is copied into a new F, field by field of the same
//     Go name (nested structs and slices too), then through Map;
//  2. Prepare sets what the rules need besides the values;
//  3. Laravel's Validator runs F's Rules method, with every field present as
//     the submitted model has it;
//  4. each failing field's messages go to the Iridium field of the same Go
//     path: "items.1.name" to "Items[1].Name".
//
// F needs a Rules() validation.Rules method; ValidateWith panics otherwise,
// when the form is built. Its database rules (Unique, Exists) run on the
// request's database, in either of the plugin's route groups; only
// auth.CurrentPassword needs the Web group's session.
func ValidateWith[M, F any](opts ...Option) func(ctx *ctxform.FormSubmit[M]) error {
	if _, ok := any(new(F)).(rulesForm); !ok {
		panic(fmt.Sprintf("laravelrules: %s needs a Rules() validation.Rules method (on its pointer) for ValidateWith", reflect.TypeFor[F]()))
	}
	var c checker[M, F]
	for _, o := range opts {
		switch o := o.(type) {
		case mapOption[M, F]:
			c.mapFn = o.fn
		case prepareOption[M, F]:
			c.prepare = o.fn
		case authorizeOption:
			c.authorize = true
		default:
			panic(fmt.Sprintf("laravelrules: a %T is for another model or form than ValidateWith[%s, %s]", o, reflect.TypeFor[M](), reflect.TypeFor[F]()))
		}
	}
	return func(ctx *ctxform.FormSubmit[M]) error {
		m, err := ctx.FormModel()
		if err != nil {
			return err
		}
		reqCtx := context.Background()
		if r := ctx.GetRequest(); r != nil {
			reqCtx = r.Context()
		}
		return c.check(reqCtx, m, func(f *F) error {
			if c.prepare == nil {
				return nil
			}
			return c.prepare(ctx, f)
		}, ctx.Halt)
	}
}

// checker runs a form struct's rules over submitted models.
type checker[M, F any] struct {
	mapFn     func(m *M, f *F)
	prepare   func(ctx *ctxform.FormSubmit[M], f *F) error
	authorize bool
}

// check validates m with a new F. It returns form.FieldErrors when rules
// fail, and halt's error when Authorize denies.
func (c checker[M, F]) check(ctx context.Context, m *M, prepare func(f *F) error, halt func(msg string) error) error {
	var f F
	copyByName(reflect.ValueOf(&f).Elem(), reflect.ValueOf(m).Elem())
	if c.mapFn != nil {
		c.mapFn(m, &f)
	}
	if err := prepare(&f); err != nil {
		return err
	}
	if c.authorize {
		if err := authorize(ctx, &f); err != nil {
			var denial *auth.Denial
			if errors.As(err, &denial) {
				message := denial.Message
				if message == "" {
					message = "This action is unauthorized."
				}
				return halt(message)
			}
			return err
		}
	}
	data, err := inputData(&f)
	if err != nil {
		return err
	}
	errs, err := validation.Validator{}.Validate(ctx, validation.Input{Target: &f, Data: data})
	if err != nil {
		return err
	}
	if len(errs) == 0 {
		return nil
	}
	out := form.FieldErrors{}
	for key, messages := range errs.All() {
		path := goPath(reflect.TypeFor[F](), key)
		for _, message := range messages {
			out.Add(path, message)
		}
	}
	return out
}

// authorize calls f's Authorize method, if it has one.
func authorize(ctx context.Context, f any) error {
	a, ok := f.(interface{ Authorize(r *web.Request) error })
	if !ok {
		return nil
	}
	r, ok := iridiumlaravel.WebRequest(ctx)
	if !ok {
		return errors.New("laravelrules: Authorize needs the request Laravel served, which only the plugin's routes carry")
	}
	return a.Authorize(r)
}

// inputData is f as the input of a JSON request that sent every field: what
// Laravel's Validator reads presence from (rules read the values from f).
func inputData(f any) (map[string]any, error) {
	encoded, err := json.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("laravelrules: encoding the form: %w", err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(encoded)))
	decoder.UseNumber()
	var data map[string]any
	if err := decoder.Decode(&data); err != nil {
		return nil, fmt.Errorf("laravelrules: encoding the form: %w", err)
	}
	return data, nil
}
