package laraveldriver

import (
	"context"
	"fmt"
	"reflect"
	"slices"

	"github.com/goiridium/iridium/core/driver"
	"go.laravel.com/model"
)

// saver saves the edits to one relationship registered with Saves.
type saver[T any] struct {
	rel *relation
	// limit has q load only the related records its user sees; nil for a
	// relationship without a scope.
	limit func(ctx context.Context, q *model.Builder[T]) *model.Builder[T]
	// create writes the rows a new record holds, once the record is
	// created; nil for a relationship it creates nothing in.
	create func(ctx context.Context, item *T) error
	// update writes the edits item holds over stored, the record as the
	// database holds it with the relationship loaded.
	update func(ctx context.Context, stored, item *T) error
}

// Saves registers relation, a relationship of T to model R, as one the
// driver saves when a form edits it: Update saves it when the context
// names it (driver.WithRelations, as an edit form does), and Create creates
// the rows a new record holds in it. relation is the field's Go name
// ("Lines") or Laravel's name for it ("lines").
//
//   - has_many and has_one: a row without an ID is created under the record
//     (model.CreateRelated); a row of the record is updated (model.Update,
//     writing what changed); a stored row that is gone is deleted
//     (model.Delete). A row with the ID of a row not under the record is
//     driver.ErrNotFound. A nil has_one is left alone.
//   - belongs_to: the related row's edits are written while the record
//     still points at it. A changed key (a select) wins over a related row
//     still loaded on the record, and a row is never created.
//   - belongs_to_many, morph_to_many and morphed_by_many: the record is
//     linked to the records its list holds, by their IDs, and to no others.
//     Join rows are added and deleted to match; those that stay aren't
//     written, so they keep their own columns. The related records are
//     never created or edited: one without an ID is an error, and linking
//     one that doesn't exist, or that the relationship's own scope leaves
//     out, is driver.ErrNotFound. Linking fires no model event. R is the
//     related model, also when the list's type holds it with its join row.
//
// An empty list empties its relationship. The nil list of a record that was
// read without the relationship leaves it alone, which a T that embeds
// model.Model remembers; without the embed, a nil list is an empty one.
//
// Rows are saved without their own relationships, one level, as a form's
// fields reach them, and each row's hooks and events run. Laravel has no
// reflection-based writes, which is why the driver needs R.
//
// visible limits which records of a many-to-many a user sees, as
// WithQueryContext limits the driver's own records:
//
//	Saves[Tag]("Tags", func(ctx context.Context, q *model.Builder[Tag]) *model.Builder[Tag] {
//		return q.WhereEq("team_id", teamOf(ctx))
//	})
//
// The records the driver reads hold no others, so neither do their forms and
// tables. Linking another is driver.ErrNotFound, and the links to the others
// stay.
//
// Saves panics when T has no such relationship, when it doesn't hold R, or
// when visible is given for one that isn't a many-to-many, since that's a
// mistake in the program.
func (d *Driver[T]) Saves[R any](relation string, visible ...func(context.Context, *model.Builder[R]) *model.Builder[R]) *Driver[T] {
	r, ok := d.meta.relationByName[relation]
	if !ok {
		panic(fmt.Sprintf("laraveldriver: Saves: %s has no relationship %q", d.meta.typ.Name(), relation))
	}
	if held := r.model(); held != reflect.TypeFor[R]() {
		panic(fmt.Sprintf("laraveldriver: Saves: %s.%s holds %s, not %s", d.meta.typ.Name(), r.field, held, reflect.TypeFor[R]()))
	}
	related := metaOf(reflect.TypeFor[R]())
	if related.key == nil {
		panic(fmt.Sprintf("laraveldriver: Saves: %s has no ID column", related.typ))
	}
	if len(visible) > 0 && !r.manyToMany() {
		panic(fmt.Sprintf("laraveldriver: Saves: %s.%s is a %s relationship, and only a many-to-many takes a scope", d.meta.typ.Name(), r.field, r.kind))
	}
	var sv *saver[T]
	switch r.kind {
	case "has_many", "has_one":
		sv = ownedRows[T, R](r, related)
	case "belongs_to":
		sv = parentRow[T, R](d.meta, r, related)
	case "belongs_to_many", "morph_to_many", "morphed_by_many":
		sv = links[T](r, related, visible)
	default:
		panic(fmt.Sprintf("laraveldriver: Saves: %s.%s is a %s relationship, which the driver can't save yet", d.meta.typ.Name(), r.field, r.kind))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	savers := slices.DeleteFunc(slices.Clone(d.settings.savers), func(other *saver[T]) bool { return other.rel == r })
	d.settings.savers = append(savers, sv)
	return d
}

// ownedRows saves a has_many or has_one relationship.
func ownedRows[T, R any](r *relation, related *meta) *saver[T] {
	create := func(ctx context.Context, item *T) error {
		for _, row := range rowsOf[R](fieldOf(item, r.index)) {
			if err := model.CreateRelated(ctx, item, row, r.name); err != nil {
				return err
			}
		}
		return nil
	}
	update := func(ctx context.Context, stored, item *T) error {
		current := fieldOf(item, r.index)
		if current.Kind() == reflect.Pointer && current.IsNil() {
			// A form has no way to remove a has_one.
			return nil
		}
		if !holds(item, r) {
			return nil
		}
		previous := rowsOf[R](fieldOf(stored, r.index))
		byKey := make(map[any]*R, len(previous))
		for _, row := range previous {
			key, _ := related.keyOf(reflect.ValueOf(row))
			if !hashable(key) {
				return fmt.Errorf("the ID of %s can't be compared", related.typ)
			}
			byKey[key] = row
		}
		kept := make(map[any]bool, len(previous))
		for _, row := range rowsOf[R](current) {
			key, zero := related.keyOf(reflect.ValueOf(row))
			if zero {
				if err := model.CreateRelated(ctx, stored, row, r.name); err != nil {
					return err
				}
				continue
			}
			if !hashable(key) {
				return fmt.Errorf("the ID of %s can't be compared", related.typ)
			}
			before, ok := byKey[key]
			if !ok {
				return fmt.Errorf("row %v is %w under this record", key, driver.ErrNotFound)
			}
			kept[key] = true
			// The row's foreign key is the record's, so the update doesn't
			// move the row to another record.
			if err := model.Relate(stored, row, r.name); err != nil {
				return err
			}
			if err := model.Update(ctx, before, related.values(reflect.ValueOf(row).Elem())); err != nil {
				return err
			}
		}
		for _, row := range previous {
			key, _ := related.keyOf(reflect.ValueOf(row))
			if kept[key] {
				continue
			}
			if err := model.Delete(ctx, row); err != nil && !notFound(err) {
				return err
			}
		}
		return nil
	}
	return &saver[T]{rel: r, create: create, update: update}
}

// parentRow saves a belongs_to relationship: the edits to the row the
// record points at.
func parentRow[T, R any](parent *meta, r *relation, related *meta) *saver[T] {
	foreignKey := r.options["foreign_key"]
	if foreignKey == "" {
		foreignKey = r.name + "_id"
	}
	local, ok := parent.byName[foreignKey]
	if !ok {
		panic(fmt.Sprintf("laraveldriver: Saves: %s has no column %q for its relationship %s", parent.typ.Name(), foreignKey, r.field))
	}
	owner := related.key
	if name := r.options["owner_key"]; name != "" {
		if owner, ok = related.byName[name]; !ok {
			panic(fmt.Sprintf("laraveldriver: Saves: %s has no column %q for %s.%s", related.typ.Name(), name, parent.typ.Name(), r.field))
		}
	}
	keyOf := func(row *R) (string, bool) {
		v := owner.Value(reflect.ValueOf(row).Elem())
		if v.IsZero() {
			return "", false
		}
		return fmt.Sprint(v.Interface()), true
	}
	update := func(ctx context.Context, stored, item *T) error {
		current := fieldOf(item, r.index)
		if current.IsNil() {
			return nil
		}
		row := current.Interface().(*R)
		key, ok := keyOf(row)
		if !ok {
			return nil
		}
		if held := local.Value(reflect.ValueOf(item).Elem()); fmt.Sprint(held.Interface()) != key {
			// The record now points at another row (a select changed it).
			return nil
		}
		previous := fieldOf(stored, r.index)
		if previous.IsNil() {
			return nil
		}
		before := previous.Interface().(*R)
		if storedKey, ok := keyOf(before); !ok || storedKey != key {
			return nil
		}
		return model.Update(ctx, before, related.values(reflect.ValueOf(row).Elem()))
	}
	return &saver[T]{rel: r, update: update}
}

// links saves a many-to-many relationship: which records the record is
// linked to, of those that every scope in visible keeps.
func links[T, R any](r *relation, related *meta, visible []func(context.Context, *model.Builder[R]) *model.Builder[R]) *saver[T] {
	// row is the type the list holds: R, or one that holds R and its join row.
	row := metaOf(r.related)
	keysOf := func(item *T) ([]any, error) {
		list := fieldOf(item, r.index)
		keys, seen := make([]any, 0, list.Len()), make(map[any]bool, list.Len())
		for i := range list.Len() {
			key, zero := row.keyOf(list.Index(i).Addr())
			if zero {
				return nil, fmt.Errorf("a %s without an ID can't be linked", related.typ.Name())
			}
			if !hashable(key) {
				return nil, fmt.Errorf("the ID of %s can't be compared", related.typ)
			}
			if !seen[key] {
				seen[key] = true
				keys = append(keys, key)
			}
		}
		return keys, nil
	}
	// allIn refuses keys when one of them is not among found.
	allIn := func(found, keys []any) error {
		if missing := without(keys, found); len(missing) > 0 {
			return fmt.Errorf("%s with ID %v %w", related.typ.Name(), missing[0], driver.ErrNotFound)
		}
		return nil
	}
	// seen keeps the records that the user sees.
	seen := func(ctx context.Context, q *model.Builder[R]) *model.Builder[R] {
		for _, scope := range visible {
			q = q.Scope(func(b *model.Builder[R]) *model.Builder[R] { return scope(ctx, b) })
		}
		return q
	}
	// linkable returns the keys of the records with keys that exist and that
	// the user sees.
	linkable := func(ctx context.Context, keys []any) ([]any, error) {
		records, err := seen(ctx, model.Query[R]()).WhereIn(related.key.Column, keys).Get(ctx)
		if err != nil {
			return nil, err
		}
		found := make([]any, len(records))
		for i := range records {
			found[i], _ = related.keyOf(reflect.ValueOf(&records[i]))
		}
		return found, nil
	}
	// link adds the join rows between item and the records with keys, and
	// reads item's list back.
	link := func(ctx context.Context, item *T, keys []any) error {
		if len(keys) == 0 {
			return nil
		}
		// A join table without foreign keys takes the ID of no record.
		found, err := linkable(ctx, keys)
		if err != nil {
			return err
		}
		if err := allIn(found, keys); err != nil {
			return err
		}
		if err := model.AttachTo(ctx, item, r.name, keys...); err != nil {
			return err
		}
		if err := model.Load(ctx, item, r.name); err != nil {
			return err
		}
		// The relationship's own scope may leave a record out, by its join
		// row's columns too.
		linked, err := keysOf(item)
		if err != nil {
			return err
		}
		return allIn(linked, keys)
	}
	create := func(ctx context.Context, item *T) error {
		wanted, err := keysOf(item)
		if err != nil {
			return err
		}
		return link(ctx, item, wanted)
	}
	update := func(ctx context.Context, stored, item *T) error {
		if !holds(item, r) {
			return nil
		}
		wanted, err := keysOf(item)
		if err != nil {
			return err
		}
		linked, err := keysOf(stored)
		if err != nil {
			return err
		}
		removed := without(linked, wanted)
		if len(removed) > 0 && len(visible) > 0 {
			if removed, err = linkable(ctx, removed); err != nil {
				return err
			}
		}
		if len(removed) > 0 {
			if _, err := model.DetachFrom(ctx, stored, r.name, removed...); err != nil {
				return err
			}
		}
		return link(ctx, stored, without(wanted, linked))
	}
	sv := &saver[T]{rel: r, create: create, update: update}
	if len(visible) > 0 {
		sv.limit = func(ctx context.Context, q *model.Builder[T]) *model.Builder[T] {
			return q.WithWhere(r.name, func(b *model.Builder[R]) *model.Builder[R] { return seen(ctx, b) })
		}
	}
	return sv
}

// without returns the keys that are not among others.
func without(keys, others []any) []any {
	among := make(map[any]bool, len(others))
	for _, key := range others {
		among[key] = true
	}
	return slices.DeleteFunc(slices.Clone(keys), func(key any) bool { return among[key] })
}

// holds reports whether item says which rows its relationship r has: the
// field is set, or model.Model remembers that the record was read with none.
// A record read without the relationship doesn't say. A struct that doesn't
// embed model.Model can't tell, so its nil list is an empty one, as a form
// leaves a list the user emptied.
func holds[T any](item *T, r *relation) bool {
	if !fieldOf(item, r.index).IsNil() {
		return true
	}
	m, ok := any(item).(interface{ RelationLoaded(string) bool })
	return !ok || m.RelationLoaded(r.name)
}

// fieldOf returns the field of model at index.
func fieldOf[T any](model *T, index []int) reflect.Value {
	return reflect.ValueOf(model).Elem().FieldByIndex(index)
}

// rowsOf returns the rows a relationship field holds: a has_one's one row,
// or none for nil, and pointers to a has_many's rows, so writes to them
// reach the record.
func rowsOf[R any](v reflect.Value) []*R {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return nil
		}
		return []*R{v.Interface().(*R)}
	case reflect.Slice:
		rows := make([]*R, v.Len())
		for i := range rows {
			rows[i] = v.Index(i).Addr().Interface().(*R)
		}
		return rows
	}
	return nil
}
