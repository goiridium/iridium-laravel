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
//     driver.ErrNotFound. A nil has_one is left alone, and so is the nil
//     list of a record read without the relationship.
//   - belongs_to: the related row's edits are written while the record
//     still points at it. A changed key (a select) wins over a related row
//     still loaded on the record, and a row is never created.
//
// Rows are saved without their own relationships, one level, as a form's
// fields reach them, and each row's hooks and events run. Laravel has no
// reflection-based writes, which is why the driver needs R. Many-to-many
// relationships can't be registered yet.
//
// Saves panics when T has no such relationship, or when it doesn't hold R,
// since that's a mistake in the program.
func (d *Driver[T]) Saves[R any](relation string) *Driver[T] {
	r, ok := d.meta.relationByName[relation]
	if !ok {
		panic(fmt.Sprintf("laraveldriver: Saves: %s has no relationship %q", d.meta.typ.Name(), relation))
	}
	if r.related != reflect.TypeFor[R]() {
		panic(fmt.Sprintf("laraveldriver: Saves: %s.%s holds %s, not %s", d.meta.typ.Name(), r.field, r.related, reflect.TypeFor[R]()))
	}
	related := metaOf(r.related)
	if related.key == nil {
		panic(fmt.Sprintf("laraveldriver: Saves: %s has no ID column", r.related))
	}
	var sv *saver[T]
	switch r.kind {
	case "has_many", "has_one":
		sv = ownedRows[T, R](r, related)
	case "belongs_to":
		sv = parentRow[T, R](d.meta, r, related)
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
