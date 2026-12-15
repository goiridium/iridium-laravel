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
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/validation"
	"go.laravel.com/web"

	"github.com/goiridium/iridium/core/context/ctxform"
	"github.com/goiridium/iridium/core/context/ctxrules"
	"github.com/goiridium/iridium/core/form"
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
//     ("Title", "Items[1].Name"), each decoded by the Iridium field there
//     (ctxrules.Value), and copied into a new F, field by field of the same
//     Go name (nested structs and slices too), then through Map. A field of
//     M the form doesn't have (the record's ID, say) isn't read from the
//     form: it holds the value of the record the form edits, or zero on a
//     create form. Iridium can't yet tell such a field from one inside a
//     presentational layout (a section, a grid), so a field For checks must
//     not sit inside one (see fieldSource);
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
		messages, err := v.messages(&field.FormSubmit, func() (*M, error) {
			record, err := field.Record()
			if err != nil {
				return nil, fmt.Errorf("laravelrules: loading the record the form edits: %w", err)
			}
			return readModel(field.FormValues(), record, fieldSource(field))
		})
		if errors.Is(err, requestmemo.ErrRunning) {
			// Filling the form struct reads this field, which runs its
			// rules: the run that is reading it shows its messages.
			return nil
		}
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
	// The fields are valid by now, so the form's model holds the submission.
	return v.rest(ctx, ctx.FormModel)
}

