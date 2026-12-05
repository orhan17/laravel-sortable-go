package sortable_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"go.laravel.com/eventtest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	sortable "github.com/orhan17/laravel-sortable-go"
)

// move is a move of the tests' items: a, b, c, d and e at 1 to 5.
type move struct {
	name  string
	run   func(ctx context.Context, list []Item) error
	order []string
	// moved are the indexes of the items whose positions the move sets in
	// memory.
	moved []int
}

var moves = []move{
	{"MoveOrderUp", func(ctx context.Context, l []Item) error { return items.MoveOrderUp(ctx, &l[2]) },
		[]string{"a:1", "c:2", "b:3", "d:4", "e:5"}, []int{2}},
	{"MoveOrderUp the first", func(ctx context.Context, l []Item) error { return items.MoveOrderUp(ctx, &l[0]) },
		[]string{"a:1", "b:2", "c:3", "d:4", "e:5"}, []int{0}},
	{"MoveOrderDown", func(ctx context.Context, l []Item) error { return items.MoveOrderDown(ctx, &l[2]) },
		[]string{"a:1", "b:2", "d:3", "c:4", "e:5"}, []int{2}},
	{"MoveOrderDown the last", func(ctx context.Context, l []Item) error { return items.MoveOrderDown(ctx, &l[4]) },
		[]string{"a:1", "b:2", "c:3", "d:4", "e:5"}, []int{4}},
	{"MoveToStart", func(ctx context.Context, l []Item) error { return items.MoveToStart(ctx, &l[3]) },
		[]string{"d:1", "a:2", "b:3", "c:4", "e:5"}, []int{3}},
	{"MoveToStart the first", func(ctx context.Context, l []Item) error { return items.MoveToStart(ctx, &l[0]) },
		[]string{"a:1", "b:2", "c:3", "d:4", "e:5"}, []int{0}},
	{"MoveToEnd", func(ctx context.Context, l []Item) error { return items.MoveToEnd(ctx, &l[1]) },
		[]string{"a:1", "c:2", "d:3", "e:4", "b:5"}, []int{1}},
	{"MoveToEnd the last", func(ctx context.Context, l []Item) error { return items.MoveToEnd(ctx, &l[4]) },
		[]string{"a:1", "b:2", "c:3", "d:4", "e:5"}, []int{4}},
	{"MoveAfter a later item", func(ctx context.Context, l []Item) error { return items.MoveAfter(ctx, &l[1], &l[3]) },
		[]string{"a:1", "c:2", "d:3", "b:4", "e:5"}, []int{1, 3}},
	{"MoveAfter an earlier item", func(ctx context.Context, l []Item) error { return items.MoveAfter(ctx, &l[3], &l[0]) },
		[]string{"a:1", "d:2", "b:3", "c:4", "e:5"}, []int{3, 0}},
	{"MoveAfter the last", func(ctx context.Context, l []Item) error { return items.MoveAfter(ctx, &l[0], &l[4]) },
		[]string{"b:1", "c:2", "d:3", "e:4", "a:5"}, []int{0, 4}},
	{"MoveAfter the item before", func(ctx context.Context, l []Item) error { return items.MoveAfter(ctx, &l[2], &l[1]) },
		[]string{"a:1", "b:2", "c:3", "d:4", "e:5"}, []int{2, 1}},
	{"MoveAfter itself", func(ctx context.Context, l []Item) error { return items.MoveAfter(ctx, &l[2], &l[2]) },
		[]string{"a:1", "b:2", "c:3", "d:4", "e:5"}, []int{2}},
	{"MoveBefore a later item", func(ctx context.Context, l []Item) error { return items.MoveBefore(ctx, &l[1], &l[3]) },
		[]string{"a:1", "c:2", "b:3", "d:4", "e:5"}, []int{1, 3}},
	{"MoveBefore an earlier item", func(ctx context.Context, l []Item) error { return items.MoveBefore(ctx, &l[3], &l[1]) },
		[]string{"a:1", "d:2", "b:3", "c:4", "e:5"}, []int{3, 1}},
	{"MoveBefore the first", func(ctx context.Context, l []Item) error { return items.MoveBefore(ctx, &l[4], &l[0]) },
		[]string{"e:1", "a:2", "b:3", "c:4", "d:5"}, []int{4, 0}},
	{"MoveBefore the item after", func(ctx context.Context, l []Item) error { return items.MoveBefore(ctx, &l[2], &l[3]) },
		[]string{"a:1", "b:2", "c:3", "d:4", "e:5"}, []int{2, 3}},
	{"Swap", func(ctx context.Context, l []Item) error { return items.Swap(ctx, &l[0], &l[3]) },
		[]string{"d:1", "b:2", "c:3", "a:4", "e:5"}, []int{0, 3}},
	{"Swap with itself", func(ctx context.Context, l []Item) error { return items.Swap(ctx, &l[1], &l[1]) },
		[]string{"a:1", "b:2", "c:3", "d:4", "e:5"}, []int{1}},
}

