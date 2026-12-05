package sortable_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"go.laravel.com/eventtest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	sortable "github.com/orhan17/laravel-sortable-go"
)

type itemsSorted = sortable.Sorted[Item]

func TestSetNewOrder(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		created := createItems(t, ctx, "a", "b", "c")
		events := eventtest.New(client)

		ids := []int64{created[2].ID, created[0].ID, created[1].ID}
		if err := items.SetNewOrder(ctx, ids); err != nil {
			t.Fatal(err)
		}

		assertOrder(t, itemOrder(t, ctx), "c:1", "a:2", "b:3")
		events.AssertDispatchedTimes[itemsSorted](1)
		events.AssertDispatched(func(e itemsSorted) bool {
			return slices.Equal(e.Keys, []any{ids[0], ids[1], ids[2]})
		})
	})
}

func TestSetNewOrderStartAt(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		created := createItems(t, ctx, "a", "b", "c")

		if err := items.SetNewOrder(ctx, []int64{created[2].ID, created[0].ID, created[1].ID}, sortable.StartAt(0)); err != nil {
			t.Fatal(err)
		}
		assertOrder(t, itemOrder(t, ctx), "c:0", "a:1", "b:2")

		if err := items.SetNewOrder(ctx, []int64{created[1].ID, created[0].ID}, sortable.StartAt(-5)); err != nil {
			t.Fatal(err)
		}
		assertOrder(t, itemOrder(t, ctx), "b:-5", "a:-4", "c:0")
	})
}

func TestSetNewOrderByColumn(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		createTasks(t, ctx, project(1), "a", "b", "c")
		createTasks(t, ctx, project(2), "a")
		events := eventtest.New(client)

		if err := tasks.SetNewOrder(ctx, []string{"c", "a"}, sortable.ByColumn("code"), sortable.StartAt(3)); err != nil {
			t.Fatal(err)
		}

		// Like the Laravel package, the column names models across groups.
		assertOrder(t, taskOrder(t, ctx, project(1)), "b:2", "c:3", "a:4")
		assertOrder(t, taskOrder(t, ctx, project(2)), "a:4")
		events.AssertDispatched(func(e sortable.Sorted[Task]) bool {
			return slices.Equal(e.Keys, []any{"c", "a"})
		})
	})
}

func TestSetNewOrderWhere(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		createTasks(t, ctx, project(1), "a", "b")
		createTasks(t, ctx, project(2), "a", "b")

		inProject := func(q *model.Builder[Task]) *model.Builder[Task] {
			return q.WhereEq("project_id", 2)
		}
		if err := tasks.SetNewOrder(ctx, []string{"b", "a"}, sortable.ByColumn("code"), sortable.Where(inProject)); err != nil {
			t.Fatal(err)
		}

		assertOrder(t, taskOrder(t, ctx, project(1)), "a:1", "b:2")
		assertOrder(t, taskOrder(t, ctx, project(2)), "b:1", "a:2")
	})
}

func TestSetNewOrderRefusesAScopeOfAnotherModel(t *testing.T) {
	client := newClient(t, "sqlite::memory:", laraveltest.RefreshDatabase)
	ctx := client.Context()
	created := createItems(t, ctx, "a", "b")

	err := items.SetNewOrder(ctx, []int64{created[1].ID, created[0].ID}, sortable.Where(func(q *model.Builder[Task]) *model.Builder[Task] { return q }))

	var scopeErr *sortable.ScopeTypeError
	if !errors.As(err, &scopeErr) {
		t.Fatalf("SetNewOrder() = %v, want a *ScopeTypeError", err)
	}
	if want := "sortable: Where needs a func(*model.Builder[github.com/orhan17/laravel-sortable-go_test.Item]) *model.Builder[github.com/orhan17/laravel-sortable-go_test.Item], not a func(*model.Builder[github.com/orhan17/laravel-sortable-go_test.Task]) *model.Builder[github.com/orhan17/laravel-sortable-go_test.Task]"; err.Error() != want {
		t.Errorf("Error() = %q", err)
	}
	assertOrder(t, itemOrder(t, ctx), "a:1", "b:2")
}

