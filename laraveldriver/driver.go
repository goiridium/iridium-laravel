// Package laraveldriver is an Iridium model driver that reads and writes
// models through Laravel for Go's ORM (go.laravel.com/model). Iridium's
// tables and forms then use the app's own database pool, its transactions
// (RefreshDatabase's included), and its models' hooks, events and scopes.
//
//	posts := laraveldriver.New[models.Post]().WithQuery(models.Published)
//
// A model is a Laravel model: a struct with an ID field, whose relationships
// are fields with a model tag (model:"belongs_to" on an *Author,
// model:"has_many" on a []Comment). Iridium names fields by their Go names
// ("CountryCode", "Author.Name"); the driver maps them to columns and
// relationships ("country_code", "author").
//
// The driver runs its queries on the database the context carries: on an
// Iridium request that is the app's, as Laravel scopes every request. Bind it
// to a connection with On for code that runs outside a request.
package laraveldriver

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/goiridium/iridium/core/driver"
	"go.laravel.com/db"
	"go.laravel.com/model"
)

// Driver is an Iridium driver for model T on Laravel's ORM. Its options
// configure it in place and return it, so they chain; set them before the
// driver serves requests.
type Driver[T any] struct {
	meta *meta

	mu sync.RWMutex
	// settings is copied at the start of each call, so an option set while a
	// query runs doesn't change it halfway.
	settings settings[T]
	// warned holds the relationships an edit named that the driver doesn't
	// save, each warned about once.
	warned sync.Map
}

// settings are a driver's options.
type settings[T any] struct {
	conn       *db.DB
	scopes     []func(context.Context, *model.Builder[T]) *model.Builder[T]
	filters    map[string]func(*model.Builder[T], driver.Filter) *model.Builder[T]
	searches   map[string]func(*model.Builder[T], driver.Search) *model.Builder[T]
	sorts      map[string]func(*model.Builder[T], driver.Sort) *model.Builder[T]
	savers     []*saver[T]
	afterSave  func(*T)
	fastDelete bool
}

// New returns a driver for model T. It panics when T isn't a Laravel model
// (a struct with an ID field and well-formed relationship tags), as
// Laravel's model.Query does, since that's a mistake in the program.
func New[T any]() *Driver[T] {
	// Laravel reads and checks T's schema, and panics with its own message.
	model.Query[T]()
	m := metaOf(reflect.TypeFor[T]())
	if m.key == nil {
		panic(fmt.Sprintf("laraveldriver: %s has no ID column", m.typ))
	}
	return &Driver[T]{meta: m}
}

// On binds the driver to conn, for code that runs outside a request, such as
// a test or a job. A context that carries a transaction on conn's database
// (Laravel's db.Transaction, a test's RefreshDatabase) still runs the
// driver's queries in that transaction.
func (d *Driver[T]) On(conn *db.DB) *Driver[T] {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settings.conn = conn
	return d
}

// WithQuery adds a scope that every read, update, upsert and delete of the
// driver runs within, such as a Laravel local scope:
//
//	func Published(q *model.Builder[Post]) *model.Builder[Post] {
//		return q.WhereNotNull("published_at")
//	}
//
//	laraveldriver.New[Post]().WithQuery(Published)
//
// Laravel wraps the scope's conditions in parentheses, so an OrWhere inside
// it can't widen the query. Create isn't scoped: a record is created as the
// form gives it.
func (d *Driver[T]) WithQuery(scope func(*model.Builder[T]) *model.Builder[T]) *Driver[T] {
	return d.WithQueryContext(func(_ context.Context, q *model.Builder[T]) *model.Builder[T] {
		return scope(q)
	})
}

// WithQueryContext adds a scope that reads the call's context, such as the
// signed-in user's team, so one driver serves every user:
//
//	laraveldriver.New[Order]().WithQueryContext(func(ctx context.Context, q *model.Builder[Order]) *model.Builder[Order] {
//		return q.WhereEq("team_id", teamOf(ctx))
//	})
func (d *Driver[T]) WithQueryContext(scope func(context.Context, *model.Builder[T]) *model.Builder[T]) *Driver[T] {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settings.scopes = append(d.settings.scopes[:len(d.settings.scopes):len(d.settings.scopes)], scope)
	return d
}

// WithFilter registers the query of the table filter called name, in place
// of the default, which matches a field equal to one of the values. Its
// conditions are wrapped in parentheses.
func (d *Driver[T]) WithFilter(name string, fn func(*model.Builder[T], driver.Filter) *model.Builder[T]) *Driver[T] {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settings.filters = with(d.settings.filters, name, fn)
	return d
}

