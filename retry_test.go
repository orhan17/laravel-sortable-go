package sortable_test

import (
	"context"
	"errors"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/model"

	sortable "github.com/orhan17/laravel-sortable-go"
)

func TestTransactionWithAttemptsRunsAnAbortedTransactionAgain(t *testing.T) {
	eachConcurrentDatabase(t, func(t *testing.T, ctx context.Context) {
		cases := []struct {
			name string
			err  error
			runs int
		}{
			{"deadlock", &db.QueryError{Err: errors.New("deadlock"), Failure: db.Deadlock}, 3},
			{"lock timeout", &db.QueryError{Err: errors.New("lock timeout"), Failure: db.LockTimeout}, 3},
			// Error 1020 is MariaDB's snapshot conflict; no other
			// database has the code.
			{"error 1020", &db.QueryError{Err: errors.New("record has changed"), Code: "1020"}, 3},
			{"other query error", &db.QueryError{Err: errors.New("syntax"), Code: "1064"}, 1},
			{"wrapped deadlock", errors.Join(errors.New("context"), &db.QueryError{Err: errors.New("deadlock"), Failure: db.Deadlock}), 3},
			{"plain error", errors.New("plain"), 1},
		}
		for _, c := range cases {
			runs := 0
			err := sortable.TransactionWithAttempts(ctx, 3, func(ctx context.Context) error {
				runs++
				return c.err
			})
			if !errors.Is(err, c.err) && err != c.err {
				t.Errorf("%s: error %v, want %v", c.name, err, c.err)
			}
			if runs != c.runs {
				t.Errorf("%s: ran %d times, want %d", c.name, runs, c.runs)
			}
		}

		// Inside a transaction of the caller, only the caller's
		// transaction can run again.
		runs := 0
		deadlock := &db.QueryError{Err: errors.New("deadlock"), Failure: db.Deadlock}
		err := db.Transaction(ctx, func(ctx context.Context) error {
			return sortable.TransactionWithAttempts(ctx, 3, func(ctx context.Context) error {
				runs++
				return deadlock
			})
		})
		if !errors.Is(err, deadlock) || runs != 1 {
			t.Errorf("inside a transaction: ran %d times with %v, want once with the deadlock", runs, err)
		}

		// A done context stops the attempts.
		canceled, cancel := context.WithCancel(ctx)
		runs = 0
		err = sortable.TransactionWithAttempts(canceled, 3, func(ctx context.Context) error {
			runs++
			cancel()
			return deadlock
		})
		if !errors.Is(err, deadlock) || runs != 1 {
			t.Errorf("canceled: ran %d times with %v, want once with the deadlock", runs, err)
		}
	})
}

func TestTransactionWithAttemptsRunsASnapshotConflictAgain(t *testing.T) {
	eachConcurrentDatabase(t, func(t *testing.T, ctx context.Context) {
		list := createTasks(t, ctx, project(1), "a", "b")
		dialect := db.From(ctx).Dialect()

		runs := 0
		err := sortable.TransactionWithAttempts(ctx, 3, func(txCtx context.Context) error {
			runs++
			// A plain read starts the transaction's snapshot on MySQL and
			// MariaDB.
			if _, err := model.Query[Task]().Where("project_id", "=", 1).Get(txCtx); err != nil {
				return err
			}
			// Another request moves a after the snapshot, on the first run
			// only. SQLite's transactions hold the write lock from their
			// start, so there the request would wait for this one.
			if runs == 1 && dialect != db.SQLite {
				a := list[0]
				if err := tasks.MoveToEnd(ctx, &a); err != nil {
					return err
				}
			}
			// On MariaDB, the sorter's locking reads of the group then
			// fail with error 1020, which rolls back the whole
			// transaction; the next run starts a new snapshot.
			b := list[1]
			return tasks.MoveToEnd(txCtx, &b)
		})
		if err != nil {
			t.Fatal(err)
		}
		want := 1
		if dialect == db.MariaDB {
			want = 2
		}
		if runs != want {
			t.Errorf("ran %d times, want %d", runs, want)
		}
		assertOrder(t, taskOrder(t, ctx, project(1)), "a:1", "b:2")
	})
}
