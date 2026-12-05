package sortable_test

import (
	"slices"
	"testing"

	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	sortable "github.com/orhan17/laravel-sortable-go"
)

func TestCreatingGivesTheNextPosition(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		created := createItems(t, ctx, "a", "b", "c")

		for i, item := range created {
			if item.OrderColumn != i+1 {
				t.Errorf("%s got %d, want %d", item.Name, item.OrderColumn, i+1)
			}
		}
		assertOrder(t, itemOrder(t, ctx), "a:1", "b:2", "c:3")
	})
}

func TestCreatingContinuesAfterTheHighestPosition(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		created := createItems(t, ctx, "a", "b")
		if err := items.SetNewOrder(ctx, []int64{created[1].ID, created[0].ID}, sortable.StartAt(10)); err != nil {
			t.Fatal(err)
		}

		createItems(t, ctx, "c")

		assertOrder(t, itemOrder(t, ctx), "b:10", "a:11", "c:12")
	})
}

func TestCreatingReplacesAPositionLikeTheLaravelPackage(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		createItems(t, ctx, "a")

		item := Item{Name: "b", OrderColumn: 7}
		create(t, ctx, &item)

		if item.OrderColumn != 2 {
			t.Errorf("got %d, want 2", item.OrderColumn)
		}
	})
}

func TestCreatingCountsInTheModelsGroup(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		createTasks(t, ctx, project(1), "a", "b")
		createTasks(t, ctx, project(2), "c")
		createTasks(t, ctx, nil, "d", "e")
		createTasks(t, ctx, project(1), "f")

		assertOrder(t, taskOrder(t, ctx, project(1)), "a:1", "b:2", "f:3")
		assertOrder(t, taskOrder(t, ctx, project(2)), "c:1")
		assertOrder(t, taskOrder(t, ctx, nil), "d:1", "e:2")
	})
}

func TestSortWhenCreatingFalseKeepsThePosition(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		note := Note{Board: "x", Rank: 5}
		create(t, ctx, &note)

		stored, err := model.Fresh(ctx, &note)
		if err != nil {
			t.Fatal(err)
		}
		if stored.Rank != 5 {
			t.Errorf("got %d, want 5", stored.Rank)
		}
		// A hook may still call the sorter.
		if err := notes.Creating(ctx, &note); err != nil || note.Rank != 5 {
			t.Errorf("Creating() = %v and %d, want nil and 5", err, note.Rank)
		}
	})
}

func TestSetHighestOrderNumberSetsThePositionInMemory(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		create(t, ctx, &Note{Board: "x", Rank: 4}, &Note{Board: "x", Rank: 9}, &Note{Board: "y", Rank: 20}, &Note{Board: "x", Archived: true, Rank: 30})

		note := Note{Board: "x"}
		if err := notes.SetHighestOrderNumber(ctx, &note); err != nil {
			t.Fatal(err)
		}
		if note.Rank != 10 {
			t.Errorf("got %d, want 10", note.Rank)
		}
		empty := Note{Board: "z"}
		if err := notes.SetHighestOrderNumber(ctx, &empty); err != nil {
			t.Fatal(err)
		}
		if empty.Rank != 1 {
			t.Errorf("got %d in an empty group, want 1", empty.Rank)
		}
	})
}

func TestHighestAndLowestOrderNumber(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		create(t, ctx, &Note{Board: "x", Rank: 4}, &Note{Board: "x", Rank: -2}, &Note{Board: "x", Rank: 9}, &Note{Board: "y", Rank: 20}, &Note{Board: "y", Rank: -20})

		note := Note{Board: "x"}
		highest, err := notes.HighestOrderNumber(ctx, &note)
		if err != nil || highest != 9 {
			t.Errorf("HighestOrderNumber() = %d, %v, want 9", highest, err)
		}
		lowest, err := notes.LowestOrderNumber(ctx, &note)
		if err != nil || lowest != -2 {
			t.Errorf("LowestOrderNumber() = %d, %v, want -2", lowest, err)
		}

		empty := Note{Board: "z"}
		highest, err = notes.HighestOrderNumber(ctx, &empty)
		if err != nil || highest != 0 {
			t.Errorf("HighestOrderNumber() of an empty group = %d, %v, want 0", highest, err)
		}
		lowest, err = notes.LowestOrderNumber(ctx, &empty)
		if err != nil || lowest != 0 {
			t.Errorf("LowestOrderNumber() of an empty group = %d, %v, want 0", lowest, err)
		}
	})
}

func TestIsFirstAndIsLastInOrder(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		created := createItems(t, ctx, "a", "b", "c")

		for i, want := range [][2]bool{{true, false}, {false, false}, {false, true}} {
			first, err := items.IsFirstInOrder(ctx, &created[i])
			if err != nil || first != want[0] {
				t.Errorf("IsFirstInOrder(%s) = %v, %v", created[i].Name, first, err)
			}
			last, err := items.IsLastInOrder(ctx, &created[i])
			if err != nil || last != want[1] {
				t.Errorf("IsLastInOrder(%s) = %v, %v", created[i].Name, last, err)
			}
		}
		// They compare the position in memory, like the Laravel package.
		if first, err := items.IsFirstInOrder(ctx, &Item{OrderColumn: 1}); err != nil || !first {
			t.Errorf("IsFirstInOrder() of a new item at 1 = %v, %v", first, err)
		}
		if last, err := items.IsLastInOrder(ctx, &Item{ID: created[0].ID, OrderColumn: 3}); err != nil || !last {
			t.Errorf("IsLastInOrder() of a copy at 3 = %v, %v", last, err)
		}
	})
}

func TestOrderedScopes(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		create(t, ctx, &Note{Board: "x", Rank: 2}, &Note{Board: "x", Rank: 3}, &Note{Board: "x", Rank: 1})

		ranks := func(scope func(*model.Builder[Note]) *model.Builder[Note]) []Rank {
			t.Helper()
			ranks, err := model.Query[Note]().Scope(scope).Pluck[Rank](ctx, "rank")
			if err != nil {
				t.Fatal(err)
			}
			return ranks
		}
		if got := ranks(notes.Ordered); !slices.Equal(got, []Rank{1, 2, 3}) {
			t.Errorf("Ordered: %v", got)
		}
		if got := ranks(notes.OrderedDesc); !slices.Equal(got, []Rank{3, 2, 1}) {
			t.Errorf("OrderedDesc: %v", got)
		}
	})
}

func TestInGroupKeepsTheModelsGroup(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		create(t, ctx, &Note{Board: "x", Rank: 1}, &Note{Board: "x", Archived: true, Rank: 2}, &Note{Board: "y", Rank: 3})
		createItems(t, ctx, "a", "b")

		count, err := model.Query[Note]().Scope(notes.InGroup(&Note{Board: "x"})).Count(ctx)
		if err != nil || count != 1 {
			t.Errorf("notes in the group = %d, %v, want 1", count, err)
		}
		count, err = model.Query[Item]().Scope(items.InGroup(&Item{})).Count(ctx)
		if err != nil || count != 2 {
			t.Errorf("items without a group = %d, %v, want 2", count, err)
		}
	})
}
