package sortable_test

import (
	"strings"
	"testing"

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
