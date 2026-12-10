package laravelrules

import (
	"reflect"
	"strconv"
	"strings"
)

// goPath turns a Laravel error key, dotted JSON names ("items.1.name"), into
// the Go path Iridium names fields by ("Items[1].Name"), through t's json
// tags. A segment it can't follow is kept as it is.
func goPath(t reflect.Type, key string) string {
	var b strings.Builder
	for _, segment := range strings.Split(key, ".") {
		for t != nil && t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t != nil && (t.Kind() == reflect.Slice || t.Kind() == reflect.Array) {
			if _, err := strconv.Atoi(segment); err == nil {
				b.WriteString("[" + segment + "]")
				t = t.Elem()
				continue
			}
		}
		name := segment
		var next reflect.Type
		if t != nil && t.Kind() == reflect.Struct {
			if field, ok := fieldByJSONName(t, segment); ok {
				name, next = field.Name, field.Type
			}
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(name)
		t = next
	}
	return b.String()
}

// fieldByJSONName finds the field of struct t that JSON names name, looking
// into embedded structs as encoding/json does.
func fieldByJSONName(t reflect.Type, name string) (reflect.StructField, bool) {
	for i := range t.NumField() {
		field := t.Field(i)
		if !field.IsExported() && !field.Anonymous {
			continue
		}
		tagName, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if tagName == "-" {
			continue
		}
		if field.Anonymous && tagName == "" {
			embedded := field.Type
			if embedded.Kind() == reflect.Pointer {
				embedded = embedded.Elem()
			}
			if embedded.Kind() == reflect.Struct {
				if found, ok := fieldByJSONName(embedded, name); ok {
					return found, true
				}
			}
			continue
		}
		if tagName == "" {
			tagName = field.Name
		}
		if tagName == name {
			return field, true
		}
	}
	return reflect.StructField{}, false
}

// jsonName is the name JSON gives field: its json tag's, or its Go name.
func jsonName(field reflect.StructField) string {
	if tagName, _, _ := strings.Cut(field.Tag.Get("json"), ","); tagName != "" && tagName != "-" {
		return tagName
	}
	return field.Name
}
