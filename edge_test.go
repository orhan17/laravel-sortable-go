package sortable_test

import (
	"errors"
	"slices"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	sortable "github.com/orhan17/laravel-sortable-go"
)

func TestRowsWithoutAPositionAreSkipped(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		// The NULL row comes first in a PostgreSQL DESC order and in a
		// SQLite and MySQL ASC order.
		for _, position := range []any{2, nil, 1, 3} {
			if err := db.Table("pins").Insert(ctx, db.Values{"position": position}); err != nil {
				t.Fatal(err)
			}
		}
		ids, err := model.Query[Pin]().OrderBy("id").Pluck[int64](ctx, "id")
		if err != nil {
			t.Fatal(err)
		}
		var pin Pin
		if highest, err := pins.HighestOrderNumber(ctx, &pin); err != nil || highest != 3 {
			t.Errorf("HighestOrderNumber() = %d, %v, want 3", highest, err)
		}
		if lowest, err := pins.LowestOrderNumber(ctx, &pin); err != nil || lowest != 1 {
			t.Errorf("LowestOrderNumber() = %d, %v, want 1", lowest, err)
		}

		create(t, ctx, &pin)
		if pin.Position != 4 {
			t.Errorf("the new pin took %d, want 4", pin.Position)
		}
		first, err := model.Query[Pin]().WhereEq("position", 1).First(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := pins.MoveToEnd(ctx, &first); err != nil {
			t.Fatal(err)
		}
		if err := pins.MoveOrderUp(ctx, &first); err != nil {
			t.Fatal(err)
		}
		if err := pins.MoveToStart(ctx, &first); err != nil {
			t.Fatal(err)
		}

		var nulls []int64
		if err := db.Table("pins").WhereNull("position").Select("id").GetInto(ctx, &nulls); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(nulls, ids[1:2]) {
			t.Fatalf("pins without a position: %v, want %v", nulls, ids[1:2])
		}
		order, err := model.Query[Pin]().WhereNotNull("position").Scope(pins.Ordered).Pluck[int64](ctx, "id")
		if err != nil {
			t.Fatal(err)
		}
		if want := []int64{ids[2], ids[0], ids[3], pin.ID}; !slices.Equal(order, want) {
			t.Errorf("order %v, want %v", order, want)
		}
		err = pins.MoveToEnd(ctx, &Pin{ID: nulls[0]})
		if !errors.Is(err, sortable.ErrNotInGroup) {
			t.Errorf("MoveToEnd() of a pin without a position = %v, want ErrNotInGroup", err)
		}
	})
}

func TestSetNewOrderChecksTheColumn(t *testing.T) {
	client := newClient(t, "sqlite::memory:", laraveltest.RefreshDatabase)
	ctx := client.Context()
	created := createItems(t, ctx, "a", "b")

	for _, column := range []string{"nope", "items.id", `users.id"; drop table items; --`, "name->x"} {
		err := items.SetNewOrder(ctx, []int64{created[1].ID, created[0].ID}, sortable.ByColumn(column))
		if !errors.Is(err, sortable.ErrUnknownColumn) {
			t.Errorf("ByColumn(%q): %v, want ErrUnknownColumn", column, err)
		}
	}
	err := items.SetNewOrder(ctx, []int64{}, sortable.ByColumn("nope"))
	if want := `sortable: unknown column: sortable_test.Item has no column "nope"`; err == nil || err.Error() != want {
		t.Errorf("Error() = %v, want %q", err, want)
	}
	assertOrder(t, itemOrder(t, ctx), "a:1", "b:2")
}

func TestPositionsOutOfRange(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		list := []Slot{{Shelf: "top"}, {Shelf: "top"}}
		create(t, ctx, &list[0], &list[1])
		ids := []int64{list[1].ID, list[0].ID}

		for _, start := range []int64{32767, -32769} {
			err := slots.SetNewOrder(ctx, ids, sortable.StartAt(start))
			if !errors.Is(err, sortable.ErrOutOfRange) {
				t.Errorf("StartAt(%d) = %v, want ErrOutOfRange", start, err)
			}
		}
		if err := slots.SetNewOrder(ctx, ids, sortable.StartAt(32766)); err != nil {
			t.Fatal(err)
		}

		var slot Slot
		err := model.Create(ctx, &Slot{Shelf: "top"})
		if !errors.Is(err, sortable.ErrOutOfRange) {
			t.Errorf("Create() after position 32767 = %v, want ErrOutOfRange", err)
		}
		slot.Shelf = "top"
		if err := slots.SetHighestOrderNumber(ctx, &slot); !errors.Is(err, sortable.ErrOutOfRange) || slot.Position != 0 {
			t.Errorf("SetHighestOrderNumber() = %v and %d, want ErrOutOfRange and 0", err, slot.Position)
		}
		if err := slots.SetNewOrder(ctx, ids, sortable.StartAt(-32768)); err != nil {
			t.Fatal(err)
		}
		if lowest, err := slots.LowestOrderNumber(ctx, &slot); err != nil || lowest != -32768 {
			t.Errorf("LowestOrderNumber() = %d, %v", lowest, err)
		}
	})
}

func TestStringKeys(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		list := []Label{{ID: "red"}, {ID: "green"}, {ID: "blue"}, {ID: "amber"}}
		for i := range list {
			create(t, ctx, &list[i])
		}
		order := func() []string {
			t.Helper()
			ids, err := model.Query[Label]().Scope(labels.Ordered).Pluck[string](ctx, "id")
			if err != nil {
				t.Fatal(err)
			}
			return ids
		}

		if err := labels.SetNewOrder(ctx, []string{"blue", "red", "amber", "green"}); err != nil {
			t.Fatal(err)
		}
		if got := order(); !slices.Equal(got, []string{"blue", "red", "amber", "green"}) {
			t.Errorf("order %v after SetNewOrder", got)
		}
		if err := labels.MoveToEnd(ctx, &list[0]); err != nil {
			t.Fatal(err)
		}
		if err := labels.Swap(ctx, &list[1], &list[2]); err != nil {
			t.Fatal(err)
		}
		if err := labels.MoveOrderUp(ctx, &list[3]); err != nil {
			t.Fatal(err)
		}
		if got := order(); !slices.Equal(got, []string{"amber", "green", "blue", "red"}) {
			t.Errorf("order %v after the moves", got)
		}
		if list[0].Position != 4 || list[3].Position != 1 {
			t.Errorf("positions in memory %d and %d, want 4 and 1", list[0].Position, list[3].Position)
		}
	})
}
