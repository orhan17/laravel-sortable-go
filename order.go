package sortable

import (
	"cmp"
	"context"
	"reflect"
	"slices"

	"go.laravel.com/db"
	"go.laravel.com/event"
	"go.laravel.com/model"
)

// Creating gives a new model the position after the last one in its group,
// unless [Sorter.SortWhenCreating] turned that off. Call it from the model's
// Creating hook, which model.Create runs in a transaction with the insert:
//
//	func (t *Task) Creating(ctx context.Context) error {
//		return Tasks.Creating(ctx, t)
//	}
//
// Like the Laravel package, it replaces a position the model already holds.
// The group stays locked until the insert commits, so models created at
// once get positions one after the other.
func (s *Sorter[M, N]) Creating(ctx context.Context, m *M) error {
	if !s.sortOnCreate {
		return nil
	}

	return s.SetHighestOrderNumber(ctx, m)
}

// SetHighestOrderNumber sets m's position, in memory, to the one after the
// highest position in its group. Inside a transaction, it locks the group
// until the transaction ends, so that no other model takes the position
// before m is saved.
func (s *Sorter[M, N]) SetHighestOrderNumber(ctx context.Context, m *M) error {
	if err := s.lock(ctx, m); err != nil {
		return err
	}
	highest, err := s.edge(ctx, m, false, true)
	if err != nil {
		return err
	}
	*s.field(m) = highest + 1

	return nil
}

// HighestOrderNumber returns the highest position in m's group, and 0 for
// an empty group.
func (s *Sorter[M, N]) HighestOrderNumber(ctx context.Context, m *M) (N, error) {
	return s.edge(ctx, m, false, false)
}

// LowestOrderNumber returns the lowest position in m's group, and 0 for an
// empty group.
func (s *Sorter[M, N]) LowestOrderNumber(ctx context.Context, m *M) (N, error) {
	return s.edge(ctx, m, true, false)
}

// Option changes how [Sorter.SetNewOrder] works.
type Option func(*options)

type options struct {
	start  int64
	column string
	scope  any
}

// StartAt makes the first model of the new order take position, instead of 1.
func StartAt(position int64) Option {
	return func(o *options) { o.start = position }
}

// ByColumn makes the list name models by column instead of by ID, like
// setNewOrderByCustomColumn in the Laravel package:
//
//	err := models.Tasks.SetNewOrder(r, uuids, sortable.ByColumn("uuid"))
func ByColumn(column string) Option {
	return func(o *options) { o.column = column }
}

// Where narrows the models that the new order may change to those that
// scope keeps, like the modifyQuery argument of the Laravel package's
// setNewOrder:
//
//	err := models.Tasks.SetNewOrder(r, ids, sortable.Where(func(q *model.Builder[models.Task]) *model.Builder[models.Task] {
//		return q.WhereEq("project_id", project.ID)
//	}))
func Where[M any](scope Scope[M]) Option {
	return func(o *options) { o.scope = scope }
}

// SetNewOrder gives the models that ids name the positions 1, 2, 3 and so on
// in the order of the list, like the Laravel package's setNewOrder:
//
//	err := models.Tasks.SetNewOrder(r, []int64{3, 1, 2})
//
// [StartAt] changes the first position, [ByColumn] the column that ids
// hold, and [Where] narrows the models that may change. IDs without a model
// are skipped, and models the list leaves out keep their positions.
//
// SetNewOrder locks the groups of the models in the list, writes the
// positions with one UPDATE statement, using CASE, per 5000 models, and
// dispatches [Sorted], all in one transaction. A list that names a model
// twice returns [*DuplicateKeyError] before anything is written.
func (s *Sorter[M, N]) SetNewOrder[K comparable](ctx context.Context, ids []K, opts ...Option) error {
	o := options{start: 1, column: s.key}
	for _, opt := range opts {
		opt(&o)
	}
	var scope Scope[M]
	if o.scope != nil {
		var ok bool
		if scope, ok = o.scope.(Scope[M]); !ok {
			return &ScopeTypeError{Want: reflect.TypeFor[Scope[M]](), Got: reflect.TypeOf(o.scope)}
		}
	}

	seen := make(map[K]bool, len(ids))
	changes := make([]change, len(ids))
	keys := make([]any, len(ids))
	for i, id := range ids {
		if seen[id] {
			return &DuplicateKeyError{Key: id}
		}
		seen[id] = true
		changes[i] = change{key: id, position: o.start + int64(i)}
		keys[i] = id
	}
	if len(ids) == 0 {
		return nil
	}

	return db.TransactionWithAttempts(ctx, attempts, func(ctx context.Context) error {
		if err := s.lockGroups(ctx, o.column, keys, scope); err != nil {
			return err
		}
		if err := s.write(ctx, o.column, changes, scope); err != nil {
			return err
		}

		return event.Dispatch(ctx, Sorted[M]{Keys: keys})
	})
}

// lockGroups locks the groups of the models whose column holds one of keys,
// in the order of their group keys, so that two transactions that lock the
// same groups can't wait for each other.
func (s *Sorter[M, N]) lockGroups(ctx context.Context, column string, keys []any, scope Scope[M]) error {
	type group struct {
		key   string
		model *M
	}
	var groups []group
	if s.group == nil {
		var zero M
		groups = append(groups, group{model: &zero})
	} else {
		seen := map[string]bool{}
		for chunk := range slices.Chunk(keys, chunkSize) {
			q := model.Query[M]().WhereIn(column, chunk)
			if scope != nil {
				q = q.Scope(scope)
			}
			models, err := q.Get(ctx)
			if err != nil {
				return err
			}
			for i := range models {
				key, err := s.groupKey(ctx, &models[i])
				if err != nil {
					return err
				}
				if !seen[key] {
					seen[key] = true
					groups = append(groups, group{key, &models[i]})
				}
			}
		}
		slices.SortFunc(groups, func(a, b group) int { return cmp.Compare(a.key, b.key) })
	}
	for _, g := range groups {
		if err := s.lock(ctx, g.model); err != nil {
			return err
		}
	}

	return nil
}
