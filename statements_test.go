package sortable_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"

	sortable "github.com/orhan17/laravel-sortable-go"
)

// statements returns a client on an in-memory SQLite database and a
// function that returns the statements it ran since the last call, without
// transaction statements.
func statements(t *testing.T) (*laraveltest.Client, func() []string) {
	var mu sync.Mutex
	var ran []string
	client := laraveltest.New(t, laravel.Options{
		Drivers:    []db.Driver{sqlite.Driver},
		Migrations: []db.Migration{{Name: "0001_01_01_000000_create_sortable_tables", Run: createTables}},
		QueryListener: func(ctx context.Context, q db.ExecutedQuery) {
			mu.Lock()
			defer mu.Unlock()
			sql := strings.ToLower(q.SQL)
			for _, prefix := range []string{"begin", "commit", "rollback", "savepoint", "release"} {
				if strings.HasPrefix(sql, prefix) {
					return
				}
			}
			ran = append(ran, sql)
		},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}), laraveltest.RefreshDatabase)

	return client, func() []string {
		mu.Lock()
		defer mu.Unlock()
		got := ran
		ran = nil
		return got
	}
}

func updates(ran []string) []string {
	return slices.DeleteFunc(slices.Clone(ran), func(sql string) bool { return !strings.HasPrefix(sql, "update") })
}

func TestMovesReadOnlyKeysAndPositions(t *testing.T) {
	client, ran := statements(t)
	ctx := client.Context()
	list := createItems(t, ctx, "a", "b", "c", "d", "e")
	ran()

	if err := items.MoveAfter(ctx, &list[0], &list[2]); err != nil {
		t.Fatal(err)
	}
	if err := items.MoveOrderUp(ctx, &list[4]); err != nil {
		t.Fatal(err)
	}
	if err := items.Swap(ctx, &list[1], &list[3]); err != nil {
		t.Fatal(err)
	}
	if err := items.MoveOrderDown(ctx, &list[1]); err != nil {
		t.Fatal(err)
	}
	if err := items.MoveToEnd(ctx, &list[0]); err != nil {
		t.Fatal(err)
	}
	if err := items.MoveToStart(ctx, &list[0]); err != nil {
		t.Fatal(err)
	}
	if err := items.MoveBefore(ctx, &list[3], &list[0]); err != nil {
		t.Fatal(err)
	}

	// MoveOrderDown of the last model writes nothing.
	got := ran()
	if len(updates(got)) != 6 {
		t.Errorf("the moves ran %d updates, want 6", len(updates(got)))
	}
	for _, sql := range got {
		if strings.HasPrefix(sql, "select") && (strings.Contains(sql, "*") || strings.Contains(sql, `"name"`)) {
			t.Errorf("a move read more than keys and positions: %s", sql)
		}
	}
}

func TestRangeMovesShiftWithOneStatement(t *testing.T) {
	client, ran := statements(t)
	ctx := client.Context()
	list := createItems(t, ctx, "a", "b", "c", "d", "e")
	ran()

	if err := items.MoveToEnd(ctx, &list[1]); err != nil {
		t.Fatal(err)
	}
	if got := updates(ran()); len(got) != 1 || !strings.Contains(got[0], `else "order_column" - 1 end`) || !strings.Contains(got[0], "between") {
		t.Errorf("MoveToEnd ran %q, want one shift", got)
	}
	if err := items.MoveToStart(ctx, &list[1]); err != nil {
		t.Fatal(err)
	}
	if got := updates(ran()); len(got) != 1 || !strings.Contains(got[0], `else "order_column" + 1 end`) {
		t.Errorf("MoveToStart ran %q, want one shift", got)
	}
	assertOrder(t, itemOrder(t, ctx), "b:1", "a:2", "c:3", "d:4", "e:5")

	// With a gap, the positions are handed out again row by row.
	if err := items.SetNewOrder(ctx, []int64{list[4].ID}, sortable.StartAt(9)); err != nil {
		t.Fatal(err)
	}
	ran()
	if err := items.MoveToEnd(ctx, &list[2]); err != nil {
		t.Fatal(err)
	}
	if got := updates(ran()); len(got) != 1 || !strings.Contains(got[0], `case "id" when`) {
		t.Errorf("MoveToEnd over a gap ran %q, want one CASE", got)
	}
	assertOrder(t, itemOrder(t, ctx), "b:1", "a:2", "d:3", "e:4", "c:9")
}

func TestRangeMovesReadOnlyTheRowsInBetween(t *testing.T) {
	client, ran := statements(t)
	ctx := client.Context()
	list := createItems(t, ctx, "a", "b", "c", "d", "e")
	for name, move := range map[string]struct {
		run  func() error
		read string
	}{
		"MoveToEnd":   {func() error { return items.MoveToEnd(ctx, &list[1]) }, `"order_column" >= ?`},
		"MoveToStart": {func() error { return items.MoveToStart(ctx, &list[3]) }, `"order_column" <= ?`},
		"MoveAfter":   {func() error { return items.MoveAfter(ctx, &list[1], &list[3]) }, `"order_column" between ? and ?`},
		"MoveBefore":  {func() error { return items.MoveBefore(ctx, &list[3], &list[1]) }, `"order_column" between ? and ?`},
	} {
		ran()
		if err := move.run(); err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(ran(), func(sql string) bool {
			return strings.HasPrefix(sql, "select") && strings.Contains(sql, move.read)
		}) {
			t.Errorf("%s read no rows with %s", name, move.read)
		}
	}
}

func TestSetNewOrderWritesOneStatementPerChunk(t *testing.T) {
	client, ran := statements(t)
	ctx := client.Context()
	sortable.SetChunkSize(t, 2)
	list := createItems(t, ctx, "a", "b", "c", "d", "e")
	ran()

	if err := items.SetNewOrder(ctx, []int64{list[4].ID, list[3].ID, list[2].ID, list[1].ID, list[0].ID}); err != nil {
		t.Fatal(err)
	}

	if got := updates(ran()); len(got) != 3 {
		t.Errorf("SetNewOrder of 5 items in chunks of 2 ran %d updates, want 3", len(got))
	}
	assertOrder(t, itemOrder(t, ctx), "e:1", "d:2", "c:3", "b:4", "a:5")
}