// WithSearch registers how the table search matches the field called name,
// in place of the default, which matches the rows whose column contains the
// typed text, ignoring case. The search matches a row when any of its
// fields does, so a custom search of one field (through a relationship, say)
// works alongside the default search of the others.
func (d *Driver[T]) WithSearch(name string, fn func(*model.Builder[T], driver.Search) *model.Builder[T]) *Driver[T] {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settings.searches = with(d.settings.searches, name, fn)
	return d
}

// WithSort registers how the table sorts by the field called name, in place
// of the default, which orders by its column.
func (d *Driver[T]) WithSort(name string, fn func(*model.Builder[T], driver.Sort) *model.Builder[T]) *Driver[T] {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settings.sorts = with(d.settings.sorts, name, fn)
	return d
}

// WithAfterSave registers a function the driver calls with each record it
// created, updated or upserted, once the write is committed. Laravel's own
// events (model.Created, model.Updated) fire too, to the app's listeners.
func (d *Driver[T]) WithAfterSave(fn func(*T)) *Driver[T] {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settings.afterSave = fn
	return d
}

// WithFastDelete makes Delete remove the selected records with one DELETE
// statement. By default it deletes them one by one with model.Delete, so
// each record's Deleting hook and Deleted event run; this skips both.
func (d *Driver[T]) WithFastDelete() *Driver[T] {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settings.fastDelete = true
	return d
}

// with returns a copy of m with key set to value, so a settings copy taken
// before keeps the map it had.
func with[V any](m map[string]V, key string, value V) map[string]V {
	c := make(map[string]V, len(m)+1)
	for k, v := range m {
		c[k] = v
	}
	c[key] = value
	return c
}

// current returns a copy of the driver's settings.
func (d *Driver[T]) current() settings[T] {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.settings
}

// errNoDatabase is returned for a context with no database to run on.
var errNoDatabase = errors.New("laraveldriver: the context carries no Laravel application or database connection: pass a request's context, or bind the driver to a connection with On")

