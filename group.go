package sortable

import (
	"context"
	"reflect"

	"go.laravel.com/db"
	"go.laravel.com/event"
	"go.laravel.com/model"
)

// MoveToGroup moves m to the end of another sort group, such as a task to
// another project, and closes the gap that m leaves in its old group:
//
//	err := models.Tasks.MoveToGroup(r, &task, func(t *models.Task) {
//		t.ProjectID = project.ID
//	})
//
// change sets the fields of m that name its new group, on a copy of m; it
// may run more than once, so it should only set fields. MoveToGroup locks
// both groups, writes the columns that change changed and the new position
// with model.Update, which runs m's Updating hook and dispatches
// model.Updated, moves the models after m in its old group one position up,
// and dispatches [Sorted], all in one transaction. Then it sets m to the
// stored row. When change leaves m in its group, MoveToGroup only writes
// the changed columns.
//
// A plain model.Update or model.Save of the group columns doesn't take the
// locks or change positions: it leaves a gap in the old group and gives m
// a position that another model of the new group may hold.
func (s *Sorter[M, N]) MoveToGroup(ctx context.Context, m *M, change func(m *M)) error {
	var updated M
	err := db.TransactionWithAttempts(ctx, attempts, func(ctx context.Context) error {
		before, after := *m, *m
		change(&after)
		values := s.changed(&before, &after)
		groups, err := s.lock(ctx, &before, &after)
		if err != nil {
			return err
		}
		at, err := s.stored(ctx, &before)
		if err != nil {
			return err
		}
		// model.Update writes the columns that differ from the model in
		// memory, so it has to hold the stored position.
		updated = before
		*s.field(&updated) = N(at)
		if groups[0].text == groups[1].text {
			if len(values) == 0 {
				return nil
			}
			return model.Update(ctx, &updated, values)
		}

		highest, err := s.edge(ctx, &after, false, true)
		if err != nil {
			return err
		}
		if !fits[N](highest + 1) {
			return ErrOutOfRange
		}
		values[s.column] = N(highest + 1)
		list, err := s.entries(ctx, &before, func(q *model.Builder[M]) *model.Builder[M] {
			return q.WhereGe(s.column, at)
		})
		if err != nil {
			return err
		}
		if err := model.Update(ctx, &updated, values); err != nil {
			return err
		}

		key := keyOf(m)
		shared := false
		var shifted []any
		for _, e := range list {
			// Another model at m's old position leaves no gap to close.
			shared = shared || e.position == at && e.key != key
			if e.position > at {
				shifted = append(shifted, e.key)
			}
		}
		keys := []any{key}
		if !shared && len(shifted) > 0 {
			expr := db.Raw(db.From(ctx).Dialect().Quote(s.column) + " - 1")
			if _, err := s.query(&before).WhereGt(s.column, at).Update(ctx, s.values(ctx, expr)); err != nil {
				return err
			}
			keys = append(keys, shifted...)
		}

		return event.Dispatch(ctx, Sorted[M]{Keys: keys})
	})
	if err != nil {
		return err
	}
	*m = updated

	return nil
}

// changed returns the columns whose fields differ between before and after,
// with the values of after, except the key and the order column.
func (s *Sorter[M, N]) changed(before, after *M) db.Values {
	values := db.Values{}
	b, a := reflect.ValueOf(before).Elem(), reflect.ValueOf(after).Elem()
	for _, f := range db.Fields(b.Type()) {
		if f.Column == s.key || f.Column == s.column {
			continue
		}
		old, errOld := b.FieldByIndexErr(f.Index)
		updated, errNew := a.FieldByIndexErr(f.Index)
		if errOld != nil || errNew != nil {
			continue
		}
		if !reflect.DeepEqual(old.Interface(), updated.Interface()) {
			values[f.Column] = updated.Interface()
		}
	}

	return values
}
