package laraveldriver

import (
	"database/sql"
	sqldriver "database/sql/driver"
	"encoding"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.laravel.com/db"
)

// meta is what the driver knows about a model type: its table, key, columns
// and relationships. Laravel's own schema is internal to its model package,
// so the driver reads the same struct tags with the same exported helpers
// (db.Fields, db.ColumnName, db.TableName) and checks every name against
// them before it reaches a builder, which panics on a name it doesn't know.
type meta struct {
	typ   reflect.Type
	table string
	// key is the ID field, or nil for a type without one (a related type
	// only read through a relationship).
	key *column
	// columns are the model's columns in field order.
	columns []*column
	// byName finds a column by its Go path ("CountryCode", "Total.Amount")
	// or by its column name ("country_code").
	byName map[string]*column
	// relations are the relationship fields, which a model tag declares.
	relations []*relation
	// relationByName finds a relationship by its Go field name ("Lines") or
	// by Laravel's name for it ("lines").
	relationByName map[string]*relation
}

// column is one of a model's columns.
type column struct {
	db.Field
	// path is the field's Go path from the model, without the names of
	// embedded structs ("CountryCode", "Total.Amount").
	path string
	typ  reflect.Type
	// timestamp marks the created_at and updated_at fields Laravel stamps
	// itself.
	timestamp bool
}

// relation is a relationship field.
type relation struct {
	// name is Laravel's name for it: the field's name in snake case.
	name  string
	field string
	kind  string
	index []int
	// related is the type of the model the relationship reads, or for a
	// many-to-many, a type that may hold the model with its join row.
	related reflect.Type
	// options are the tag's options, such as foreign_key=author_id.
	options map[string]string
}

// manyToMany reports whether the relationship goes through a join table.
func (r *relation) manyToMany() bool {
	return r.kind == "belongs_to_many" || r.kind == "morph_to_many" || r.kind == "morphed_by_many"
}

// model returns the type of the model the relationship reads: related, or
// the model that related embeds beside its join row, its one other field.
func (r *relation) model() reflect.Type {
	if t := r.related; t.Kind() == reflect.Struct && t.NumField() == 2 {
		for i := range 2 {
			if t.Field(i).Tag.Get("model") == "join" {
				return t.Field(1 - i).Type
			}
		}
	}
	return r.related
}

var (
	timeType     = reflect.TypeFor[time.Time]()
	nullTimeType = reflect.TypeFor[sql.NullTime]()
	valuerType   = reflect.TypeFor[sqldriver.Valuer]()
	textType     = reflect.TypeFor[encoding.TextUnmarshaler]()
)

// metas holds each type's meta once it's read. A meta depends only on the
// Go type.
var metas sync.Map

// metaOf returns the meta of struct type t.
func metaOf(t reflect.Type) *meta {
	if m, ok := metas.Load(t); ok {
		return m.(*meta)
	}
	m, _ := metas.LoadOrStore(t, readMeta(t))
	return m.(*meta)
}

func readMeta(t reflect.Type) *meta {
	m := &meta{
		typ:            t,
		table:          db.TableName(t.Name()),
		byName:         map[string]*column{},
		relationByName: map[string]*relation{},
	}
	if named, ok := reflect.New(t).Interface().(interface{ TableName() string }); ok {
		m.table = named.TableName()
	}
	id, hasID := t.FieldByName("ID")
	for _, f := range db.Fields(t) {
		c := &column{Field: f, path: goPath(t, f.Index), typ: t.FieldByIndex(f.Index).Type}
		if (f.Column == "created_at" || f.Column == "updated_at") && (c.typ == timeType || c.typ == reflect.PointerTo(timeType)) {
			c.timestamp = true
		}
		if hasID && slices.Equal(f.Index, id.Index) {
			m.key = c
		}
		m.columns = append(m.columns, c)
		// The first field with a name wins, as Laravel's first column does.
		if _, taken := m.byName[c.path]; !taken {
			m.byName[c.path] = c
		}
		if _, taken := m.byName[f.Column]; !taken {
			m.byName[f.Column] = c
		}
	}
	for i := range t.NumField() {
		f := t.Field(i)
		tag, ok := f.Tag.Lookup("model")
		if !ok {
			continue
		}
		kind, options, _ := strings.Cut(tag, ",")
		if !relationKinds[kind] {
			// An aggregate (count, sum=posts.votes) or a join row.
			continue
		}
		r := &relation{name: db.ColumnName(f.Name), field: f.Name, kind: kind, index: f.Index, options: map[string]string{}}
		switch f.Type.Kind() {
		case reflect.Pointer, reflect.Slice:
			r.related = f.Type.Elem()
		default:
			r.related = f.Type
		}
		for option := range strings.SplitSeq(options, ",") {
			if key, value, ok := strings.Cut(option, "="); ok {
				r.options[key] = value
			}
		}
		m.relations = append(m.relations, r)
		m.relationByName[r.field] = r
		if _, taken := m.relationByName[r.name]; !taken {
			m.relationByName[r.name] = r
		}
	}
	return m
}

