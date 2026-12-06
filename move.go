package sortable

import (
	"context"
	"slices"

	"go.laravel.com/event"
	"go.laravel.com/model"
)

// MoveOrderUp swaps m's position with the model before it in its group,
// like the Laravel package's moveOrderUp: the model with the nearest lower
// position, and of several there, the one with the highest ID. The first
// model stays where it is, and so does a model that shares the lowest
// position with others.
func (s *Sorter[M, N]) MoveOrderUp(ctx context.Context, m *M) error {
	return s.neighbor(ctx, m, true)
}

// MoveOrderDown swaps m's position with the model after it in its group,
// like the Laravel package's moveOrderDown: the model with the nearest
// higher position, and of several there, the one with the lowest ID. The
// last model stays where it is, and so does a model that shares the highest
// position with others.
func (s *Sorter[M, N]) MoveOrderDown(ctx context.Context, m *M) error {
	return s.neighbor(ctx, m, false)
}

// neighbor swaps m's position with the nearest lower one, with up, or the
// nearest higher one.
func (s *Sorter[M, N]) neighbor(ctx context.Context, m *M, up bool) error {
	return s.transact(ctx, []*M{m}, func(ctx context.Context, at []int64) ([]change, bool, error) {
		q := s.query(m).WhereGt(s.column, at[0]).OrderBy(s.column).OrderBy(s.key)
		if up {
			q = s.query(m).WhereLt(s.column, at[0]).OrderByDesc(s.column).OrderByDesc(s.key)
		}
		list, err := s.read(ctx, q.Limit(1))
		if err != nil || len(list) == 0 {
			return nil, false, err
		}

		return []change{{keyOf(m), list[0].position}, {list[0].key, at[0]}}, false, nil
	})
}

// MoveToStart moves m to the first position in its group, and the models
// that were before it one position down.
func (s *Sorter[M, N]) MoveToStart(ctx context.Context, m *M) error {
	return s.transact(ctx, []*M{m}, func(ctx context.Context, at []int64) ([]change, bool, error) {
		list, err := s.entries(ctx, m, func(q *model.Builder[M]) *model.Builder[M] {
			return q.WhereLe(s.column, at[0])
		})
		if err != nil {
			return nil, false, err
		}

		return s.slide(ctx, m, list, indexOf(list, keyOf(m)), 0)
	})
}

// MoveToEnd moves m to the last position in its group, and the models that
// were after it one position up, like the Laravel package's moveToEnd.
func (s *Sorter[M, N]) MoveToEnd(ctx context.Context, m *M) error {
	return s.transact(ctx, []*M{m}, func(ctx context.Context, at []int64) ([]change, bool, error) {
		list, err := s.entries(ctx, m, func(q *model.Builder[M]) *model.Builder[M] {
			return q.WhereGe(s.column, at[0])
		})
		if err != nil {
			return nil, false, err
		}

		return s.slide(ctx, m, list, indexOf(list, keyOf(m)), len(list)-1)
	})
}

// MoveAfter moves m to the position right after other, which must be in
// the same group, and the models in between one position toward m's old
// place.
func (s *Sorter[M, N]) MoveAfter(ctx context.Context, m, other *M) error {
	return s.moveNextTo(ctx, m, other, 1)
}

// MoveBefore moves m to the position right before other, which must be in
// the same group, and the models in between one position toward m's old
// place.
func (s *Sorter[M, N]) MoveBefore(ctx context.Context, m, other *M) error {
	return s.moveNextTo(ctx, m, other, 0)
}

// moveNextTo moves m next to other: right after it with offset 1, and right
// before it with offset 0.
func (s *Sorter[M, N]) moveNextTo(ctx context.Context, m, other *M, offset int) error {
	return s.transact(ctx, []*M{m, other}, func(ctx context.Context, at []int64) ([]change, bool, error) {
		list, err := s.entries(ctx, m, func(q *model.Builder[M]) *model.Builder[M] {
			return q.WhereBetween(s.column, min(at[0], at[1]), max(at[0], at[1]))
		})
		if err != nil {
			return nil, false, err
		}
		from, to := indexOf(list, keyOf(m)), indexOf(list, keyOf(other))
		if from == to {
			return nil, false, nil
		}
		if to > from {
			to--
		}

		return s.slide(ctx, m, list, from, to+offset)
	})
}