func TestMoves(t *testing.T) {
	unchanged := []string{"a:1", "b:2", "c:3", "d:4", "e:5"}
	for _, m := range moves {
		t.Run(m.name, func(t *testing.T) {
			eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
				ctx := client.Context()
				list := createItems(t, ctx, "a", "b", "c", "d", "e")
				events := eventtest.New(client)

				if err := m.run(ctx, list); err != nil {
					t.Fatal(err)
				}

				assertOrder(t, itemOrder(t, ctx), m.order...)
				for _, i := range m.moved {
					stored, err := model.Fresh(ctx, &list[i])
					if err != nil {
						t.Fatal(err)
					}
					if list[i].OrderColumn != stored.OrderColumn {
						t.Errorf("%s holds %d in memory, %d is stored", list[i].Name, list[i].OrderColumn, stored.OrderColumn)
					}
				}
				// Moves don't save models.
				events.AssertNotDispatched[model.Updated[Item]]()
				if slices.Equal(m.order, unchanged) {
					events.AssertNotDispatched[itemsSorted]()
				} else {
					events.AssertDispatchedTimes[itemsSorted](1)
				}
			})
		})
	}
}

func TestMovesWriteOnlyTheRowsThatMove(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		list := createItems(t, ctx, "a", "b", "c", "d", "e")
		client.Travel(time.Hour)
		events := eventtest.New(client)

		if err := items.MoveAfter(ctx, &list[1], &list[3]); err != nil {
			t.Fatal(err)
		}

		touched := []string{}
		for _, item := range list {
			stored, err := model.Fresh(ctx, &item)
			if err != nil {
				t.Fatal(err)
			}
			if stored.UpdatedAt.After(item.UpdatedAt) {
				touched = append(touched, item.Name)
			}
		}
		if !slices.Equal(touched, []string{"b", "c", "d"}) {
			t.Errorf("touched %v, want [b c d]", touched)
		}
		events.AssertDispatched(func(e itemsSorted) bool {
			return slices.Equal(e.Keys, []any{list[2].ID, list[3].ID, list[1].ID})
		})
	})
}

func TestMovesReadTheStoredPositions(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		list := createItems(t, ctx, "a", "b", "c")
		stale := list[2]
		if err := items.MoveToStart(ctx, &list[2]); err != nil {
			t.Fatal(err)
		}

		// stale still holds position 3, but c is first now.
		if err := items.MoveOrderUp(ctx, &stale); err != nil {
			t.Fatal(err)
		}

		assertOrder(t, itemOrder(t, ctx), "c:1", "a:2", "b:3")
		if stale.OrderColumn != 1 {
			t.Errorf("stale holds %d, want 1", stale.OrderColumn)
		}
	})
}

