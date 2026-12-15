// Package laravelrules checks Iridium forms with Laravel for Go's validation.
//
// For runs one of the app's own form structs, the one its Laravel handlers
// validate (r.Validate[StorePost]()), over an Iridium form, so the rules
// have one home. Each field it checks takes its Rule, which shows that
// field's messages under it, a repeater row's under that row's field; the
// form's BeforeAction takes Rest, which stops the submit with the messages
// no field showed, and runs the form struct's Authorize:
//
//	post := laravelrules.For[models.Post, posts.StorePost](laravelrules.Prepare(editing))
//	Form(d).Schema(
//		FormInput("Title").Rules(post.Rule()),
//		FormTextArea("Body").Rules(post.Rule()),
//	).BeforeAction(post.Rest)
//
// Check puts Laravel's rules on one field, without a form struct.
package laravelrules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"go.laravel.com/auth"
	"go.laravel.com/validation"
	"go.laravel.com/web"

	"github.com/goiridium/iridium/core/context/ctxform"
	"github.com/goiridium/iridium/core/context/ctxrules"
	"github.com/goiridium/iridium/core/rules"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
	"github.com/goiridium/iridium-laravel/internal/requestmemo"
)

// Option changes how For fills and checks the form struct.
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
// another name has no Iridium field to show its messages, so Rest shows
// them.
func Map[M, F any](fn func(m *M, f *F)) Option { return mapOption[M, F]{fn} }

// Prepare sets what the form struct's rules need besides the submitted
// values, such as the record a Unique rule ignores:
//
//	laravelrules.Prepare(func(ctx *ctxform.FormSubmit[models.Post], f *posts.StorePost) error {
//		f.Post, _ = ctx.Record() // nil on a create form
//		return nil
//	})
//
// An error from it fails the check.
func Prepare[M, F any](fn func(ctx *ctxform.FormSubmit[M], f *F) error) Option {
	return prepareOption[M, F]{fn}
}

// Authorize has Rest call the form struct's Authorize(r *web.Request) error,
// as Laravel's handlers do; a denial stops the submit with its message. It
// is off by default: Authorize methods often read the route's parameters,
// which Iridium's routes don't carry.
func Authorize() Option { return authorizeOption{} }

// rulesForm is a form struct whose rules For can run. Laravel calls a
// Rules(*web.Request) method only with its own, unexported, resolver.
type rulesForm interface{ Rules() validation.Rules }

// Form is the app's form struct F checking Iridium forms of model M. Make
// one with For.
type Form[M, F any] struct {
	mapFn     func(m *M, f *F)
	prepare   func(ctx *ctxform.FormSubmit[M], f *F) error
	authorize bool
}

// For returns the checks of the app's form struct F over a form of model M:
//
//  1. the submitted values are read into a new M by their Go paths
//     ("Title", "Items[1].Name"), and copied into a new F, field by field of
//     the same Go name (nested structs and slices too), then through Map;
//  2. Prepare sets what the rules need besides the values;
//  3. Laravel's Validator runs F's Rules method, with every field present as
//     the submitted values have it;
//  4. each failing field's messages go to the Iridium field of the same Go
//     path ("items.1.name" to "Items[1].Name"), through its Rule.
//
// A request runs the rules once for each submission, however many fields
// take the Rule. F needs a Rules() validation.Rules method; For panics
// otherwise. Its database rules (Unique, Exists) run on the request's
// database, in either of the plugin's route groups; only
// auth.CurrentPassword needs the Web group's session.
func For[M, F any](opts ...Option) *Form[M, F] {
	if _, ok := any(new(F)).(rulesForm); !ok {
		panic(fmt.Sprintf("laravelrules: %s needs a Rules() validation.Rules method (on its pointer) for For", reflect.TypeFor[F]()))
	}
	v := &Form[M, F]{}
	for _, o := range opts {
		switch o := o.(type) {
		case mapOption[M, F]:
			v.mapFn = o.fn
		case prepareOption[M, F]:
			v.prepare = o.fn
		case authorizeOption:
			v.authorize = true
		default:
			panic(fmt.Sprintf("laravelrules: a %T is for another model or form than For[%s, %s]", o, reflect.TypeFor[M](), reflect.TypeFor[F]()))
		}
	}
	return v
}

// Rule is the Iridium rule that shows, under the field that takes it, the
// form struct's messages for that field. Iridium checks a field on submit
// and while the user types; each check runs the form struct's rules over
// the whole submission, database rules included, once for the request.
func (v *Form[M, F]) Rule() *rules.Rule {
	return &rules.Rule{ValidationCallback: func(ctx ctxrules.ICtxRule, _ []string) error {
		field, ok := ctx.(*ctxform.Field[M])
		if !ok {
			return fmt.Errorf("laravelrules: For[%s, %s]'s Rule is on a field of another form (%T)", reflect.TypeFor[M](), reflect.TypeFor[F](), ctx)
		}
		path := field.FieldPath()
		if path == "" {
			return nil
		}
		messages, err := v.messages(&field.FormSubmit)
		if err != nil {
			// A rule's error is shown under its field: log what failed.
			slog.ErrorContext(ctxrules.Context(ctx), "laravelrules: checking a form", "field", path, "error", err)
			return rules.NewValidationError("This field couldn't be checked. Please try again.")
		}
		if shown := messages[path]; len(shown) > 0 {
			return rules.NewValidationError(strings.Join(shown, " "))
		}
		return nil
	}}
}