// rest is Rest, with the submitted model from model.
func (v *Form[M, F]) rest(ctx *ctxform.FormSubmit[M], model func() (*M, error)) error {
	if v.authorize {
		m, err := model()
		if err != nil {
			return err
		}
		f, err := v.fill(ctx, m)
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
	messages, err := v.messages(ctx, model)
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
// path of the field each is for, worked out once for the request from the
// submitted model that model reads. While they are being worked out, a call
// for the same submission returns requestmemo.ErrRunning.
func (v *Form[M, F]) messages(ctx *ctxform.FormSubmit[M], model func() (*M, error)) (map[string][]string, error) {
	reqCtx := requestContext(ctx)
	key := memoKey{form: v, values: ctx.FormValues().Encode()}
	return requestmemo.Do(reqCtx, key, func() (map[string][]string, error) {
		m, err := model()
		if err != nil {
			return nil, err
		}
		f, err := v.fill(ctx, m)
		if err != nil {
			return nil, err
		}
		return check(reqCtx, f)
	})
}

// fill is a new F holding the submitted model m, through Map and Prepare.
func (v *Form[M, F]) fill(ctx *ctxform.FormSubmit[M], m *M) (*F, error) {
	return v.fillFrom(m, func(f *F) error {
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

// reader reads the value of the Iridium field at a Go path ("Items[1].Name")
// as a value of typ. It returns an error wrapping errNoField when the form
// has no field there.
type reader func(path string, typ reflect.Type) (any, error)

// source is where readModel reads the submitted values: read decodes one,
// and present reports whether the form has a field at a Go path (for an
// empty value, which isn't read), with an error only when it can't tell.
type source struct {
	read    reader
	present func(path string) (bool, error)
}

// errNoField is a reader's error for a Go path the form has no field at.
var errNoField = errors.New("the form has no field there")

// readModel is a new M holding values, the submitted values by Go path, each
// read by src, over a copy of record, the record the form edits (nil on a
// create form): a field the form lacks keeps the record's value, or stays
// zero without one.
func readModel[M any](values url.Values, record *M, src source) (*M, error) {
	m := new(M)
	if record != nil {
		reflect.ValueOf(m).Elem().Set(cloneValue(reflect.ValueOf(record).Elem(), map[visit]reflect.Value{}))
	}
	if err := readValues(reflect.ValueOf(m).Elem(), values, src); err != nil {
		return nil, err
	}
	return m, nil
}

// readValues sets the fields of m that values name by their Go paths
// ("Title", "Items[1].Name"), each read by src as its field's type, so
// Iridium's field decodes it (a time in the field's zone).
//
// Iridium's values hold more than the form's fields (the record's ID, say),
// so a path the form has no field at is left out: m keeps what it holds
// there, the record's value on an edit form. A field the form has replaces
// what m holds, from the field's top (the whole slice of a repeater's row,
// so a removed row goes): an empty value leaves it zero, as does a value the
// field refuses (its own rules show that). Also left out are a path m lacks
// and a field whose type Iridium can't decode (see readableType). Any other
// failure to read is an error.
func readValues(m reflect.Value, values url.Values, src source) error {
	replaced := map[string]bool{}
	replace := func(path string) {
		top := fieldTop(path)
		if replaced[top] {
			return
		}
		replaced[top] = true
		if target, ok := walk(m, top); ok {
			target.Set(reflect.Zero(target.Type()))
		}
	}
	for _, path := range slices.Sorted(maps.Keys(values)) {
		fieldType, ok := pathType(m.Type(), path)
		if !ok {
			continue
		}
		typ, ok := readableType(fieldType)
		if !ok {
			continue
		}
		if empty(values[path]) {
			present, err := src.present(path)
			if err != nil {
				return fmt.Errorf("laravelrules: reading %s: %w", path, err)
			}
			if present {
				replace(path)
			}
			continue
		}
		value, err := src.read(path, typ)
		if errors.Is(err, errNoField) {
			continue
		}
		if err != nil {
			if _, refused := errors.AsType[*form.FieldValidationError](err); refused {
				replace(path)
				continue
			}
			return fmt.Errorf("laravelrules: reading %s: %w", path, err)
		}
		converted, err := convert(reflect.ValueOf(value), fieldType)
		if err != nil {
			return fmt.Errorf("laravelrules: reading %s: %w", path, err)
		}
		replace(path)
		target, ok := walk(m, path)
		if ok && converted.IsValid() {
			target.Set(converted)
		}
	}
	return nil
}

// fieldTop is the part of a Go path a field of the form replaces: up to the
// first slice ("Items" of "Items[1].Name"), or all of it.
func fieldTop(path string) string {
	if i := strings.IndexByte(path, '['); i >= 0 {
		return path[:i]
	}
	return path
}

// pathType is the type of the field at a Go path inside struct type t, as
// walk would reach it.
func pathType(t reflect.Type, path string) (reflect.Type, bool) {
	for _, segment := range strings.Split(path, ".") {
		name, indexes, ok := splitSegment(segment)
		if !ok {
			return nil, false
		}
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return nil, false
		}
		field, found := t.FieldByName(name)
		if !found || !field.IsExported() {
			return nil, false
		}
		t = field.Type
		for range indexes {
			for t.Kind() == reflect.Pointer {
				t = t.Elem()
			}
			if t.Kind() != reflect.Slice {
				return nil, false
			}
			t = t.Elem()
		}
	}
	return t, true
}

// visit is a pointer cloneValue has copied: its type and address.
type visit struct {
	typ reflect.Type
	ptr uintptr
}

// cloneValue is a deep copy of v, so filling it leaves the record it copies
// alone: its pointers, slices and maps are new, through exported fields (an
// unexported one is copied as it is). A pointer seen before is copied once.
func cloneValue(v reflect.Value, seen map[visit]reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		key := visit{v.Type(), v.Pointer()}
		if out, ok := seen[key]; ok {
			return out
		}
		out := reflect.New(v.Type().Elem())
		seen[key] = out
		out.Elem().Set(cloneValue(v.Elem(), seen))
		return out
	case reflect.Slice:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := range v.Len() {
			out.Index(i).Set(cloneValue(v.Index(i), seen))
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		for iter := v.MapRange(); iter.Next(); {
			out.SetMapIndex(iter.Key(), cloneValue(iter.Value(), seen))
		}
		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := range v.Len() {
			out.Index(i).Set(cloneValue(v.Index(i), seen))
		}
		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				out.Field(i).Set(cloneValue(v.Field(i), seen))
			}
		}
		return out
	}
	return v
}

// empty reports whether a submitted value is empty: no text, or one empty
// text.
func empty(value []string) bool {
	return len(value) == 0 || len(value) == 1 && value[0] == ""
}

// rootward climbs from any field to the form's root: Iridium reads a path
// relative to the field asking, and a ".." at the root stays there.
var rootward = strings.Repeat("../", 32)

// fieldSource reads values through ctx, the context of the field whose rule
// runs, with Iridium's own decoding (ctxrules.Value). Iridium finds a field
// by its path in the form's tree, from the field asking, so a Go path
// becomes a path from the root ("Items[1].Name" is "Items/[1]/Name").
//
// Iridium's values hold paths the form has no field at (the record's ID,
// say), and Iridium can't list the form's fields, so a path it reports no
// field at counts as one the form lacks (errNoField): its "no field found"
// assertion, which panics in development and is logged in production, or
// the error it returns then, as for a repeater row that's gone. Any other
// error, or panic, fails the check.
//
// The tree has a node for each layout, and a presentational layout (a
// section, a grid) adds no Go path, so a field inside one can't be reached
// this way either: Iridium reports no field there, and the field counts as
// one the form lacks, holding the record's value (or zero). Until Iridium
// finds a field by its Go path, a field For checks must not sit inside a
// presentational layout.
func fieldSource(ctx ctxrules.ICtxRule) source {
	return source{
		read: func(path string, typ reflect.Type) (value any, err error) {
			defer recoverNoField(path, &err)
			value, err = ctxrules.Value(ctx, rootward+treePath(path), typ)
			if err != nil && reportsNoField(err.Error()) {
				return nil, fmt.Errorf("%w: %v", errNoField, err)
			}
			return value, err
		},
		present: func(path string) (bool, error) {
			err := func() (err error) {
				defer recoverNoField(path, &err)
				_, err = ctx.GetRawArr(rootward + treePath(path))
				return err
			}()
			if errors.Is(err, errNoField) || err != nil && reportsNoField(err.Error()) {
				return false, nil
			}
			return err == nil, err
		},
	}
}

// recoverNoField turns Iridium's development panic for a path with no field
// into errNoField in *err, and any other panic into an error.
func recoverNoField(path string, err *error) {
	v := recover()
	if v == nil {
		return
	}
	if reportsNoField(fmt.Sprint(v)) {
		*err = fmt.Errorf("%w (%v)", errNoField, v)
		return
	}
	*err = fmt.Errorf("Iridium failed reading %q: %v", path, v)
}

// reportsNoField reports whether Iridium's message says the form has no
// field at a path: its assertion ("Get: no field found at path"), the error
// a production build returns after it ("could not find field: ID"), or a
// repeater row that doesn't exist. Iridium has no error value for these.
func reportsNoField(message string) bool {
	return strings.Contains(message, "no field found at path") ||
		strings.Contains(message, "could not find field: ") ||
		strings.Contains(message, "the repeater row does not exist")
}

// treePath is a Go path as a path in Iridium's form tree: "Items[1].Name" is
// "Items/[1]/Name".
func treePath(goPath string) string {
	var segments []string
	for _, segment := range strings.Split(goPath, ".") {
		name, rows, _ := strings.Cut(segment, "[")
		segments = append(segments, name)
		if rows != "" {
			for _, row := range strings.Split(strings.TrimSuffix(rows, "]"), "][") {
				segments = append(segments, "["+row+"]")
			}
		}
	}
	return strings.Join(segments, "/")
}

var timeType = reflect.TypeFor[time.Time]()

// basicTypes are the types Iridium decodes a value as (types.Value), by
// kind.
var basicTypes = map[reflect.Kind]reflect.Type{
	reflect.Bool:    reflect.TypeFor[bool](),
	reflect.String:  reflect.TypeFor[string](),
	reflect.Int:     reflect.TypeFor[int](),
	reflect.Int8:    reflect.TypeFor[int8](),
	reflect.Int16:   reflect.TypeFor[int16](),
	reflect.Int32:   reflect.TypeFor[int32](),
	reflect.Int64:   reflect.TypeFor[int64](),
	reflect.Uint:    reflect.TypeFor[uint](),
	reflect.Uint8:   reflect.TypeFor[uint8](),
	reflect.Uint16:  reflect.TypeFor[uint16](),
	reflect.Uint32:  reflect.TypeFor[uint32](),
	reflect.Uint64:  reflect.TypeFor[uint64](),
	reflect.Float32: reflect.TypeFor[float32](),
	reflect.Float64: reflect.TypeFor[float64](),
}

// readableType is the type to have Iridium decode a field of type t as:
// one of types.Value's types, which convert turns into t. Iridium decodes
// no named type but time.Time (types.ParseType refuses `type Status
// string`), so a named type is read as its kind's type (string for Status),
// a type with an UnmarshalText method as its text, and a struct that
// converts to time.Time as a time. A pointer to one and a slice of either
// are read the same way. Any other type isn't readable.
func readableType(t reflect.Type) (reflect.Type, bool) {
	switch {
	case t == timeType:
		return t, true
	case reflect.PointerTo(t).Implements(textUnmarshaler):
		return basicTypes[reflect.String], true
	}
	switch t.Kind() {
	case reflect.Pointer:
		elem, ok := readableType(t.Elem())
		if !ok || elem.Kind() == reflect.Slice {
			return nil, false
		}
		return reflect.PointerTo(elem), true
	case reflect.Slice:
		elem, ok := readableType(t.Elem())
		if !ok || elem.Kind() == reflect.Slice {
			return nil, false
		}
		return reflect.SliceOf(elem), true
	case reflect.Struct:
		if t.ConvertibleTo(timeType) {
			return timeType, true
		}
		return nil, false
	}
	basic, ok := basicTypes[t.Kind()]
	return basic, ok
}

// convert turns v, a value Iridium decoded as readableType(t), into a t. An
// invalid v (Iridium read nothing) stays invalid.
func convert(v reflect.Value, t reflect.Type) (reflect.Value, error) {
	if !v.IsValid() || v.Type() == t {
		return v, nil
	}
	if t != timeType && reflect.PointerTo(t).Implements(textUnmarshaler) && v.Kind() == reflect.String {
		out := reflect.New(t)
		if err := out.Interface().(encoding.TextUnmarshaler).UnmarshalText([]byte(v.String())); err != nil {
			return reflect.Value{}, err
		}
		return out.Elem(), nil
	}
	switch t.Kind() {
	case reflect.Pointer:
		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				return reflect.Zero(t), nil
			}
			v = v.Elem()
		}
		elem, err := convert(v, t.Elem())
		if err != nil || !elem.IsValid() {
			return reflect.Value{}, err
		}
		out := reflect.New(t.Elem())
		out.Elem().Set(elem)
		return out, nil
	case reflect.Slice:
		if v.Kind() != reflect.Slice {
			break
		}
		out := reflect.MakeSlice(t, v.Len(), v.Len())
		for i := range v.Len() {
			elem, err := convert(v.Index(i), t.Elem())
			if err != nil {
				return reflect.Value{}, err
			}
			if elem.IsValid() {
				out.Index(i).Set(elem)
			}
		}
		return out, nil
	}
	if v.Kind() == t.Kind() || t.Kind() == reflect.Struct {
		if v.Type().ConvertibleTo(t) {
			return v.Convert(t), nil
		}
	}
	return reflect.Value{}, fmt.Errorf("Iridium read a %s, not a %s", v.Type(), t)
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
