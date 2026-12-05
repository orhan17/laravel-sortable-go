package sortable_test

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
)

// BenchmarkLargeGroup moves models in a list of 10,000 items on a SQLite
// file, and on PostgreSQL, MySQL and MariaDB when their URLs are set:
//
//	go test -run '^$' -bench LargeGroup
func BenchmarkLargeGroup(b *testing.B) {
	const n = 10000
	urls := databases(b)
	for _, name := range slices.Sorted(maps.Keys(urls)) {
		b.Run(name, func(b *testing.B) {
			ctx := newClient(b, urls[name], laraveltest.Env(nil)).Context()
			if err := dropTables(ctx); err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = dropTables(context.WithoutCancel(ctx)) })
			if err := createTables(ctx); err != nil {
				b.Fatal(err)
			}
			now := time.Now()
			for start := 0; start < n; start += 500 {
				rows := make([]db.Values, 500)
				for i := range rows {
					p := start + i + 1
					rows[i] = db.Values{"name": fmt.Sprint(p), "order_column": p, "created_at": now, "updated_at": now}
				}
				if err := db.Table("items").Insert(ctx, rows...); err != nil {
					b.Fatal(err)
				}
			}
			first, err := model.Query[Item]().Scope(items.Ordered).First(ctx)
			if err != nil {
				b.Fatal(err)
			}
			middle, err := model.Query[Item]().WhereEq("order_column", n/2).First(ctx)
			if err != nil {
				b.Fatal(err)
			}
			ids, err := model.Query[Item]().Scope(items.OrderedDesc).Pluck[int64](ctx, "id")
			if err != nil {
				b.Fatal(err)
			}

			for _, bench := range []struct {
				name string
				run  func() error
			}{
				// Each pair moves the model there and back.
				{"MoveToEnd and MoveToStart", func() error {
					if err := items.MoveToEnd(ctx, &first); err != nil {
						return err
					}
					return items.MoveToStart(ctx, &first)
				}},
				{"MoveOrderUp and MoveOrderDown", func() error {
					if err := items.MoveOrderUp(ctx, &middle); err != nil {
						return err
					}
					return items.MoveOrderDown(ctx, &middle)
				}},
				{"Create", func() error {
					return model.Create(ctx, &Item{Name: "new"})
				}},
				{"SetNewOrder", func() error {
					slices.Reverse(ids)
					return items.SetNewOrder(ctx, ids)
				}},
			} {
				b.Run(bench.name, func(b *testing.B) {
					for b.Loop() {
						if err := bench.run(); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}