func TestSetNewOrderRefusesAModelListedTwice(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		created := createItems(t, ctx, "a", "b", "c")
		events := eventtest.New(client)

		err := items.SetNewOrder(ctx, []int64{created[2].ID, created[1].ID, created[2].ID})

		var duplicate *sortable.DuplicateKeyError
		if !errors.As(err, &duplicate) || duplicate.Key != created[2].ID {
			t.Fatalf("SetNewOrder() = %v, want a *DuplicateKeyError for %d", err, created[2].ID)
		}
		if want := fmt.Sprintf("sortable: the new order lists %d twice", created[2].ID); err.Error() != want {
			t.Errorf("Error() = %q, want %q", err, want)
		}
		assertOrder(t, itemOrder(t, ctx), "a:1", "b:2", "c:3")
		events.AssertNotDispatched[itemsSorted]()
	})
}

func TestSetNewOrderOfNothing(t *testing.T) {
	client := newClient(t, "sqlite::memory:", laraveltest.RefreshDatabase)
	ctx := client.Context()
	createItems(t, ctx, "a")
	events := eventtest.New(client)

	if err := items.SetNewOrder(ctx, []int64{}); err != nil {
		t.Fatal(err)
	}

	events.AssertNotDispatched[itemsSorted]()
}

func TestSetNewOrderSkipsUnknownIDs(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		created := createItems(t, ctx, "a", "b")

		if err := items.SetNewOrder(ctx, []int64{999, created[1].ID, created[0].ID}); err != nil {
			t.Fatal(err)
		}

		assertOrder(t, itemOrder(t, ctx), "b:2", "a:3")
	})
}

func TestSetNewOrderWritesInChunks(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		sortable.SetChunkSize(t, 2)
		ctx := client.Context()
		createTasks(t, ctx, project(1), "a", "b", "c")
		createTasks(t, ctx, project(2), "d", "e")

		if err := tasks.SetNewOrder(ctx, []string{"e", "c", "a", "d", "b"}, sortable.ByColumn("code")); err != nil {
			t.Fatal(err)
		}

		assertOrder(t, taskOrder(t, ctx, project(1)), "c:2", "a:3", "b:5")
		assertOrder(t, taskOrder(t, ctx, project(2)), "e:1", "d:4")
	})
}

func TestSetNewOrderTouchesUpdatedAt(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		created := createItems(t, ctx, "a", "b")
		client.Travel(time.Hour)

		if err := items.SetNewOrder(ctx, []int64{created[1].ID, created[0].ID}); err != nil {
			t.Fatal(err)
		}

		for _, item := range created {
			stored, err := model.Fresh(ctx, &item)
			if err != nil {
				t.Fatal(err)
			}
			if !stored.UpdatedAt.After(item.UpdatedAt) {
				t.Errorf("%s: updated_at %v, was %v", item.Name, stored.UpdatedAt, item.UpdatedAt)
			}
		}
	})
}

func TestIgnoreTimestampsKeepsUpdatedAt(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		created := []Note{{Board: "x", Rank: 1}, {Board: "x", Rank: 2}}
		create(t, ctx, &created[0], &created[1])
		client.Travel(time.Hour)

		if err := notes.SetNewOrder(ctx, []int64{created[1].ID, created[0].ID}); err != nil {
			t.Fatal(err)
		}
		if err := notes.MoveToEnd(ctx, &created[1]); err != nil {
			t.Fatal(err)
		}

		for _, note := range created {
			stored, err := model.Fresh(ctx, &note)
			if err != nil {
				t.Fatal(err)
			}
			if !stored.UpdatedAt.Equal(note.UpdatedAt) {
				t.Errorf("updated_at %v, was %v", stored.UpdatedAt, note.UpdatedAt)
			}
		}
		assertRanks(t, ctx, "x", 1, 2)
	})
}

func TestSetNewOrderRollsBackWhenAListenerFails(t *testing.T) {
	failure := errors.New("listener failed")
	client := newClientWith(t, func(ctx context.Context, e itemsSorted) error { return failure })
	ctx := client.Context()
	created := createItems(t, ctx, "a", "b")

	err := items.SetNewOrder(ctx, []int64{created[1].ID, created[0].ID})

	if !errors.Is(err, failure) {
		t.Fatalf("SetNewOrder() = %v, want the listener's error", err)
	}
	assertOrder(t, itemOrder(t, ctx), "a:1", "b:2")
}

// assertRanks checks the notes of a board's list, by ID.
func assertRanks(t testing.TB, ctx context.Context, board string, want ...Rank) {
	t.Helper()

	got, err := model.Query[Note]().WhereEq("board", board).WhereEq("archived", false).OrderBy("id").Pluck[Rank](ctx, "rank")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("ranks by ID %v, want %v", got, want)
	}
}
