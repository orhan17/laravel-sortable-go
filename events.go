package sortable

import (
	"errors"
	"fmt"
	"reflect"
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
// Inside a database transaction, its listeners run after the transaction
// commits, unless they were registered with laravel.ListenAtDispatch.
type Sorted[M any] struct {
	// Keys are the IDs of the models that a move changed, or the list
	// that SetNewOrder was given: IDs, or values of the ByColumn column.
	Keys []any
}

// ErrNotInGroup is returned when a model isn't stored in the sort group
// that its fields name: its row was deleted, or its group columns changed
// since it was loaded.
var ErrNotInGroup = errors.New("sortable: the model isn't in its sort group")

// ErrDifferentGroups is returned when two models that a move or a swap
// needs in one sort group are in different groups.
var ErrDifferentGroups = errors.New("sortable: the models are in different sort groups")

// DuplicateKeyError is returned by SetNewOrder for a list that names a
// model twice, which can't have two positions.
type DuplicateKeyError struct {
	// Key is the value that the list holds twice.
	Key any
}

func (e *DuplicateKeyError) Error() string {
	return fmt.Sprintf("sortable: the new order lists %v twice", e.Key)
}

// ScopeTypeError is returned by SetNewOrder when the scope passed with
// [Where] is for another model type than the sorter's.
type ScopeTypeError struct {
	// Want is the type of scope the sorter takes, and Got the one passed.
	Want, Got reflect.Type
}

func (e *ScopeTypeError) Error() string {
	return fmt.Sprintf("sortable: Where needs a %s, not a %s", e.Want, e.Got)
}
