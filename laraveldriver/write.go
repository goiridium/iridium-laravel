package laraveldriver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"

	"github.com/goiridium/iridium/core/driver"
	"go.laravel.com/db"
	"go.laravel.com/model"
)

// Create inserts each record with Laravel's model.Create, so the model's
// Creating hook runs and its Created event fires, and fills it with the row
// as stored (its ID, the database's defaults, the timestamps). The rows the
// record holds in relationships registered with Saves are created under it,
// and the records of a many-to-many one are linked to it. The writes share
// one transaction.
func (d *Driver[T]) Create(ctx context.Context, v ...*T) (created []*T, err error) {
	defer recovered(&err, "Create")
	s := d.current()
	ctx, _, err = d.bind(ctx, &s)
	if err != nil {
		return nil, err
	}
	err = db.Transaction(ctx, func(ctx context.Context) error {
		for _, item := range v {
			if item == nil {
				continue
			}
			if err := d.create(ctx, &s, item); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	d.afterSave(&s, v)
	return v, nil
}

// create inserts item and the rows of its owned relationships.
func (d *Driver[T]) create(ctx context.Context, s *settings[T], item *T) error {
	if err := model.Create(ctx, item); err != nil {
		return err
	}
	for _, sv := range s.savers {
		if sv.create == nil {
			continue
		}
		if err := sv.create(ctx, item); err != nil {
			return fmt.Errorf("create: relationship %s: %w", sv.rel.field, err)
		}
	}
	return nil
}

// Update saves each record over the one stored with its ID, within the
// driver's scopes: a record outside them is driver.ErrNotFound, and so is
// an edit that would move one out of them. It writes the columns that
// changed with Laravel's model.Update, so the Updating hook runs and the
// Updated event carries the changes, and stamps updated_at. Given a context
// from driver.WithRelations (an edit form names the relationships its fields
// read), it also saves the edits to those registered with Saves, and
// returns the records as stored, with the named relationships loaded. The
// writes share one transaction.
func (d *Driver[T]) Update(ctx context.Context, v ...*T) (updated []*T, err error) {
	defer recovered(&err, "Update")
	s := d.current()
	ctx, _, err = d.bind(ctx, &s)
	if err != nil {
		return nil, err
	}
	relations := driver.RelationsOf(ctx)
	owned, loads := d.owned(&s, relations), d.relations(relations)
	err = db.Transaction(ctx, func(ctx context.Context) error {
		for _, item := range v {
			if item == nil {
				continue
			}
			if err := d.update(ctx, &s, item, owned, loads, "update"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	d.afterSave(&s, v)
	return v, nil
}

// update writes item over its stored record and the owned relationships,
// then reloads item with the relationships loads names. op names the
// driver method, for errors.
func (d *Driver[T]) update(ctx context.Context, s *settings[T], item *T, owned []*saver[T], loads []string, op string) error {
	key, zero := d.meta.keyOf(reflect.ValueOf(item))
	if zero {
		return fmt.Errorf("%s: a %s without an ID is %w", op, d.meta.typ.Name(), driver.ErrNotFound)
	}
	stored, err := d.scoped(ctx, s).With(saverLoads(owned)...).LockForUpdate().Where(d.meta.key.Column, "=", key).First(ctx)
	if notFound(err) {
		return fmt.Errorf("%s: record with id %v %w in driver scope", op, key, driver.ErrNotFound)
	}
	if err != nil {
		return err
	}
	if err := model.Update(ctx, &stored, d.meta.values(reflect.ValueOf(item).Elem())); err != nil {
		return err
	}
	for _, sv := range owned {
		if err := sv.update(ctx, &stored, item); err != nil {
			return fmt.Errorf("%s: relationship %s: %w", op, sv.rel.field, err)
		}
	}
	reloaded, err := s.load(ctx, d.scoped(ctx, s), loads).Where(d.meta.key.Column, "=", key).First(ctx)
	if notFound(err) {
		// The edit moved the record out of the scopes, such as to another
		// team: the transaction rolls it back.
		return fmt.Errorf("%s: the edit moves record with id %v out of the driver's scope, so it is %w", op, key, driver.ErrNotFound)
	}
	if err != nil {
		return err
	}
	*item = reloaded
	return nil
}

// Upsert saves each record: one without an ID is created; one whose ID is a
// record within the driver's scopes updates it, as Update does; one whose ID
// is a record outside them is driver.ErrNotFound; and one whose ID is no
// record is created with that ID. Laravel's model.Upsert returns no IDs,
// runs no hooks and ignores scopes, so it isn't used. On PostgreSQL, a
// record created with an integer ID moves the key's sequence past it, so
// the next record created without one doesn't collide. The writes share one
// transaction.
func (d *Driver[T]) Upsert(ctx context.Context, v ...*T) (upserted []*T, err error) {
	defer recovered(&err, "Upsert")
	s := d.current()
	ctx, _, err = d.bind(ctx, &s)
	if err != nil {
		return nil, err
	}
	relations := driver.RelationsOf(ctx)
	owned, loads := d.owned(&s, relations), d.relations(relations)
	keyColumn := d.meta.key.Column
	err = db.Transaction(ctx, func(ctx context.Context) error {
		for _, item := range v {
			if item == nil {
				continue
			}
			key, zero := d.meta.keyOf(reflect.ValueOf(item))
			if zero {
				if err := d.create(ctx, &s, item); err != nil {
					return err
				}
				continue
			}
			inScope, err := d.scoped(ctx, &s).Where(keyColumn, "=", key).Exists(ctx)
			if err != nil {
				return err
			}
			if inScope {
				if err := d.update(ctx, &s, item, owned, loads, "upsert"); err != nil {
					return err
				}
				continue
			}
			elsewhere, err := model.Query[T]().Where(keyColumn, "=", key).Exists(ctx)
			if err != nil {
				return err
			}
			if elsewhere {
				return fmt.Errorf("upsert: record with id %v %w in driver scope", key, driver.ErrNotFound)
			}
			if err := d.create(ctx, &s, item); err != nil {
				return err
			}
			if err := d.advanceSequence(ctx, key); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	d.afterSave(&s, v)
	return v, nil
}

// advanceSequence moves the PostgreSQL sequence behind an integer key past
// key, which a record was just created with. It never moves the sequence
// back: nextval reads its position, and setval keeps the greater of the
// two. A key without a sequence is left alone.
func (d *Driver[T]) advanceSequence(ctx context.Context, key any) error {
	conn := db.From(ctx)
	if conn.Dialect() != db.Postgres {
		return nil
	}
	switch d.meta.key.typ.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
	default:
		return nil
	}
	_, err := conn.Exec(ctx,
		"select setval(serial.name::regclass, greatest(?, nextval(serial.name::regclass) - 1))"+
			" from (select pg_get_serial_sequence(?, ?) as name) as serial where serial.name is not null",
		key, d.meta.table, d.meta.key.Column)
	return err
}

// Delete deletes the records within the driver's scopes, one by one with
// Laravel's model.Delete, so each record's Deleting hook runs and its
// Deleted event fires (WithFastDelete deletes them with one statement
// instead). A record outside the scopes, or one already gone, is left out
// without an error. A record without an ID is an error, and nothing is
// deleted then, as is a call that names no record.
func (d *Driver[T]) Delete(ctx context.Context, v ...*T) (err error) {
	defer recovered(&err, "Delete")
	s := d.current()
	ctx, _, err = d.bind(ctx, &s)
	if err != nil {
		return err
	}
	keys := make([]any, 0, len(v))
	for _, item := range v {
		if item == nil {
			continue
		}
		key, zero := d.meta.keyOf(reflect.ValueOf(item))
		if zero {
			return fmt.Errorf("delete: a %s without an ID cannot be deleted", d.meta.typ.Name())
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return errors.New("delete: no records to delete")
	}
	if s.fastDelete {
		_, err := d.scoped(ctx, &s).WhereIn(d.meta.key.Column, keys).Delete(ctx)
		return err
	}
	return db.Transaction(ctx, func(ctx context.Context) error {
		records, err := d.scoped(ctx, &s).WhereIn(d.meta.key.Column, keys).LockForUpdate().Get(ctx)
		if err != nil {
			return err
		}
		for i := range records {
			if err := model.Delete(ctx, &records[i]); err != nil && !notFound(err) {
				return err
			}
		}
		return nil
	})
}

// afterSave calls the WithAfterSave function with each record written.
func (d *Driver[T]) afterSave(s *settings[T], v []*T) {
	if s.afterSave == nil {
		return
	}
	for _, item := range v {
		if item != nil {
			s.afterSave(item)
		}
	}
}

// owned returns the savers of the relationships that relations name at
// their first step ("Lines" for "Lines.Product"). A relationship named that
// the driver can't save, other than a belongs_to a form reads through, is
// warned about once: the form's edits to it are not saved.
func (d *Driver[T]) owned(s *settings[T], relations []string) []*saver[T] {
	named := map[string]bool{}
	for _, path := range relations {
		first, _, _ := strings.Cut(path, ".")
		first, _, _ = strings.Cut(first, "[")
		if r, ok := d.meta.relationByName[first]; ok {
			named[r.field] = true
		}
	}
	var owned []*saver[T]
	for _, sv := range s.savers {
		if named[sv.rel.field] {
			owned = append(owned, sv)
			delete(named, sv.rel.field)
		}
	}
	for field := range named {
		r := d.meta.relationByName[field]
		if r.kind == "belongs_to" || r.kind == "morph_to" {
			continue
		}
		if _, warned := d.warned.LoadOrStore(field, true); !warned {
			slog.Warn("laraveldriver: an edit names a relationship the driver doesn't save, so edits to it are not saved; register it with Saves",
				"model", d.meta.typ.Name(), "relationship", field, "kind", r.kind)
		}
	}
	return owned
}

// saverLoads returns the relationships the savers compare edits with.
func saverLoads[T any](savers []*saver[T]) []string {
	loads := make([]string, len(savers))
	for i, sv := range savers {
		loads[i] = sv.rel.name
	}
	return loads
}

// values returns the columns of model (a struct value) that an update
// writes: all but the key and the timestamps Laravel stamps itself.
func (m *meta) values(model reflect.Value) db.Values {
	values := make(db.Values, len(m.columns))
	for _, c := range m.columns {
		if c == m.key || c.timestamp {
			continue
		}
		values[c.Column] = c.Value(model).Interface()
	}
	return values
}