func TestMovesKeepGapsAndDuplicates(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		list := []Note{{Board: "x", Rank: 10}, {Board: "x", Rank: 20}, {Board: "x", Rank: 20}, {Board: "x", Rank: 40}}
		for i := range list {
			create(t, ctx, &list[i])
		}

		if err := notes.MoveToStart(ctx, &list[3]); err != nil {
			t.Fatal(err)
		}
		assertRanks(t, ctx, "x", 20, 20, 40, 10)

		if err := notes.MoveToEnd(ctx, &list[3]); err != nil {
			t.Fatal(err)
		}
		assertRanks(t, ctx, "x", 10, 20, 20, 40)

		// Like the Laravel package, MoveOrderUp and MoveOrderDown swap with
		// the nearest other position.
		if err := notes.MoveOrderUp(ctx, &list[2]); err != nil {
			t.Fatal(err)
		}
		assertRanks(t, ctx, "x", 20, 20, 10, 40)
		if err := notes.MoveOrderDown(ctx, &list[2]); err != nil {
			t.Fatal(err)
		}
		assertRanks(t, ctx, "x", 10, 20, 20, 40)
		if list[2].Rank != 20 || list[0].Rank != 10 {
			t.Errorf("ranks in memory %d and %d, want 20 and 10", list[2].Rank, list[0].Rank)
		}
		if err := notes.MoveBefore(ctx, &list[2], &list[0]); err != nil {
			t.Fatal(err)
		}
		assertRanks(t, ctx, "x", 20, 20, 10, 40)
	})
}

func TestMoveOrderUpAndDownSkipEqualPositions(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		list := []Note{{Board: "x", Rank: 5}, {Board: "x", Rank: 7}, {Board: "x", Rank: 7}, {Board: "x", Rank: 7}, {Board: "x", Rank: 9}}
		for i := range list {
			create(t, ctx, &list[i])
		}

		// Of the models at the nearest position, MoveOrderUp takes the one
		// with the highest ID, and MoveOrderDown the one with the lowest.
		if err := notes.MoveOrderDown(ctx, &list[0]); err != nil {
			t.Fatal(err)
		}
		assertRanks(t, ctx, "x", 7, 5, 7, 7, 9)
		if err := notes.MoveOrderUp(ctx, &list[4]); err != nil {
			t.Fatal(err)
		}
		assertRanks(t, ctx, "x", 7, 5, 7, 9, 7)

		// Models that share the lowest or the highest position stay.
		top := []Note{{Board: "y", Rank: 3}, {Board: "y", Rank: 3}}
		create(t, ctx, &top[0], &top[1])
		for _, move := range []func(context.Context, *Note) error{notes.MoveOrderUp, notes.MoveOrderDown} {
			for i := range top {
				if err := move(ctx, &top[i]); err != nil {
					t.Fatal(err)
				}
			}
		}
		assertRanks(t, ctx, "y", 3, 3)
	})
}

func TestModelsAtOnePositionAreOrderedByID(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		list := []Note{{Board: "x", Rank: 20}, {Board: "x", Rank: 20}, {Board: "x", Rank: 40}}
		for i := range list {
			create(t, ctx, &list[i])
		}
		// PostgreSQL writes the updated row after the others, so a read
		// that orders by rank alone returns it last.
		if _, err := model.Query[Note]().WhereEq("id", list[0].ID).Update(ctx, map[string]any{"board": "x"}); err != nil {
			t.Fatal(err)
		}

		if err := notes.MoveToStart(ctx, &list[2]); err != nil {
			t.Fatal(err)
		}

		assertRanks(t, ctx, "x", 20, 40, 20)
	})
}

func TestMovesStayInTheGroup(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		first := createTasks(t, ctx, project(1), "a", "b", "c")
		createTasks(t, ctx, project(2), "d", "e")
		createTasks(t, ctx, nil, "f", "g")

		if err := tasks.MoveToEnd(ctx, &first[0]); err != nil {
			t.Fatal(err)
		}
		if err := tasks.MoveOrderUp(ctx, &first[1]); err != nil {
			t.Fatal(err)
		}

		assertOrder(t, taskOrder(t, ctx, project(1)), "b:1", "c:2", "a:3")
		assertOrder(t, taskOrder(t, ctx, project(2)), "d:1", "e:2")
		assertOrder(t, taskOrder(t, ctx, nil), "f:1", "g:2")
	})
}