// Rest is the form's BeforeAction, which runs once its fields are valid: it
// calls the form struct's Authorize (with the Authorize option), and stops
// the submit with the messages no field's Rule showed, such as those of a
// field the form lacks or one Map fills.
func (v *Form[M, F]) Rest(ctx *ctxform.FormSubmit[M]) error {
	if v.authorize {
		f, err := v.fill(ctx)
		if err != nil {
			return err
		}
		if err := authorize(requestContext(ctx), f); err != nil {
			if denial, ok := errors.AsType[*auth.Denial](err); ok {
				return ctx.Halt(cmpOr(denial.Message, "This action is unauthorized."))
			}
			return err
		}
	}
	messages, err := v.messages(ctx)
	if err != nil {
		return err
	}
	// The fields' own messages stopped the submit before BeforeAction, so
	// what is left is what no field shows.
	var rest []string
	for _, path := range slices.Sorted(maps.Keys(messages)) {
		rest = append(rest, messages[path]...)
	}
	if len(rest) == 0 {
		return nil
	}
	return ctx.Halt(strings.Join(rest, " "))
}

// memoKey names a run of a Form's rules over one submission in a request's
// memo.
type memoKey struct {
	form   any
	values string
}

// messages are the form struct's messages for ctx's submission, by the Go
// path of the field each is for, worked out once for the request.
func (v *Form[M, F]) messages(ctx *ctxform.FormSubmit[M]) (map[string][]string, error) {
	reqCtx := requestContext(ctx)
	key := memoKey{form: v, values: ctx.FormValues().Encode()}
	return requestmemo.Do(reqCtx, key, func() (map[string][]string, error) {
		f, err := v.fill(ctx)
		if err != nil {
			return nil, err
		}
		return check(reqCtx, f)
	})
}

// fill is a new F holding ctx's submission, through Map and Prepare.
func (v *Form[M, F]) fill(ctx *ctxform.FormSubmit[M]) (*F, error) {
	var m M
	readValues(reflect.ValueOf(&m).Elem(), ctx.FormValues())
	return v.fillFrom(&m, func(f *F) error {
		if v.prepare == nil {
			return nil
		}
		return v.prepare(ctx, f)
	})
}

// fillFrom is a new F holding m, through Map and prepare.
func (v *Form[M, F]) fillFrom(m *M, prepare func(f *F) error) (*F, error) {
	f := new(F)
	copyByName(reflect.ValueOf(f).Elem(), reflect.ValueOf(m).Elem())
	if v.mapFn != nil {
		v.mapFn(m, f)
	}
	if err := prepare(f); err != nil {
		return nil, err
	}
	return f, nil
}

// check runs f's rules, and returns its messages by Go path.
func check[F any](ctx context.Context, f *F) (map[string][]string, error) {
	data, err := inputData(f)
	if err != nil {
		return nil, err
	}
	errs, err := validation.Validator{}.Validate(ctx, validation.Input{Target: f, Data: data})
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for key, messages := range errs.All() {
		path := goPath(reflect.TypeFor[F](), key)
		out[path] = append(out[path], messages...)
	}
	return out, nil
}

// requestContext is the context of the request ctx serves.
func requestContext[M any](ctx *ctxform.FormSubmit[M]) context.Context {
	if r := ctx.GetRequest(); r != nil {
		return r.Context()
	}
	return context.Background()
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

func cmpOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// readValues sets the fields of m that a form's submitted values name by
// their Go paths ("Title", "Items[1].Name"), from their text as typed reads
// it. A value whose path m lacks, or whose text its field can't hold, is
// left out.
func readValues(m reflect.Value, values url.Values) {
	for path, value := range values {
		target, ok := walk(m, path)
		if !ok {
			continue
		}
		v, present, err := typed(target.Type(), value)
		if err != nil || !present {
			continue
		}
		target.Set(v)
	}
}

// maxRows bounds the slice index a submitted path may name.
const maxRows = 10_000

// walk returns the settable value at a Go path inside v, making the
// pointers and growing the slices on the way.
func walk(v reflect.Value, path string) (reflect.Value, bool) {
	for _, segment := range strings.Split(path, ".") {
		name, indexes, ok := splitSegment(segment)
		if !ok {
			return reflect.Value{}, false
		}
		v = deref(v)
		if v.Kind() != reflect.Struct {
			return reflect.Value{}, false
		}
		field, found := v.Type().FieldByName(name)
		if !found || !field.IsExported() {
			return reflect.Value{}, false
		}
		v = v.FieldByIndex(field.Index)
		for _, i := range indexes {
			v = deref(v)
			if v.Kind() != reflect.Slice {
				return reflect.Value{}, false
			}
			if v.Len() <= i {
				grown := reflect.MakeSlice(v.Type(), i+1, i+1)
				reflect.Copy(grown, v)
				v.Set(grown)
			}
			v = v.Index(i)
		}
	}
	return v, v.CanSet()
}

// deref follows v's pointers, making those that are nil.
func deref(v reflect.Value) reflect.Value {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		v = v.Elem()
	}
	return v
}

// splitSegment splits "Items[1]" into its name and indexes.
func splitSegment(segment string) (string, []int, bool) {
	name, rest, _ := strings.Cut(segment, "[")
	if name == "" {
		return "", nil, false
	}
	var indexes []int
	for rest != "" {
		digits, after, ok := strings.Cut(rest, "]")
		if !ok || digits == "" || len(digits) > 5 {
			return "", nil, false
		}
		i := 0
		for _, c := range digits {
			if c < '0' || c > '9' {
				return "", nil, false
			}
			i = i*10 + int(c-'0')
		}
		if i >= maxRows {
			return "", nil, false
		}
		indexes = append(indexes, i)
		if after == "" {
			break
		}
		if !strings.HasPrefix(after, "[") {
			return "", nil, false
		}
		rest = after[1:]
	}
	return name, indexes, true
}
