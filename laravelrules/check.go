package laravelrules

import (
	"encoding"
	"fmt"
	"log/slog"
	"reflect"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/validation"

	"github.com/goiridium/iridium/core/context/ctxrules"
	"github.com/goiridium/iridium/core/rules"
)

// Check returns an Iridium rule that checks the field of model M at name
// ("Title", or "Items.Name" for a repeater row's) with Laravel's rules, on
// the value as M's field holds it: Max compares a number as a number, and
// Unique and Exists look up the field's column, its json tag.
//
//	FormInput("Title").Rules(laravelrules.Check[models.Post]("Title", rule.Max(255)))
//
// Rules that read other fields (Same, RequiredIf) or every row (Each, When)
// need a form struct: use ValidateWith. A database rule here queries each
// time the field is checked, while the user types too; ValidateWith's run on
// submit only. Check panics, when the form is built, if M has no field at
// name.
func Check[M any](name string, rs ...validation.Rule) *rules.Rule {
	t, column, ok := modelField(reflect.TypeFor[M](), name)
	if !ok {
		panic(fmt.Sprintf("laravelrules: Check: %s has no field %q", reflect.TypeFor[M](), name))
	}
	holderType := reflect.StructOf([]reflect.StructField{{Name: "V", Type: t, Tag: reflect.StructTag(`json:"` + column + `"`)}})
	label := name[strings.LastIndexByte(name, '.')+1:] // FieldLabel reads paths inside a row
	return &rules.Rule{ValidationCallback: func(ctx ctxrules.ICtxRule, value []string) error {
		v, present, err := typed(t, value)
		if err != nil {
			return nil // a value the field can't hold: Iridium refuses it itself
		}
		holder := reflect.New(holderType)
		data := map[string]any{}
		if present {
			holder.Elem().Field(0).Set(v)
			data[column] = strings.Join(value, ",")
		}
		shown := ""
		if labeler, ok := ctx.(ctxrules.IFieldLabeler); ok {
			shown, _ = labeler.FieldLabel(label)
		}
		errs, err := validation.Validator{}.Validate(ctxrules.Context(ctx), validation.Input{
			Target: holder.Interface(),
			Fields: []validation.FieldRules{fieldRules{ptr: holder.Elem().Field(0).Addr().Interface(), rules: rs, label: shown}},
			Data:   data,
		})
		if err != nil {
			slog.ErrorContext(ctxrules.Context(ctx), "laravelrules: checking a field", "field", name, "error", err)
			return rules.NewValidationError("This field couldn't be checked. Please try again.")
		}
		if messages := errs.Messages(column); len(messages) > 0 {
			return rules.NewValidationError(strings.Join(messages, " "))
		}
		return nil
	}}
}

// fieldRules is one field's rules, as rule.Field gives them, for a field
// Check builds at run time.
type fieldRules struct {
	ptr   any
	rules []validation.Rule
	label string
}

func (f fieldRules) FieldSpec() (any, []validation.Rule, string, string) {
	return f.ptr, f.rules, f.label, ""
}

// modelField finds the field of struct t at a dotted path of Go names, and
// returns its type and column (its JSON name).
func modelField(t reflect.Type, name string) (reflect.Type, string, bool) {
	var field reflect.StructField
	for _, segment := range strings.Split(name, ".") {
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return nil, "", false
		}
		var ok bool
		if field, ok = t.FieldByName(segment); !ok || !field.IsExported() {
			return nil, "", false
		}
		t = field.Type
	}
	return t, jsonName(field), true
}

var textUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()

// typed reads an Iridium field's submitted text as a value of type t. An
// empty submission is absent.
func typed(t reflect.Type, value []string) (reflect.Value, bool, error) {
	if len(value) == 0 || len(value) == 1 && value[0] == "" {
		return reflect.Value{}, false, nil
	}
	v, err := parse(t, value)
	return v, err == nil, err
}

func parse(t reflect.Type, value []string) (reflect.Value, error) {
	out := reflect.New(t).Elem()
	text := value[0]
	if t == reflect.TypeFor[time.Time]() {
		for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04", time.DateOnly} {
			if parsed, err := time.Parse(layout, text); err == nil {
				out.Set(reflect.ValueOf(parsed))
				return out, nil
			}
		}
		return out, fmt.Errorf("laravelrules: %q isn't a time", text)
	}
	if reflect.PointerTo(t).Implements(textUnmarshaler) {
		return out, out.Addr().Interface().(encoding.TextUnmarshaler).UnmarshalText([]byte(text))
	}
	switch t.Kind() {
	case reflect.Pointer:
		elem, err := parse(t.Elem(), value)
		if err != nil {
			return out, err
		}
		out.Set(elem.Addr())
	case reflect.String:
		out.SetString(text)
	case reflect.Bool:
		b, err := strconv.ParseBool(text)
		if text == "on" {
			b, err = true, nil
		}
		if err != nil {
			return out, err
		}
		out.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(text, 10, t.Bits())
		if err != nil {
			return out, err
		}
		out.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(text, 10, t.Bits())
		if err != nil {
			return out, err
		}
		out.SetUint(n)
	case reflect.Float32, reflect.Float64:
		n, err := strconv.ParseFloat(text, t.Bits())
		if err != nil {
			return out, err
		}
		out.SetFloat(n)
	case reflect.Slice:
		items := reflect.MakeSlice(t, 0, len(value))
		for _, item := range value {
			elem, err := parse(t.Elem(), []string{item})
			if err != nil {
				return out, err
			}
			items = reflect.Append(items, elem)
		}
		out.Set(items)
	default:
		return out, fmt.Errorf("laravelrules: can't read a %s from text", t)
	}
	return out, nil
}
