package sortable_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/schema"

	sortable "github.com/orhan17/laravel-sortable-go"
)

func TestMigrationsCreateTheLockTableOnce(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		// The test application ran the migration already.
		for range 2 {
			if err := sortable.Migrations[0].Run(ctx); err != nil {
				t.Fatal(err)
			}
		}
		exists, err := schema.HasTable(ctx, sortable.LockTable)
		if err != nil || !exists {
			t.Fatalf("HasTable(%q) is %t, %v; want true", sortable.LockTable, exists, err)
		}
	})
}

func TestAWriteWithoutTheLockTableSaysHowToAddIt(t *testing.T) {
	eachConcurrentDatabase(t, func(t *testing.T, ctx context.Context) {
		if dialect := db.From(ctx).Dialect(); dialect != db.MySQL && dialect != db.MariaDB {
			t.Skip("only MySQL and MariaDB lock groups with the lock table")
		}
		list := createTasks(t, ctx, project(1), "a", "b")
		if err := schema.DropIfExists(ctx, sortable.LockTable); err != nil {
			t.Fatal(err)
		}

		for name, write := range map[string]func() error{
			"Create":    func() error { return model.Create(ctx, &Task{ProjectID: project(1), Code: "c"}) },
			"MoveToEnd": func() error { return tasks.MoveToEnd(ctx, &list[0]) },
		} {
			err := write()
			if !errors.Is(err, sortable.ErrNoLockTable) || !strings.Contains(err.Error(), "Migrations: append(migrations.All, sortable.Migrations...),") {
				t.Errorf("%s returned %v, want sortable.ErrNoLockTable with the line to add", name, err)
			}
		}
	})
}
