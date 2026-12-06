package sortable

import (
	"context"
	"fmt"
	"reflect"
	"slices"

	"go.laravel.com/db"
	"go.laravel.com/event"
	"go.laravel.com/model"
)

// Creating gives a new model the position after the last one in its group,
// unless [SortWhenCreating] turned that off. Call it from the model's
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
	if s.manual {
		return nil
	}

	return s.SetHighestOrderNumber(ctx, m)
}

// SetHighestOrderNumber sets m's position, in memory, to the one after the
// highest position in its group. It locks the group until ctx's transaction
// ends, so the position is m's only when ctx is the transaction that
// inserts or saves m: outside a transaction, another request may take the
// position before m is saved. It returns [ErrOutOfRange] when the position
// doesn't fit m's field.
func (s *Sorter[M, N]) SetHighestOrderNumber(ctx context.Context, m *M) error {
	if _, err := s.lock(ctx, m); err != nil {
		return err
	}
	highest, err := s.edge(ctx, m, false, true)
	if err != nil {
		return err
	}
	if !fits[N](highest + 1) {
		return ErrOutOfRange
	}
	*s.field(m) = N(highest + 1)

	return nil
}

// HighestOrderNumber returns the highest position in m's group, and 0 for
// an empty group. Like the Laravel package's max(), it skips rows without
// a position.
func (s *Sorter[M, N]) HighestOrderNumber(ctx context.Context, m *M) (N, error) {
	highest, err := s.edge(ctx, m, false, false)

	return N(highest), err
}

// LowestOrderNumber returns the lowest position in m's group, and 0 for an
// empty group. Like the Laravel package's min(), it skips rows without a
// position.
func (s *Sorter[M, N]) LowestOrderNumber(ctx context.Context, m *M) (N, error) {
	lowest, err := s.edge(ctx, m, true, false)

	return N(lowest), err
}

// fits reports whether position fits an N.
func fits[N Integer](position int64) bool {
	return int64(N(position)) == position
}

// Option changes how [Sorter.SetNewOrder] works.
type Option func(*options)

type options struct {
	start  int64
	column string
}

// StartAt makes the first model of the new order take position, instead of 1.
func StartAt(position int64) Option {
	return func(o *options) { o.start = position }
}

// ByColumn makes the list name models by column instead of by ID, like
// setNewOrderByCustomColumn in the Laravel package:
//
//	err := models.Tasks.SetNewOrder(r, uuids, sortable.ByColumn("uuid"))
//
// A column that the model has no field for makes SetNewOrder return
// [ErrUnknownColumn].
func ByColumn(column string) Option {
	return func(o *options) { o.column = column }
}

// SetNewOrder gives the models that ids name the positions 1, 2, 3 and so on
// in the order of the list, like the Laravel package's setNewOrder:
//
//	err := models.Tasks.SetNewOrder(r, []int64{3, 1, 2})
//
// [StartAt] changes the first position, and [ByColumn] the column that ids
// hold. IDs without a model are skipped, and models the list leaves out
// keep their positions.
//
// SetNewOrder locks the groups of the models in the list, writes the
// positions with one UPDATE statement, using CASE, per 5000 models, and
// dispatches [Sorted], all in one transaction. A list that names a model
// twice returns [*DuplicateKeyError], and positions that don't fit the
// model's field return [ErrOutOfRange], before anything is written.
func (s *Sorter[M, N]) SetNewOrder[K comparable](ctx context.Context, ids []K, opts ...Option) error {
	return setNewOrder(ctx, s, ids, nil, opts)
}

// SetNewOrderWhere is [Sorter.SetNewOrder] for the models that scope keeps,
// like the modifyQuery argument of the Laravel package's setNewOrder:
//
//	err := models.Tasks.SetNewOrderWhere(r, ids, func(q *model.Builder[models.Task]) *model.Builder[models.Task] {
//		return q.WhereEq("project_id", project.ID)
//	})
func (s *Sorter[M, N]) SetNewOrderWhere[K comparable](ctx context.Context, ids []K, scope Scope[M], opts ...Option) error {
	return setNewOrder(ctx, s, ids, scope, opts)
}