// Swap swaps the positions of a and b, which must be in the same group, like
// the Laravel package's swapOrder and swapOrderWithModel.
func (s *Sorter[M, N]) Swap(ctx context.Context, a, b *M) error {
	return s.transact(ctx, []*M{a, b}, func(ctx context.Context, at []int64) ([]change, bool, error) {
		if at[0] == at[1] {
			return nil, false, nil
		}

		return []change{{keyOf(a), at[1]}, {keyOf(b), at[0]}}, false, nil
	})
}

// IsFirstInOrder reports whether m's position in memory is the lowest one
// stored in its group, like the Laravel package's isFirstInOrder.
func (s *Sorter[M, N]) IsFirstInOrder(ctx context.Context, m *M) (bool, error) {
	lowest, err := s.edge(ctx, m, true, false)

	return err == nil && int64(*s.field(m)) == lowest, err
}

// IsLastInOrder reports whether m's position in memory is the highest one
// stored in its group, like the Laravel package's isLastInOrder.
func (s *Sorter[M, N]) IsLastInOrder(ctx context.Context, m *M) (bool, error) {
	highest, err := s.edge(ctx, m, false, false)

	return err == nil && int64(*s.field(m)) == highest, err
}

// indexOf returns the index of the entry with key in list.
func indexOf(list []entry, key any) int {
	return slices.IndexFunc(list, func(e entry) bool { return e.key == key })
}

// slide moves m from index at of list, a run of its group in order, to index
// to. The positions that list holds are handed out again in the new order
// of the keys, so a move leaves no duplicate and no gap that wasn't there,
// and only the rows between at and to change. When those rows hold one
// position each, without a gap, one UPDATE statement shifts them, and
// slide returns the changes it wrote and true; otherwise it returns the
// changes to write.
func (s *Sorter[M, N]) slide(ctx context.Context, m *M, list []entry, at, to int) ([]change, bool, error) {
	if at == to {
		return nil, false, nil
	}
	lo, hi := min(at, to), max(at, to)
	keys := slices.Insert(slices.Delete(slices.Clone(list), at, at+1), to, list[at])
	changes := make([]change, 0, hi-lo+1)
	consecutive := (lo == 0 || list[lo-1].position != list[lo].position) &&
		(hi == len(list)-1 || list[hi+1].position != list[hi].position)
	for i := lo; i <= hi; i++ {
		if keys[i].position != list[i].position {
			changes = append(changes, change{keys[i].key, list[i].position})
		}
		consecutive = consecutive && (i == lo || list[i].position == list[i-1].position+1)
	}
	if !consecutive {
		return changes, false, nil
	}
	if err := s.shift(ctx, m, list[at].key, list[at].position, list[to].position); err != nil {
		return nil, false, err
	}

	return changes, true, nil
}

// transact runs move in a transaction, which it runs again when the
// database aborts it (see [TransactionWithAttempts]), after it checked that
// models are in one group, locked it and read their stored positions,
// which it passes to move. move returns the changes of
// positions, and whether it wrote them already; transact writes them if
// not, and dispatches [Sorted] for them. After the transaction commits,
// transact sets the positions of models in memory to the stored ones.
func (s *Sorter[M, N]) transact(ctx context.Context, models []*M, move func(ctx context.Context, at []int64) ([]change, bool, error)) error {
	var moved map[any]int64
	err := TransactionWithAttempts(ctx, attempts, func(ctx context.Context) error {
		moved = nil
		group, err := s.groupOf(ctx, models[0])
		if err != nil {
			return err
		}
		for _, other := range models[1:] {
			id, err := s.groupOf(ctx, other)
			if err != nil {
				return err
			}
			if id.text != group.text {
				return ErrDifferentGroups
			}
		}
		if _, err := s.lock(ctx, models[0]); err != nil {
			return err
		}
		at := make([]int64, len(models))
		moved = make(map[any]int64, len(models))
		for i, m := range models {
			if at[i], err = s.stored(ctx, m); err != nil {
				return err
			}
			moved[keyOf(m)] = at[i]
		}
		changes, written, err := move(ctx, at)
		if err != nil || len(changes) == 0 {
			return err
		}
		if !written {
			if err := s.write(ctx, s.key, changes, nil); err != nil {
				return err
			}
		}
		keys := make([]any, len(changes))
		for i, c := range changes {
			keys[i] = c.key
			moved[c.key] = c.position
		}

		return event.Dispatch(ctx, Sorted[M]{Keys: keys})
	})
	if err != nil {
		return err
	}
	for _, m := range models {
		if position, ok := moved[keyOf(m)]; ok {
			*s.field(m) = N(position)
		}
	}

	return nil
}