// relationKinds are the kinds of relationship a model tag declares.
var relationKinds = map[string]bool{
	"belongs_to": true, "has_one": true, "has_many": true, "belongs_to_many": true,
	"morph_to": true, "morph_one": true, "morph_many": true, "morph_to_many": true,
	"morphed_by_many": true, "has_one_through": true, "has_many_through": true,
}

// goPath names the field at index by its Go names from t, leaving out the
// embedded structs it is promoted through.
func goPath(t reflect.Type, index []int) string {
	var names []string
	for i := range index {
		f := t.FieldByIndex(index[:i+1])
		if !f.Anonymous {
			names = append(names, f.Name)
		}
	}
	return strings.Join(names, ".")
}

// column resolves the field a default filter, search or sort names: a Go
// path (CountryCode) or a column name (country_code). A path through a
// relationship is refused: the default query doesn't join relationships, so
// it needs a custom query. use is "filter", "search" or "sort", for the
// error.
func (m *meta) column(name, use string) (*column, error) {
	if c, ok := m.byName[name]; ok {
		return c, nil
	}
	custom := "With" + strings.ToUpper(use[:1]) + use[1:]
	if first, _, dotted := strings.Cut(name, "."); dotted {
		if r, ok := m.relationByName[first]; ok {
			return nil, fmt.Errorf("laraveldriver: %s field %q is on the relationship %q, which the default %s doesn't join; register a custom %s with %s", use, name, r.field, use, use, custom)
		}
	}
	return nil, fmt.Errorf("laraveldriver: %s has no field %q to %s by; register a custom %s with %s", m.typ.Name(), name, use, use, custom)
}

// relationPath converts a relationship path as Iridium names it, by Go
// field names ("Lines.Product"), to Laravel's ("lines.product"). It reports
// false when a step is not a relationship, such as an embedded struct or a
// JSON field a form names like one.
func (m *meta) relationPath(path string) (string, bool) {
	if path == "" {
		return "", false
	}
	current := m
	var names []string
	for step := range strings.SplitSeq(path, ".") {
		// A repeater's row ("Lines[0]") is a step through its relationship.
		step, _, _ = strings.Cut(step, "[")
		r, ok := current.relationByName[step]
		if !ok || r.related.Kind() != reflect.Struct {
			return "", false
		}
		names = append(names, r.name)
		current = metaOf(r.related)
	}
	return strings.Join(names, "."), true
}

// fieldRelations returns the relationship a table column reads through: the
// one it names, or the longest run of relationships its dotted path starts
// with ("Customer.Country" for "Customer.Country.Name"), in Laravel's names.
func (m *meta) fieldRelations(name, relationship string) (string, bool) {
	if relationship != "" {
		return m.relationPath(relationship)
	}
	steps := strings.Split(name, ".")
	for n := len(steps) - 1; n > 0; n-- {
		if path, ok := m.relationPath(strings.Join(steps[:n], ".")); ok {
			return path, true
		}
	}
	return "", false
}

// keyOf returns the key of model, a pointer to the model, and whether it is
// zero (the model has no record yet). A key promoted through a nil embedded
// pointer is zero.
func (m *meta) keyOf(model reflect.Value) (any, bool) {
	v, err := model.Elem().FieldByIndexErr(m.key.Index)
	if err != nil || v.IsZero() {
		return nil, true
	}
	return v.Interface(), false
}

