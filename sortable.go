// Package sortable adds sortable behavior to Laravel Go models: an order
// column that new models fill in, a new order for a list of IDs, moves up,
// down, to the start and to the end, swaps, and an ordered query scope. It is
// a port of the spatie/eloquent-sortable package for Laravel.
//
// A [Sorter] is a Go value next to the model that names its order column:
//
//	var Tasks = sortable.New("position", func(t *Task) *int64 { return &t.Position }).
//		GroupBy("project_id")
//
// Every write locks the model's sort group first and runs in one database
// transaction, so two requests that reorder the same list at once can't leave
// two models at one position or a hole in the list.
package sortable

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"
)

// Integer is the type of an order column's field.
type Integer interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64
}

// Scope is a query scope: pass it to a model query's Scope.
type Scope[M any] = func(q *model.Builder[M]) *model.Builder[M]

// Sorter keeps the order of a model type M in an integer column, like the
// SortableTrait of the Laravel package. Build it once with [New] and
// configure it before the application serves requests; its methods are safe
// for concurrent use.
type Sorter[M any, N Integer] struct {
	column string
	field  func(*M) *N
	// key is the column of M's ID field.
	key string
	// timestamped reports whether M has an updated_at timestamp.
	timestamped bool
	// sortOnCreate reports whether Creating gives a new model the next
	// position.
	sortOnCreate bool
	// ignoreTimestamps keeps updated_at when the order changes.
	ignoreTimestamps bool
	// group narrows a query to a model's sort group, or is nil when the
	// whole table is one list.
	group func(q *model.Builder[M], m *M) *model.Builder[M]
}

// New returns a sorter for M that keeps the order in column, which field
// returns a pointer to:
//
//	var Tasks = sortable.New("position", func(t *Task) *int64 { return &t.Position })
//
// The Laravel package's default column name is order_column. New panics when
// M has no ID field or no field for column, as a model query does for an
// unknown column.
func New[M any, N Integer](column string, field func(*M) *N) *Sorter[M, N] {
	t := reflect.TypeFor[M]()
	s := &Sorter[M, N]{column: column, field: field, sortOnCreate: true}
	if t.Kind() != reflect.Struct {
		panic(fmt.Sprintf("sortable: a model is a struct, but %s is a %s", t, t.Kind()))
	}
	id, hasID := t.FieldByName("ID")
	for _, f := range db.Fields(t) {
		switch {
		case hasID && slices.Equal(f.Index, id.Index):
			s.key = f.Column
		case f.Column == "updated_at":
			ft := t.FieldByIndex(f.Index).Type
			s.timestamped = ft == reflect.TypeFor[time.Time]() || ft == reflect.TypeFor[*time.Time]()
		}
	}
	if s.key == "" {
		panic(fmt.Sprintf("sortable: a model's key is its ID field, but %s has no ID column", t))
	}
	if _, ok := fieldIndex(t, column); !ok {
		panic(fmt.Sprintf("sortable: %s has no column %q", t, column))
	}

	return s
}

// SortWhenCreating sets whether [Sorter.Creating] gives a new model the next
// position in its group. It does by default, like the Laravel package's
// sort_when_creating setting.
func (s *Sorter[M, N]) SortWhenCreating(sort bool) *Sorter[M, N] {
	s.sortOnCreate = sort

	return s
}

// IgnoreTimestamps keeps the updated_at column of the rows whose position
// changes, like the Laravel package's ignore_timestamps setting. By default
// every row the sorter moves gets a new updated_at.
func (s *Sorter[M, N]) IgnoreTimestamps() *Sorter[M, N] {
	s.ignoreTimestamps = true

	return s
}

