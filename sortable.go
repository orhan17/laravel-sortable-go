// Package sortable adds sortable behavior to Laravel Go models: an order
// column that new models fill in, a new order for a list of IDs, moves up,
// down, to the start and to the end, swaps, moves to another group, and an
// ordered query scope. It is a port of the spatie/eloquent-sortable package
// for Laravel.
//
// A [Sorter] is a Go value next to the model that names its order column:
//
//	var Tasks = sortable.New("position", func(t *Task) *int64 { return &t.Position }).
//		GroupBy("project_id")
//
// Every write of the sorter locks the model's sort group first and runs in
// one database transaction, so two requests that reorder the same list at
// once can't give two models one position or leave a hole in the list.
package sortable

import (
	"cmp"
	"context"
	"database/sql/driver"
	"encoding"
	"fmt"
	"hash/fnv"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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
	settings
	// group narrows a query to a model's sort group, or is nil when the
	// whole table is one list.
	group func(q *model.Builder[M], m *M) *model.Builder[M]
}

// A Setting changes how a [Sorter] works, like the Laravel package's
// $sortable settings. Pass it to [New].
type Setting func(*settings)

type settings struct {
	// manual turns off the position that Creating gives a new model.
	manual bool
	// ignoreTimestamps keeps updated_at when the order changes.
	ignoreTimestamps bool
}

// SortWhenCreating sets whether [Sorter.Creating] gives a new model the next
// position in its group. It does by default, like the Laravel package's
// sort_when_creating setting. With SortWhenCreating(false), the model needs
// no Creating hook that calls the sorter.
func SortWhenCreating(sort bool) Setting {
	return func(s *settings) { s.manual = !sort }
}

// IgnoreTimestamps keeps the updated_at column of the rows whose position
// changes, like the Laravel package's ignore_timestamps setting. By default
// every row the sorter moves gets a new updated_at.
func IgnoreTimestamps() Setting {
	return func(s *settings) { s.ignoreTimestamps = true }
}

// New returns a sorter for M that keeps the order in column, which field
// returns a pointer to:
//
//	var Tasks = sortable.New("position", func(t *Task) *int64 { return &t.Position })
//
// The Laravel package's default column name is order_column. New panics when
// M has no ID field, has no field for column, or field returns a pointer to
// another field, as a model query does for an unknown column. Unless
// [SortWhenCreating] turns it off, New also panics when M has no Creating
// hook, which has to call [Sorter.Creating] for new models to get a
// position:
//
//	func (t *Task) Creating(ctx context.Context) error {
//		return Tasks.Creating(ctx, t)
//	}
func New[M any, N Integer](column string, field func(*M) *N, opts ...Setting) *Sorter[M, N] {
	t := reflect.TypeFor[M]()
	s := &Sorter[M, N]{column: column, field: field}
	for _, opt := range opts {
		opt(&s.settings)
	}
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
	index, ok := fieldIndex(t, column)
	if !ok {
		panic(fmt.Sprintf("sortable: %s has no column %q", t, column))
	}
	var zero M
	want, err := reflect.ValueOf(&zero).Elem().FieldByIndexErr(index)
	if got := field(&zero); err == nil && (want.Type() != reflect.TypeFor[N]() || want.Addr().UnsafePointer() != reflect.ValueOf(got).UnsafePointer()) {
		panic(fmt.Sprintf("sortable: the field function of %s must return a pointer to %s.%s, the field of column %q", t, t.Name(), t.FieldByIndex(index).Name, column))
	}
	if !s.manual && !reflect.PointerTo(t).Implements(reflect.TypeFor[model.CreatingHook]()) {
		r, _ := utf8.DecodeRuneInString(t.Name())
		receiver := string(unicode.ToLower(r))
		panic(fmt.Sprintf("sortable: %[1]s has no Creating hook, so new models get no position. Add one that calls the sorter:\n\n\tfunc (%[2]s *%[1]s) Creating(ctx context.Context) error {\n\t\treturn sorter.Creating(ctx, %[2]s)\n\t}\n\nor pass sortable.SortWhenCreating(false) to sortable.New", t.Name(), receiver))
	}

	return s
}

// GroupBy keeps a separate order for each value of columns, such as one list
// of tasks per project:
//
//	var Tasks = sortable.New("position", taskPosition).GroupBy("project_id")
//
// A model's group is the rows whose columns hold the model's values; a nil
// pointer, or a driver.Valuer whose value is nil such as an invalid
// sql.NullInt64, matches NULL. GroupBy panics when M has no field for a column.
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
			if value.Kind() == reflect.Pointer && !value.IsNil() {
				value = value.Elem()
			}
			if isNull(value) {
				q = q.WhereNull(column)
			} else {
				q = q.WhereEq(column, value.Interface())
			}
		}

		return q
	})
}

