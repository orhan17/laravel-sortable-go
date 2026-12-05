package sortable

import (
	"context"
	"slices"

	"go.laravel.com/db"
	"go.laravel.com/event"
)

// MoveOrderUp swaps m's position with the model before it in its group,
// like the Laravel package's moveOrderUp. The first model stays where it is.
func (s *Sorter[M, N]) MoveOrderUp(ctx context.Context, m *M) error {
	return s.reorder(ctx, m, nil, func(list []any, at int, _ []int) []any {
		if at > 0 {
			list[at-1], list[at] = list[at], list[at-1]
		}
		return list
	})
}

// MoveOrderDown swaps m's position with the model after it in its group,
// like the Laravel package's moveOrderDown. The last model stays where it
// is.
func (s *Sorter[M, N]) MoveOrderDown(ctx context.Context, m *M) error {
	return s.reorder(ctx, m, nil, func(list []any, at int, _ []int) []any {
		if at < len(list)-1 {
			list[at+1], list[at] = list[at], list[at+1]
		}
		return list
	})
}

// MoveToStart moves m to the first position in its group, and the models
// that were before it one position down.
func (s *Sorter[M, N]) MoveToStart(ctx context.Context, m *M) error {
	return s.reorder(ctx, m, nil, func(list []any, at int, _ []int) []any {
		key := list[at]
		return slices.Insert(slices.Delete(list, at, at+1), 0, key)
	})
}

// MoveToEnd moves m to the last position in its group, and the models that
// were after it one position up, like the Laravel package's moveToEnd.
func (s *Sorter[M, N]) MoveToEnd(ctx context.Context, m *M) error {
	return s.reorder(ctx, m, nil, func(list []any, at int, _ []int) []any {
		key := list[at]
		return append(slices.Delete(list, at, at+1), key)
	})
}

// MoveAfter moves m to the position right after other, which must be in
// the same group, and the models in between one position toward m's old
// place.
func (s *Sorter[M, N]) MoveAfter(ctx context.Context, m, other *M) error {
	return s.reorder(ctx, m, []*M{other}, func(list []any, at int, others []int) []any {
		return moveNextTo(list, at, others[0], 1)
	})
}

// MoveBefore moves m to the position right before other, which must be in
// the same group, and the models in between one position toward m's old
// place.
func (s *Sorter[M, N]) MoveBefore(ctx context.Context, m, other *M) error {
	return s.reorder(ctx, m, []*M{other}, func(list []any, at int, others []int) []any {
		return moveNextTo(list, at, others[0], 0)
	})
}

// moveNextTo moves the key at index at of list next to the key at index
// other: right after it with offset 1, and right before it with offset 0.
func moveNextTo(list []any, at, other, offset int) []any {
	if at == other {
		return list
	}
	key := list[at]
	if other > at {
		other--
	}

	return slices.Insert(slices.Delete(list, at, at+1), other+offset, key)
}

// Swap swaps the positions of a and b, which must be in the same group, like
// the Laravel package's swapOrder and swapOrderWithModel.
func (s *Sorter[M, N]) Swap(ctx context.Context, a, b *M) error {
	return s.reorder(ctx, a, []*M{b}, func(list []any, at int, others []int) []any {
		list[at], list[others[0]] = list[others[0]], list[at]
		return list
	})
}

// IsFirstInOrder reports whether m's position is the lowest in its group.
func (s *Sorter[M, N]) IsFirstInOrder(ctx context.Context, m *M) (bool, error) {
	lowest, err := s.LowestOrderNumber(ctx, m)

	return err == nil && *s.field(m) == lowest, err
}

// IsLastInOrder reports whether m's position is the highest in its group.
func (s *Sorter[M, N]) IsLastInOrder(ctx context.Context, m *M) (bool, error) {
	highest, err := s.HighestOrderNumber(ctx, m)

	return err == nil && *s.field(m) == highest, err
}

// reorder changes the order of m's group in a transaction. It locks the
// group, reads its keys in order, and lets plan rearrange them in place or
// return a new slice, given the
// index of m and of each of others. The positions the group held are then
// handed out again in the new order of the keys, so a move leaves no
// duplicate and no gap that wasn't there, and only the rows whose position
// changes are written. Then the positions of m and others in memory are set
// from the database.
func (s *Sorter[M, N]) reorder(ctx context.Context, m *M, others []*M, plan func(list []any, at int, others []int) []any) error {
	var stored map[any]int64
	err := db.TransactionWithAttempts(ctx, attempts, func(ctx context.Context) error {
		group, err := s.groupKey(ctx, m)
		if err != nil {
			return err
		}
		for _, other := range others {
			key, err := s.groupKey(ctx, other)
			if err != nil {
				return err
			}
			if key != group {
				return ErrDifferentGroups
			}
		}
		if err := s.lock(ctx, m); err != nil {
			return err
		}
		rows, err := s.rows(ctx, m)
		if err != nil {
			return err
		}

		list := make([]any, len(rows))
		positions := make([]int64, len(rows))
		stored = make(map[any]int64, len(rows))
		for i := range rows {
			list[i] = keyOf(&rows[i])
			positions[i] = int64(*s.field(&rows[i]))
			stored[list[i]] = positions[i]
		}
		at := slices.Index(list, keyOf(m))
		indexes := make([]int, len(others))
		for i, other := range others {
			indexes[i] = slices.Index(list, keyOf(other))
		}
		if at < 0 || slices.Contains(indexes, -1) {
			return ErrNotInGroup
		}

		var changes []change
		for i, key := range plan(list, at, indexes) {
			if stored[key] != positions[i] {
				changes = append(changes, change{key: key, position: positions[i]})
				stored[key] = positions[i]
			}
		}
		if len(changes) == 0 {
			return nil
		}
		if err := s.write(ctx, s.key, changes, nil); err != nil {
			return err
		}
		keys := make([]any, len(changes))
		for i, c := range changes {
			keys[i] = c.key
		}

		return event.Dispatch(ctx, Sorted[M]{Keys: keys})
	})
	if err != nil {
		return err
	}

	*s.field(m) = N(stored[keyOf(m)])
	for _, other := range others {
		*s.field(other) = N(stored[keyOf(other)])
	}

	return nil
}