func setNewOrder[M any, N Integer, K comparable](ctx context.Context, s *Sorter[M, N], ids []K, scope Scope[M], opts []Option) error {
	o := options{start: 1, column: s.key}
	for _, opt := range opts {
		opt(&o)
	}
	if _, ok := fieldIndex(reflect.TypeFor[M](), o.column); !ok {
		return fmt.Errorf("%w: %s has no column %q", ErrUnknownColumn, reflect.TypeFor[M](), o.column)
	}
	if len(ids) == 0 {
		return nil
	}
	if !fits[N](o.start) || !fits[N](o.start+int64(len(ids))-1) {
		return ErrOutOfRange
	}

	seen := make(map[K]bool, len(ids))
	changes := make([]change, len(ids))
	values := make([]any, len(ids))
	for i, id := range ids {
		if seen[id] {
			return &DuplicateKeyError{Key: id}
		}
		seen[id] = true
		changes[i] = change{key: id, position: o.start + int64(i)}
		values[i] = id
	}

	// Outside a transaction of the caller, the models are read before the
	// sorter's transaction begins: a plain read inside it would start its
	// snapshot before the lock, and MariaDB's snapshot isolation then
	// fails the locking reads after the lock with error 1020 for rows that
	// changed in between. Reading through db.Outside inside the
	// transaction instead would need a second connection while one is
	// held, which can wait for good when the pool is full.
	var found []M
	if s.group != nil && !db.InTransaction(ctx) {
		var err error
		if found, err = s.listed(ctx, o.column, values, scope, false); err != nil {
			return err
		}
	}

	return db.TransactionWithAttempts(ctx, attempts, func(ctx context.Context) error {
		keys, err := s.lockGroups(ctx, o.column, values, scope, found)
		if err != nil {
			return err
		}
		if len(keys) == 0 {
			return nil
		}
		if err := s.write(ctx, o.column, changes, scope); err != nil {
			return err
		}

		return event.Dispatch(ctx, Sorted[M]{Keys: keys})
	})
}

// lockGroups locks the groups of the models whose column holds one of
// values and that scope keeps, and returns the keys of those models. It
// reads the models before it locks their groups, or starts from found
// when the caller read them before the transaction, so it reads them
// again after, and locks the groups that they moved to in between too.
func (s *Sorter[M, N]) lockGroups(ctx context.Context, column string, values []any, scope Scope[M], found []M) ([]any, error) {
	var locked []groupID
	if s.group == nil {
		var zero M
		var err error
		if locked, err = s.lock(ctx, &zero); err != nil {
			return nil, err
		}
	}
	for {
		models := found
		found = nil
		if models == nil {
			var err error
			if models, err = s.listed(ctx, column, values, scope, locked != nil); err != nil {
				return nil, err
			}
		}

		var unlocked []*M
		seen := map[string]bool{}
		for _, g := range locked {
			seen[g.text] = true
		}
		for i := range models {
			if s.group == nil {
				break
			}
			id, err := s.groupOf(ctx, &models[i])
			if err != nil {
				return nil, err
			}
			if !seen[id.text] {
				seen[id.text] = true
				unlocked = append(unlocked, &models[i])
			}
		}
		if len(unlocked) == 0 {
			return model.Keys(models), nil
		}
		ids, err := s.lock(ctx, unlocked...)
		if err != nil {
			return nil, err
		}
		locked = append(locked, ids...)
	}
}

// listed reads the models whose column holds one of values and that scope
// keeps, ordered by key, and with lock locks their rows. Without a group,
// the read only needs the keys, and always locks.
func (s *Sorter[M, N]) listed(ctx context.Context, column string, values []any, scope Scope[M], lock bool) ([]M, error) {
	models := []M{}
	for chunk := range slices.Chunk(values, chunkSize) {
		q := model.Query[M]().WhereIn(column, chunk).OrderBy(s.key)
		if scope != nil {
			q = q.Scope(scope)
		}
		if s.group == nil {
			var rows []M
			if err := q.LockForUpdate().Select(s.key).GetInto(ctx, &rows); err != nil {
				return nil, err
			}
			models = append(models, rows...)
			continue
		}
		if lock {
			q = q.LockForUpdate()
		}
		rows, err := q.Get(ctx)
		if err != nil {
			return nil, err
		}
		models = append(models, rows...)
	}

	return models, nil
}