// parseKey converts an ID from a URL or a form to the key's Go type. It
// reports false for text the type can't hold, such as letters for an
// integer key: no record has such a key. A type it can't parse into is left
// as text, for the database to compare.
func (m *meta) parseKey(text string) (any, bool) {
	t := m.key.typ
	v := reflect.New(t).Elem()
	switch t.Kind() {
	case reflect.String:
		v.SetString(text)
		return v.Interface(), true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(text, 10, t.Bits())
		if err != nil {
			return nil, false
		}
		v.SetInt(n)
		return v.Interface(), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(text, 10, t.Bits())
		if err != nil {
			return nil, false
		}
		v.SetUint(n)
		return v.Interface(), true
	}
	if reflect.PointerTo(t).Implements(textType) {
		if err := v.Addr().Interface().(encoding.TextUnmarshaler).UnmarshalText([]byte(text)); err != nil {
			return nil, false
		}
		return v.Interface(), true
	}
	return text, true
}

// filterValues converts a default filter's values to the Go type of the
// field, so the database compares like with like: a switch filter's "true"
// against a boolean column stored as 1, a number against a number. A value
// that doesn't fit the type is left out, as it can match no row. A time
// field is refused: its filter sends the date picker's text, which equality
// can't answer. A type with its own driver.Valuer, such as sql.NullString,
// is compared by the text it stores. This is gormdriver's rule.
func filterValues(c *column, name string, values []string) ([]any, error) {
	typ := c.typ
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.ConvertibleTo(timeType) || typ.ConvertibleTo(nullTimeType) {
		return nil, fmt.Errorf("laraveldriver: filter %q is on a time field, which the default filter can't compare; register a custom filter with WithFilter", name)
	}
	out := make([]any, 0, len(values))
	if typ.Implements(valuerType) || reflect.PointerTo(typ).Implements(valuerType) {
		for _, value := range values {
			out = append(out, value)
		}
		return out, nil
	}
	for _, value := range values {
		switch typ.Kind() {
		case reflect.Bool:
			if b, err := strconv.ParseBool(value); err == nil {
				out = append(out, b)
			}
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			if n, err := strconv.ParseInt(value, 10, typ.Bits()); err == nil {
				out = append(out, n)
			}
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			if n, err := strconv.ParseUint(value, 10, typ.Bits()); err == nil {
				out = append(out, n)
			}
		case reflect.Float32, reflect.Float64:
			if f, err := strconv.ParseFloat(value, typ.Bits()); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				out = append(out, f)
			}
		default:
			out = append(out, value)
		}
	}
	return out, nil
}

// holdsText reports whether a column's field is Go text, so its column needs
// no cast before a case-insensitive match.
func (c *column) holdsText() bool {
	typ := c.typ
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	return typ.Kind() == reflect.String
}

// likeEscape escapes the default search's LIKE pattern, as Laravel's search
// package does. It is bound as a parameter, so MySQL doesn't read it as an
// escape inside a string literal.
const likeEscape = `\`

var likeEscaper = strings.NewReplacer(likeEscape, likeEscape+likeEscape, "%", likeEscape+"%", "_", likeEscape+"_")

// likeSQL returns a condition that column matches a pattern, ignoring case,
// with the pattern and the escape character as its arguments. It follows
// Laravel's search package, and casts a column that doesn't hold text on
// PostgreSQL, whose ILIKE takes only text.
func (m *meta) likeSQL(dialect db.Dialect, c *column) string {
	quoted := dialect.Quote(m.table + "." + c.Column)
	switch dialect {
	case db.Postgres:
		if !c.holdsText() {
			quoted = "CAST(" + quoted + " AS TEXT)"
		}
		return quoted + " ILIKE ? ESCAPE ?"
	case db.MySQL, db.MariaDB:
		return "LOWER(" + quoted + ") LIKE LOWER(?) ESCAPE ?"
	}
	return quoted + " LIKE ? ESCAPE ?"
}
