package sortable_test

import (
	"strings"
	"testing"
	"unsafe"

	sortable "github.com/orhan17/laravel-sortable-go"
)

func assertPanics(t *testing.T, want string, f func()) {
	t.Helper()

	defer func() {
		t.Helper()
		got, _ := recover().(string)
		if !strings.Contains(got, want) {
			t.Errorf("panic %q, want one with %q", got, want)
		}
	}()
	f()
}

type withoutID struct {
	Key      int64
	Position int64
}

type unexported struct {
	ID       int64
	position int64
}

func TestNewChecksTheModel(t *testing.T) {
	assertPanics(t, `sortable: sortable_test.Item has no column "position"`, func() {
		sortable.New("position", func(i *Item) *int { return &i.OrderColumn })
	})
	assertPanics(t, "sortable: a model's key is its ID field, but sortable_test.withoutID has no ID column", func() {
		sortable.New("position", func(m *withoutID) *int64 { return &m.Position })
	})
	assertPanics(t, `sortable: sortable_test.unexported has no column "position"`, func() {
		sortable.New("position", func(m *unexported) *int64 { return &m.position })
	})
	assertPanics(t, "sortable: a model is a struct, but *sortable_test.Item is a ptr", func() {
		sortable.New("position", func(m **Item) *int { return &(*m).OrderColumn })
	})
	assertPanics(t, `sortable: sortable_test.Task has no column "team_id" to group by`, func() {
		sortable.New("position", func(t *Task) *int64 { return &t.Position }).GroupBy("project_id", "team_id")
	})
}

func TestTheSorterDescribesItself(t *testing.T) {
	if got := tasks.Column(); got != "position" {
		t.Errorf("Column() = %q", got)
	}
	task := Task{Position: 7}
	if got := tasks.Position(&task); got != 7 {
		t.Errorf("Position() = %d", got)
	}
}

// Card has no Creating hook.
type Card struct {
	ID       int64 `json:"id"`
	Position int64 `json:"position"`
}

func TestNewChecksTheCreatingHook(t *testing.T) {
	assertPanics(t, `sortable: Card has no Creating hook, so new models get no position. Add one that calls the sorter:

	func (c *Card) Creating(ctx context.Context) error {
		return sorter.Creating(ctx, c)
	}

or pass sortable.SortWhenCreating(false) to sortable.New`, func() {
		sortable.New("position", func(c *Card) *int64 { return &c.Position })
	})

	// Without a position on create, the hook isn't needed.
	sortable.New("position", func(c *Card) *int64 { return &c.Position }, sortable.SortWhenCreating(false))
	sortable.New("position", func(c *Card) *int64 { return &c.Position }, sortable.SortWhenCreating(true), sortable.SortWhenCreating(false))
	assertPanics(t, "sortable: Card has no Creating hook", func() {
		sortable.New("position", func(c *Card) *int64 { return &c.Position }, sortable.SortWhenCreating(false), sortable.SortWhenCreating(true))
	})
}

func TestNewChecksTheFieldOfTheColumn(t *testing.T) {
	want := `sortable: the field function of sortable_test.Task must return a pointer to Task.Position, the field of column "position"`
	assertPanics(t, want, func() {
		sortable.New("position", func(t *Task) *int64 { var other int64; return &other })
	})
	assertPanics(t, want, func() {
		sortable.New("position", func(t *Task) *int64 { return t.ProjectID })
	})
	assertPanics(t, want, func() {
		sortable.New("position", func(t *Task) *int64 { return nil })
	})
	// A field at the same address with another type.
	assertPanics(t, `sortable: the field function of sortable_test.Slot must return a pointer to Slot.ID, the field of column "id"`, func() {
		sortable.New("id", func(s *Slot) *int32 { return (*int32)(unsafe.Pointer(&s.ID)) })
	})
}