func TestMovesBetweenGroupsFail(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		first := createTasks(t, ctx, project(1), "a", "b")
		second := createTasks(t, ctx, project(2), "c")
		loose := createTasks(t, ctx, nil, "d")

		for name, err := range map[string]error{
			"Swap":       tasks.Swap(ctx, &first[0], &second[0]),
			"MoveAfter":  tasks.MoveAfter(ctx, &first[1], &loose[0]),
			"MoveBefore": tasks.MoveBefore(ctx, &loose[0], &first[0]),
		} {
			if !errors.Is(err, sortable.ErrDifferentGroups) {
				t.Errorf("%s() = %v, want ErrDifferentGroups", name, err)
			}
		}
		assertOrder(t, taskOrder(t, ctx, project(1)), "a:1", "b:2")
		if first[0].Position != 1 || second[0].Position != 1 {
			t.Errorf("positions in memory changed: %d and %d", first[0].Position, second[0].Position)
		}
	})
}

func TestMovesOfAModelOutsideItsGroupFail(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		list := createTasks(t, ctx, project(1), "a", "b", "c")
		if err := model.Delete(ctx, &list[1]); err != nil {
			t.Fatal(err)
		}
		moved := list[2]
		if err := model.Update(ctx, &moved, map[string]any{"project_id": 2}); err != nil {
			t.Fatal(err)
		}

		for name, err := range map[string]error{
			"deleted":            tasks.MoveToStart(ctx, &list[1]),
			"deleted other":      tasks.Swap(ctx, &list[0], &list[1]),
			"moved to a project": tasks.MoveOrderUp(ctx, &list[2]),
		} {
			if !errors.Is(err, sortable.ErrNotInGroup) {
				t.Errorf("%s: %v, want ErrNotInGroup", name, err)
			}
		}
		if list[0].Position != 1 {
			t.Errorf("a holds %d in memory, want 1", list[0].Position)
		}
	})
}

func TestMoveRollsBackWhenAListenerFails(t *testing.T) {
	failure := errors.New("listener failed")
	client := newClientWith(t, func(ctx context.Context, e itemsSorted) error { return failure })
	ctx := client.Context()
	list := createItems(t, ctx, "a", "b")

	err := items.MoveToStart(ctx, &list[1])

	if !errors.Is(err, failure) {
		t.Fatalf("MoveToStart() = %v, want the listener's error", err)
	}
	assertOrder(t, itemOrder(t, ctx), "a:1", "b:2")
	if list[1].OrderColumn != 2 {
		t.Errorf("b holds %d in memory, want 2", list[1].OrderColumn)
	}
}

func TestMovesNextToDuplicatesHandOutThePositionsAgain(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		list := []Note{{Board: "x", Rank: 1}, {Board: "x", Rank: 2}, {Board: "x", Rank: 2}, {Board: "x", Rank: 3}, {Board: "x", Rank: 4}}
		for i := range list {
			create(t, ctx, &list[i])
		}
		events := eventtest.New(client)

		// The run 2, 3, 4 has one position each, but another note at 2.
		if err := notes.MoveToEnd(ctx, &list[2]); err != nil {
			t.Fatal(err)
		}
		assertRanks(t, ctx, "x", 1, 2, 4, 2, 3)
		events.AssertDispatched(func(e sortable.Sorted[Note]) bool {
			return slices.Equal(e.Keys, []any{list[3].ID, list[4].ID, list[2].ID})
		})

		// The run 1, 2, 3 has one position each, but another note at 3.
		more := []Note{{Board: "y", Rank: 1}, {Board: "y", Rank: 2}, {Board: "y", Rank: 3}, {Board: "y", Rank: 3}}
		for i := range more {
			create(t, ctx, &more[i])
		}
		if err := notes.MoveToStart(ctx, &more[2]); err != nil {
			t.Fatal(err)
		}
		assertRanks(t, ctx, "y", 2, 3, 1, 3)

		// Only the notes whose rank changes are written.
		gaps := []Note{{Board: "z", Rank: 10}, {Board: "z", Rank: 20}, {Board: "z", Rank: 20}, {Board: "z", Rank: 40}}
		for i := range gaps {
			create(t, ctx, &gaps[i])
		}
		if err := notes.MoveToStart(ctx, &gaps[3]); err != nil {
			t.Fatal(err)
		}
		assertRanks(t, ctx, "z", 20, 20, 40, 10)
		events.AssertDispatched(func(e sortable.Sorted[Note]) bool {
			return slices.Equal(e.Keys, []any{gaps[3].ID, gaps[0].ID, gaps[2].ID})
		})
	})
}
