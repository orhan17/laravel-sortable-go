package sortable

import (
	"errors"
	"fmt"
)

// Sorted is the event that the sorter dispatches after it changed the
// positions of models of type M, like the Laravel package's
// EloquentModelSortedEvent. Listen to Sorted[models.Task] for one model type,
// such as to clear a cached list:
//
//	func ForgetTasks(ctx context.Context, e sortable.Sorted[models.Task]) error {
//		return cache.Forget(ctx, "tasks")
//	}
//
// The sorter dispatches it inside its transaction, so its listeners run
// after the transaction commits and not after a rollback, unless they were
// registered with laravel.ListenAtDispatch. Such a listener runs inside the
// transaction, an error it returns rolls the change back, and it runs again
// when the database aborts the transaction for a deadlock and the sorter
// runs it again.
type Sorted[M any] struct {
	// Keys are the IDs of the models whose position the sorter wrote, of
	// the type of the model's ID field. For a move, they are in the order
	// of the new positions; for SetNewOrder, they are the models that the
	// list names, in no particular order.
	Keys []any
}

// ErrNotInGroup is returned when a model isn't stored in the sort group
// that its fields name, or has no position: its row was deleted, its group
// columns changed since it was loaded, or its position is NULL.
var ErrNotInGroup = errors.New("sortable: the model isn't in its sort group")

// ErrDifferentGroups is returned when two models that a move or a swap
// needs in one sort group are in different groups.
var ErrDifferentGroups = errors.New("sortable: the models are in different sort groups")

// ErrUnknownColumn is returned by SetNewOrder for a [ByColumn] column that
// the model has no field for.
var ErrUnknownColumn = errors.New("sortable: unknown column")

// ErrOutOfRange is returned when a position doesn't fit the type of the
// model's position field, such as position 128 for an int8.
var ErrOutOfRange = errors.New("sortable: the position doesn't fit the position field")

// DuplicateKeyError is returned by SetNewOrder for a list that names a
// model twice, which can't have two positions.
type DuplicateKeyError struct {
	// Key is the value that the list holds twice.
	Key any
}

func (e *DuplicateKeyError) Error() string {
	return fmt.Sprintf("sortable: the new order lists %v twice", e.Key)
}