// bind returns the context the driver's queries run with, and the
// connection they run on. With On, ctx is bound to that connection, or to
// the transaction on it that ctx carries. Laravel's Builder.On would drop
// that transaction, so it isn't used.
func (d *Driver[T]) bind(ctx context.Context, s *settings[T]) (context.Context, *db.DB, error) {
	if ctx == nil {
		return nil, nil, errors.New("laraveldriver: context is nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if s.conn != nil {
		conn := s.conn.Within(ctx)
		return conn.Context(ctx), conn, nil
	}
	conn, err := connection(ctx)
	if err != nil {
		return nil, nil, err
	}
	return ctx, conn, nil
}

// connection returns the connection ctx's queries run on. Laravel's db.From
// panics for a context with none.
func connection(ctx context.Context) (conn *db.DB, err error) {
	defer func() {
		if recover() != nil {
			conn, err = nil, errNoDatabase
		}
	}()
	return db.From(ctx), nil
}

// recovered turns a panic in a driver method into its error. Laravel panics
// on a name it doesn't know (a column, a relationship), which the driver
// checks first; this is the safety net for what it doesn't. A runtime error
// is a bug, so it panics on.
func recovered(err *error, method string) {
	r := recover()
	if r == nil {
		return
	}
	if bug, ok := r.(runtime.Error); ok {
		panic(bug)
	}
	if e, ok := r.(error); ok {
		*err = fmt.Errorf("laraveldriver: %s: %w", method, e)
		return
	}
	*err = fmt.Errorf("laraveldriver: %s: %v", method, r)
}

// notFound reports whether err is Laravel's missing-row error.
func notFound(err error) bool {
	var missing *db.NotFoundError
	return errors.As(err, &missing)
}

// scoped starts a query on T within the driver's scopes.
func (d *Driver[T]) scoped(ctx context.Context, s *settings[T]) *model.Builder[T] {
	q := model.Query[T]()
	for _, scope := range s.scopes {
		q = q.Scope(func(b *model.Builder[T]) *model.Builder[T] { return scope(ctx, b) })
	}
	return q
}

// relations converts the relationship paths Iridium names (a form's
// "Customer", "Lines.Product") to Laravel's, leaving out the names that are
// not relationships (an embedded struct or a JSON field a form names like
// one) and repeats.
func (d *Driver[T]) relations(paths []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, path := range paths {
		if laravel, ok := d.meta.relationPath(path); ok && !seen[laravel] {
			seen[laravel] = true
			out = append(out, laravel)
		}
	}
	return out
}

// load has q load the relationships with these paths (Laravel's names), each
// within the scope it was registered with (see Saves).
func (s *settings[T]) load(ctx context.Context, q *model.Builder[T], paths []string) *model.Builder[T] {
	q = q.With(paths...)
	for _, sv := range s.savers {
		names := func(path string) bool { return path == sv.rel.name || strings.HasPrefix(path, sv.rel.name+".") }
		if sv.limit != nil && slices.ContainsFunc(paths, names) {
			q = sv.limit(ctx, q)
		}
	}
	return q
}

// Query returns a page of the records the query matches, within the
// driver's scopes, with the relationships its fields read loaded.
func (d *Driver[T]) Query(ctx context.Context, request driver.Query) (page *driver.Page[T], err error) {
	defer recovered(&err, "Query")
	s := d.current()
	ctx, conn, err := d.bind(ctx, &s)
	if err != nil {
		return nil, err
	}
	q := d.scoped(ctx, &s)
	if q, err = d.filter(q, &s, request.Filters); err != nil {
		return nil, err
	}
	if q, err = d.search(q, &s, conn.Dialect(), request.Search); err != nil {
		return nil, err
	}
	total, err := q.Count(ctx)
	if err != nil {
		return nil, err
	}
	if q, err = d.sort(q, &s, request.Sorts); err != nil {
		return nil, err
	}
	var loads []string
	seen := map[string]bool{}
	for _, field := range request.Fields {
		if path, ok := d.meta.fieldRelations(field.Name, field.Relationship); ok && !seen[path] {
			seen[path] = true
			loads = append(loads, path)
		}
	}
	models, err := s.load(ctx, q, loads).Offset(max(request.Offset, 0)).Limit(max(request.Limit, 1)).Get(ctx)
	if err != nil {
		return nil, err
	}
	return &driver.Page[T]{Models: models, Total: int64(total)}, nil
}

// filter applies the table's filters: a custom one by its name, unless the
// filter is Exact, otherwise the default, which matches a field equal to one
// of the values in the field's type (see driver.Filter). The default refuses a field it can't
// compare, with an error.
func (d *Driver[T]) filter(q *model.Builder[T], s *settings[T], filters []driver.Filter) (*model.Builder[T], error) {
	for _, filter := range filters {
		if len(filter.Values) == 0 {
			continue
		}
		if custom := s.filters[filter.Name]; custom != nil && !filter.Exact {
			q = q.Scope(func(b *model.Builder[T]) *model.Builder[T] { return custom(b, filter) })
			continue
		}
		c, err := d.meta.column(filter.Name, "filter")
		if err != nil {
			return nil, err
		}
		values, err := filterValues(c, filter.Name, filter.Values)
		if err != nil {
			return nil, err
		}
		if len(values) == 0 {
			// No value fits the field's type, so no row matches.
			q = q.WhereRaw("1 = 0")
			continue
		}
		q = q.WhereIn(c.Column, values)
	}
	return q, nil
}

// CheckFilter reports whether the driver can apply the filter called name:
// one registered with WithFilter, or a field the default filter compares.
func (d *Driver[T]) CheckFilter(name string) error {
	s := d.current()
	if s.filters[name] != nil {
		return nil
	}
	c, err := d.meta.column(name, "filter")
	if err != nil {
		return err
	}
	_, err = filterValues(c, name, nil)
	return err
}

// search matches the rows whose search fields contain the typed text,
// ignoring case, with no character of it read as a LIKE wildcard. A field
// with a custom search (WithSearch) matches as that says. A row matches
// when any field does.
func (d *Driver[T]) search(q *model.Builder[T], s *settings[T], dialect db.Dialect, search driver.Search) (*model.Builder[T], error) {
	if search.Value == "" || len(search.Fields) == 0 {
		return q, nil
	}
	type term struct {
		field  string
		custom func(*model.Builder[T], driver.Search) *model.Builder[T]
		column *column
	}
	terms := make([]term, 0, len(search.Fields))
	for _, field := range search.Fields {
		if custom := s.searches[field]; custom != nil {
			terms = append(terms, term{field: field, custom: custom})
			continue
		}
		c, err := d.meta.column(field, "search")
		if err != nil {
			return nil, err
		}
		terms = append(terms, term{field: field, column: c})
	}
	pattern := "%" + likeEscaper.Replace(search.Value) + "%"
	return q.WhereGroup(func(g *model.Builder[T]) *model.Builder[T] {
		for _, t := range terms {
			if t.custom != nil {
				one := driver.Search{Value: search.Value, Fields: []string{t.field}}
				g = g.OrWhereGroup(func(b *model.Builder[T]) *model.Builder[T] { return t.custom(b, one) })
				continue
			}
			g = g.OrWhereRaw(d.meta.likeSQL(dialect, t.column), pattern, likeEscape)
		}
		return g
	}), nil
}

// sort orders by the table's sorts, then by the key, so rows with equal
// values keep one order from page to page. The key follows the last sort's
// direction, as gormdriver's does.
func (d *Driver[T]) sort(q *model.Builder[T], s *settings[T], sorts []driver.Sort) (*model.Builder[T], error) {
	keySorted, descending := false, false
	for _, sort := range sorts {
		if !sort.Direction.Asc() && !sort.Direction.Desc() {
			continue
		}
		if custom := s.sorts[sort.Field]; custom != nil {
			q = q.Scope(func(b *model.Builder[T]) *model.Builder[T] { return custom(b, sort) })
		} else {
			c, err := d.meta.column(sort.Field, "sort")
			if err != nil {
				return nil, err
			}
			q = q.OrderByDirection(c.Column, direction(sort.Direction.Desc()))
			if c == d.meta.key {
				keySorted = true
			}
		}
		descending = sort.Direction.Desc()
	}
	if !keySorted {
		q = q.OrderByDirection(d.meta.key.Column, direction(descending))
	}
	return q, nil
}

func direction(descending bool) db.Direction {
	if descending {
		return db.Desc
	}
	return db.Asc
}

// FindByID returns the record with key id within the driver's scopes, with
// the relationships named loaded (Iridium's names, such as "Customer" or
// "Lines.Product"). A record that doesn't exist there, or an id the key's
// type can't hold, is driver.ErrNotFound.
func (d *Driver[T]) FindByID(ctx context.Context, id string, relations ...string) (found *T, err error) {
	defer recovered(&err, "FindByID")
	s := d.current()
	ctx, _, err = d.bind(ctx, &s)
	if err != nil {
		return nil, err
	}
	key, ok := d.meta.parseKey(id)
	if !ok {
		return nil, fmt.Errorf("item with ID %s %w", id, driver.ErrNotFound)
	}
	record, err := s.load(ctx, d.scoped(ctx, &s), d.relations(relations)).Where(d.meta.key.Column, "=", key).First(ctx)
	if notFound(err) {
		return nil, fmt.Errorf("item with ID %s %w: %w", id, driver.ErrNotFound, err)
	}
	if err != nil {
		return nil, err
	}
	return &record, nil
}

// FindByIDs returns the records among ids within the driver's scopes, each
// once, in the order of ids, with one query (see driver.IFindByIDs). An id
// with no record there, or one the key's type can't hold, is left out.
func (d *Driver[T]) FindByIDs(ctx context.Context, ids []string, relations ...string) (found []*T, err error) {
	defer recovered(&err, "FindByIDs")
	s := d.current()
	ctx, _, err = d.bind(ctx, &s)
	if err != nil {
		return nil, err
	}
	keys := make([]any, 0, len(ids))
	seen := make(map[any]bool, len(ids))
	for _, id := range ids {
		key, ok := d.meta.parseKey(id)
		if !ok || !hashable(key) || seen[key] {
			continue
		}
		seen[key] = true
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return []*T{}, nil
	}
	records, err := s.load(ctx, d.scoped(ctx, &s), d.relations(relations)).WhereIn(d.meta.key.Column, keys).Get(ctx)
	if err != nil {
		return nil, err
	}
	byKey := make(map[any]*T, len(records))
	for i := range records {
		if key, zero := d.meta.keyOf(reflect.ValueOf(&records[i])); !zero && hashable(key) {
			byKey[key] = &records[i]
		}
	}
	found = make([]*T, 0, len(records))
	for _, key := range keys {
		if record, ok := byKey[key]; ok {
			found = append(found, record)
			delete(byKey, key)
		}
	}
	return found, nil
}

// hashable reports whether v can be a map key.
func hashable(v any) bool {
	return v != nil && reflect.TypeOf(v).Comparable()
}

// LookupDriver is the driver FindByIDs looks records up for: d (see
// driver.IFindByIDs).
func (d *Driver[T]) LookupDriver() driver.IDriver[T] {
	return d
}

var (
	_ driver.IDriver[struct{ ID uint }]    = (*Driver[struct{ ID uint }])(nil)
	_ driver.IFindByIDs[struct{ ID uint }] = (*Driver[struct{ ID uint }])(nil)
	_ driver.IFilterChecker                = (*Driver[struct{ ID uint }])(nil)
)