// GroupBy keeps a separate order for each value of columns, such as one list
// of tasks per project:
//
//	var Tasks = sortable.New("position", taskPosition).GroupBy("project_id")
//
// A model's group is the rows whose columns hold the model's values; a nil
// pointer matches NULL. GroupBy panics when M has no field for a column.
// It replaces a group set before, like [Sorter.Group].
func (s *Sorter[M, N]) GroupBy(columns ...string) *Sorter[M, N] {
	t := reflect.TypeFor[M]()
	indexes := make([][]int, len(columns))
	for i, column := range columns {
		index, ok := fieldIndex(t, column)
		if !ok {
			panic(fmt.Sprintf("sortable: %s has no column %q to group by", t, column))
		}
		indexes[i] = index
	}

	return s.Group(func(q *model.Builder[M], m *M) *model.Builder[M] {
		v := reflect.ValueOf(m).Elem()
		for i, column := range columns {
			value := v.FieldByIndex(indexes[i])
			switch {
			case value.Kind() == reflect.Pointer && value.IsNil():
				q = q.WhereNull(column)
			case value.Kind() == reflect.Pointer:
				q = q.WhereEq(column, value.Elem().Interface())
			default:
				q = q.WhereEq(column, value.Interface())
			}
		}

		return q
	})
}

// Group sets the query of a model's sort group, like overriding
// buildSortQuery in the Laravel package:
//
//	var Tasks = sortable.New("position", taskPosition).
//		Group(func(q *model.Builder[Task], t *Task) *model.Builder[Task] {
//			return q.WhereEq("project_id", t.ProjectID).WhereNull("archived_at")
//		})
//
// The scope must depend only on the model's values: the sorter locks a
// group by the SQL that its scope generates, so two models whose scopes
// generate the same SQL and bindings are in the same group. Prefer
// [Sorter.GroupBy] when the group is a set of columns.
func (s *Sorter[M, N]) Group(group func(q *model.Builder[M], m *M) *model.Builder[M]) *Sorter[M, N] {
	s.group = group

	return s
}

// Column returns the order column.
func (s *Sorter[M, N]) Column() string {
	return s.column
}

// Position returns the position that m holds in memory.
func (s *Sorter[M, N]) Position(m *M) N {
	return *s.field(m)
}

// Ordered is a query scope that orders models by position, lowest first,
// like the Laravel package's ordered scope:
//
//	tasks, err := model.Query[Task]().Scope(models.Tasks.Ordered).Get(r)
func (s *Sorter[M, N]) Ordered(q *model.Builder[M]) *model.Builder[M] {
	return q.OrderBy(s.column)
}

// OrderedDesc is a query scope that orders models by position, highest
// first, like ordered('desc') in the Laravel package.
func (s *Sorter[M, N]) OrderedDesc(q *model.Builder[M]) *model.Builder[M] {
	return q.OrderByDesc(s.column)
}

// InGroup returns a query scope that keeps the models in m's sort group,
// like buildSortQuery in the Laravel package. Without a group, it keeps
// every model:
//
//	tasks, err := model.Query[Task]().Scope(models.Tasks.InGroup(&task)).Scope(models.Tasks.Ordered).Get(r)
func (s *Sorter[M, N]) InGroup(m *M) Scope[M] {
	if s.group == nil {
		return func(q *model.Builder[M]) *model.Builder[M] { return q }
	}

	return func(q *model.Builder[M]) *model.Builder[M] {
		return s.group(q, m)
	}
}

// query returns a query of the models in m's sort group.
func (s *Sorter[M, N]) query(m *M) *model.Builder[M] {
	return model.Query[M]().Scope(s.InGroup(m))
}

// keyOf returns m's ID.
func keyOf[M any](m *M) any {
	return model.Keys([]M{*m})[0]
}

// fieldIndex returns the index of the field of t for column.
func fieldIndex(t reflect.Type, column string) ([]int, bool) {
	for _, f := range db.Fields(t) {
		if f.Column == column {
			return f.Index, true
		}
	}

	return nil, false
}

// groupKey returns what identifies m's sort group on ctx's connection: the
// SQL and bindings of its query.
func (s *Sorter[M, N]) groupKey(ctx context.Context, m *M) (string, error) {
	sql, args, err := s.query(m).ToSQL(ctx)
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("%s %#v", sql, args), nil
}