// isNull reports whether the database receives NULL for a field's value v:
// a nil pointer, or a driver.Valuer such as an invalid sql.NullInt64 whose
// value is nil. An error of Value is left to the group's canonical form,
// which reports it.
func isNull(v reflect.Value) bool {
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return true
	}
	valuer, ok := v.Interface().(driver.Valuer)
	if !ok && v.CanAddr() {
		valuer, ok = v.Addr().Interface().(driver.Valuer)
	}
	if !ok {
		return false
	}
	value, err := valuer.Value()

	return err == nil && value == nil
}

// Group sets the query of a model's sort group, like overriding
// buildSortQuery in the Laravel package:
//
//	var Tasks = sortable.New("position", taskPosition).
//		Group(func(q *model.Builder[Task], t *Task) *model.Builder[Task] {
//			return q.WhereEq("project_id", t.ProjectID).WhereNull("archived_at")
//		})
//
// The scope must depend only on the model's values: the sorter tells groups
// apart, and locks them, by the SQL that the scope generates and the values
// it binds. It compares the values, not their Go representation: a pointer
// counts as the value it points to and a nil pointer as NULL, a time as its
// instant at the connection's precision, and a named type, a
// driver.Valuer or an encoding.TextMarshaler as the value the database
// receives. A nil pointer or an invalid sql.NullInt64 bound with WhereEq
// matches no rows in SQL, so use WhereNull for it, as [Sorter.GroupBy] does. Prefer GroupBy when the group
// is a set of columns.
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

// groupID identifies a sort group on a connection.
type groupID struct {
	// text is the SQL of the group's query and the canonical form of the
	// values it binds.
	text string
	// hash is a 64-bit FNV-1a hash of text, the key of the group's
	// PostgreSQL advisory lock and of its row in [LockTable].
	hash int64
}

// compare orders groups by hash, the order the sorter locks them in.
func (g groupID) compare(other groupID) int {
	return cmp.Or(cmp.Compare(g.hash, other.hash), strings.Compare(g.text, other.text))
}

// groupOf returns what identifies m's sort group on ctx's connection: the
// SQL of its query and the values that the query binds, each in a
// canonical form.
func (s *Sorter[M, N]) groupOf(ctx context.Context, m *M) (groupID, error) {
	sql, args, err := s.query(m).ToSQL(ctx)
	if err != nil {
		return groupID{}, err
	}
	precision := db.From(ctx).TimePrecision()
	var text strings.Builder
	text.WriteString(sql)
	for _, arg := range args {
		value, err := canonical(precision, arg)
		if err != nil {
			return groupID{}, err
		}
		text.WriteString("\x00" + value)
	}
	h := fnv.New64a()
	h.Write([]byte("laravel-sortable-go\x00" + text.String()))

	return groupID{text: text.String(), hash: int64(h.Sum64())}, nil
}

var (
	valuerType = reflect.TypeFor[driver.Valuer]()
	textType   = reflect.TypeFor[encoding.TextMarshaler]()
)

// canonical returns a value that a group query binds in a form that two
// equal values share: a pointer as the value it points to and a nil one as
// NULL, a time in UTC at the connection's precision, and any other value as
// the database receives it.
func canonical(precision time.Duration, arg any) (string, error) {
	v := reflect.ValueOf(arg)
	if !v.IsValid() || (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) && v.IsNil() {
		return "NULL", nil
	}
	if v.Kind() == reflect.Pointer {
		// A pointer counts as its value, unless only the pointer has the
		// method that gives the database its value.
		pointer, value := v.Type(), v.Type().Elem()
		if !(pointer.Implements(valuerType) && !value.Implements(valuerType)) &&
			!(pointer.Implements(textType) && !value.Implements(textType)) {
			return canonical(precision, v.Elem().Interface())
		}
	}
	switch a := arg.(type) {
	case time.Time:
		return "time " + a.Truncate(precision).UTC().Format(time.RFC3339Nano), nil
	case driver.Valuer:
		value, err := a.Value()
		if err != nil {
			return "", err
		}
		if _, same := value.(driver.Valuer); same {
			return "", fmt.Errorf("sortable: the group value %T is a driver.Valuer whose value is one too", arg)
		}
		return canonical(precision, value)
	case encoding.TextMarshaler:
		text, err := a.MarshalText()
		return "text " + string(text), err
	}
	value, err := driver.DefaultParameterConverter.ConvertValue(arg)
	if err != nil {
		return "", fmt.Errorf("sortable: a group can't bind a %T value: %w", arg, err)
	}
	if b, ok := value.([]byte); ok {
		return fmt.Sprintf("bytes %x", b), nil
	}

	return fmt.Sprintf("%T %v", value, value), nil
}
