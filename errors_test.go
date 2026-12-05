package sortable_test

import (
	"context"
	"slices"
	"testing"

	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	sortable "github.com/orhan17/laravel-sortable-go"
)

func TestAGroupByAPlainColumnWithoutTimestamps(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		list := []Slot{{Shelf: "top"}, {Shelf: "top"}, {Shelf: "bottom"}, {Shelf: "top"}}
		for i := range list {
			create(t, ctx, &list[i])
		}
		if got := []int16{list[0].Position, list[1].Position, list[2].Position, list[3].Position}; !slices.Equal(got, []int16{1, 2, 1, 3}) {
			t.Fatalf("positions %v", got)
		}

		if err := slots.MoveToStart(ctx, &list[3]); err != nil {
			t.Fatal(err)
		}
		if err := slots.SetNewOrder(ctx, []int64{list[2].ID}, sortable.StartAt(5)); err != nil {
			t.Fatal(err)
		}

		stored, err := model.Query[Slot]().OrderBy("id").Pluck[int16](ctx, "position")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(stored, []int16{2, 3, 5, 1}) {
			t.Errorf("positions by ID %v, want [2 3 5 1]", stored)
		}
	})
}

// Ghost is a model whose table doesn't exist, so every query fails.
type Ghost struct {
	ID       int64  `json:"id"`
	Room     string `json:"room"`
	Position int64  `json:"position"`
}

var (
	ghosts        = sortable.New("position", func(g *Ghost) *int64 { return &g.Position })
	groupedGhosts = sortable.New("position", func(g *Ghost) *int64 { return &g.Position }).GroupBy("room")
)

func (g *Ghost) Creating(ctx context.Context) error {
	return ghosts.Creating(ctx, g)
}

func TestDatabaseErrorsReachTheCaller(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		a, b := Ghost{ID: 1}, Ghost{ID: 2}

		for _, sorter := range []*sortable.Sorter[Ghost, int64]{ghosts, groupedGhosts} {
			for name, run := range map[string]func(ctx context.Context) error{
				"Creating":    func(ctx context.Context) error { return sorter.Creating(ctx, &a) },
				"SetNewOrder": func(ctx context.Context) error { return sorter.SetNewOrder(ctx, []int64{1, 2}) },
				"MoveToStart": func(ctx context.Context) error { return sorter.MoveToStart(ctx, &a) },
				"Swap":        func(ctx context.Context) error { return sorter.Swap(ctx, &a, &b) },
				"HighestOrderNumber": func(ctx context.Context) error {
					_, err := sorter.HighestOrderNumber(ctx, &a)
					return err
				},
				"IsFirstInOrder": func(ctx context.Context) error {
					first, err := sorter.IsFirstInOrder(ctx, &a)
					if first {
						t.Error("IsFirstInOrder() = true with an error")
					}
					return err
				},
				"IsLastInOrder": func(ctx context.Context) error {
					last, err := sorter.IsLastInOrder(ctx, &a)
					if last {
						t.Error("IsLastInOrder() = true with an error")
					}
					return err
				},
			} {
				if err := run(ctx); err == nil {
					t.Errorf("%s() = nil without a table", name)
				}
			}
		}
		if a.Position != 0 || b.Position != 0 {
			t.Errorf("positions in memory changed to %d and %d", a.Position, b.Position)
		}
	})
}
