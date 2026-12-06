package sortable_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	sortable "github.com/orhan17/laravel-sortable-go"
)

func TestInsideACallersTransaction(t *testing.T) {
	eachConcurrentDatabase(t, func(t *testing.T, ctx context.Context) {
		list := createTasks(t, ctx, project(1), "a", "b", "c")
		other := createTasks(t, ctx, project(2), "x")

		err := db.Transaction(ctx, func(ctx context.Context) error {
			// A sorter error rolls back only the sorter's savepoint.
			if err := tasks.Swap(ctx, &list[0], &other[0]); !errors.Is(err, sortable.ErrDifferentGroups) {
				t.Errorf("Swap() = %v, want ErrDifferentGroups", err)
			}
			if err := tasks.MoveToEnd(ctx, &list[0]); err != nil {
				return err
			}
			if err := model.Create(ctx, &Task{ProjectID: project(1), Code: "d"}); err != nil {
				return err
			}
			if err := tasks.SetNewOrder(ctx, []int64{list[2].ID, list[1].ID}); err != nil {
				return err
			}
			return tasks.MoveToGroup(ctx, &other[0], func(t *Task) { t.ProjectID = project(1) })
		})
		if err != nil {
			t.Fatal(err)
		}
		assertOrder(t, taskOrder(t, ctx, project(1)), "c:1", "b:2", "a:3", "d:4", "x:5")

		// When the caller's transaction rolls back, so do the sorter's
		// writes, but the models in memory keep their new positions.
		failure := errors.New("rolled back")
		err = db.Transaction(ctx, func(ctx context.Context) error {
			if err := tasks.MoveToStart(ctx, &list[0]); err != nil {
				return err
			}
			return failure
		})
		if !errors.Is(err, failure) {
			t.Fatalf("Transaction() = %v", err)
		}
		assertOrder(t, taskOrder(t, ctx, project(1)), "c:1", "b:2", "a:3", "d:4", "x:5")
		if list[0].Position != 1 {
			t.Errorf("a holds %d in memory, want 1", list[0].Position)
		}
	})
}

func TestACallersTransactionReadsTheLatestPositions(t *testing.T) {
	for _, op := range []struct {
		name  string
		run   func(ctx context.Context, list []Task) error
		order []string
	}{
		{"MoveToEnd", func(ctx context.Context, l []Task) error { return tasks.MoveToEnd(ctx, &l[0]) },
			[]string{"d:1", "b:2", "c:3", "a:4"}},
		{"MoveToStart", func(ctx context.Context, l []Task) error { return tasks.MoveToStart(ctx, &l[2]) },
			[]string{"c:1", "d:2", "a:3", "b:4"}},
		{"MoveOrderUp", func(ctx context.Context, l []Task) error { return tasks.MoveOrderUp(ctx, &l[2]) },
			[]string{"d:1", "a:2", "c:3", "b:4"}},
		{"MoveAfter", func(ctx context.Context, l []Task) error { return tasks.MoveAfter(ctx, &l[0], &l[2]) },
			[]string{"d:1", "b:2", "c:3", "a:4"}},
		{"Swap", func(ctx context.Context, l []Task) error { return tasks.Swap(ctx, &l[0], &l[3]) },
			[]string{"a:1", "d:2", "b:3", "c:4"}},
		{"Create", func(ctx context.Context, l []Task) error {
			return model.Create(ctx, &Task{ProjectID: project(1), Code: "e"})
		}, []string{"d:1", "a:2", "b:3", "c:4", "w:5", "e:6"}},
		{"MoveToGroup", func(ctx context.Context, l []Task) error {
			return tasks.MoveToGroup(ctx, &l[1], func(t *Task) { t.ProjectID = project(2) })
		}, []string{"d:1", "a:2", "c:3"}},
	} {
		t.Run(op.name, func(t *testing.T) {
			eachConcurrentDatabase(t, func(t *testing.T, ctx context.Context) {
				if db.From(ctx).Dialect() == db.SQLite {
					t.Skip("a SQLite transaction holds the write lock from its start, so no other request writes in between")
				}
				list := createTasks(t, ctx, project(1), "a", "b", "c", "d")
				createTasks(t, ctx, project(2), "y")

				err := db.Transaction(ctx, func(txCtx context.Context) error {
					// A plain read starts the transaction's snapshot on
					// MySQL and MariaDB.
					if _, err := model.Query[Task]().Scope(tasks.InGroup(&list[0])).Get(txCtx); err != nil {
						return err
					}
					// Other requests move d to the start and create a task
					// in project 2, and commit.
					d := list[3]
					if err := tasks.MoveToStart(ctx, &d); err != nil {
						return err
					}
					if err := model.Create(ctx, &Task{ProjectID: project(2), Code: "z"}); err != nil {
						return err
					}
					// For a create, another one raises the highest
					// position, which the snapshot doesn't see.
					if op.name == "Create" {
						if err := model.Create(ctx, &Task{ProjectID: project(1), Code: "w"}); err != nil {
							return err
						}
					}
					return op.run(txCtx, list)
				})
				if db.From(ctx).Dialect() == db.MariaDB && snapshotConflict(err) {
					// MariaDB 11.6.2 and later abort a locking read of a
					// row that changed after the transaction's snapshot,
					// as the README says.
					return
				}
				if err != nil {
					t.Fatal(err)
				}

				assertOrder(t, taskOrder(t, ctx, project(1)), op.order...)
				want := []string{"y:1", "z:2"}
				if op.name == "MoveToGroup" {
					want = append(want, "b:3")
				}
				assertOrder(t, taskOrder(t, ctx, project(2)), want...)
			})
		})
	}
}

func TestWritesRunAgainAfterADeadlock(t *testing.T) {
	for _, write := range []struct {
		name string
		run  func(ctx context.Context, list []Task) error
		// order is the order of project 1 afterwards.
		order []string
	}{
		{"MoveToStart", func(ctx context.Context, l []Task) error { return tasks.MoveToStart(ctx, &l[2]) },
			[]string{"c:1", "b:2", "a:3"}},
		{"SetNewOrder", func(ctx context.Context, l []Task) error {
			return tasks.SetNewOrder(ctx, []int64{l[2].ID, l[1].ID})
		}, []string{"c:1", "b:2", "a:3"}},
		{"MoveToGroup", func(ctx context.Context, l []Task) error {
			return tasks.MoveToGroup(ctx, &l[1], func(t *Task) { t.ProjectID = project(3) })
		}, []string{"c:1", "a:2"}},
	} {
		t.Run(write.name, func(t *testing.T) {
			runs := deadlock(t, func(t *testing.T, ctx context.Context, list []Task) func() {
				if err := write.run(ctx, list); err != nil {
					t.Errorf("%s() = %v, want it to run again after the deadlock", write.name, err)
				}
				return func() { assertOrder(t, taskOrder(t, ctx, project(1)), write.order...) }
			})
			if runs >= 0 && runs != 3 {
				t.Errorf("the listener ran %d times, want 3: the aborted write, the other move and the write again", runs)
			}
		})
	}
}

func TestADeadlockInsideACallersTransactionReachesTheCaller(t *testing.T) {
	deadlock(t, func(t *testing.T, ctx context.Context, list []Task) func() {
		err := db.Transaction(ctx, func(ctx context.Context) error {
			return tasks.MoveToStart(ctx, &list[2])
		})
		if db.FailureOf(err) != db.Deadlock {
			t.Errorf("Transaction() = %v, want a deadlock", err)
		}
		return func() { assertOrder(t, taskOrder(t, ctx, project(1)), "b:1", "c:2", "a:3") }
	})
}

// deadlock runs write on PostgreSQL while another transaction holds a row
// that a listener of write's Sorted event writes, and then waits for the
// group lock that write holds. After the other transaction ends, it runs
// the check that write returns, and then returns how often the listener
// ran, or -1 without PostgreSQL. Project 1 holds a, b and c; the other
// transaction moves a to the end.
func deadlock(t *testing.T, write func(t *testing.T, ctx context.Context, list []Task) func()) int32 {
	var runs atomic.Int32
	runs.Store(-1)
	dispatched := make(chan struct{}, 3)
	var blocked atomic.Int64
	listener := laravel.ListenAtDispatch(func(ctx context.Context, e sortable.Sorted[Task]) error {
		runs.Add(1)
		dispatched <- struct{}{}
		_, err := model.Query[Task]().WhereEq("id", blocked.Load()).Update(ctx, db.Values{"code": "touched"})
		return err
	})
	eachConcurrentDatabase(t, func(t *testing.T, ctx context.Context) {
		if db.From(ctx).Dialect() != db.Postgres {
			t.Skip("PostgreSQL aborts the transaction that waited first, which is the write; other databases may abort the other one")
		}
		list := createTasks(t, ctx, project(1), "a", "b", "c")
		row := createTasks(t, ctx, project(2), "x")[0]
		blocked.Store(row.ID)
		runs.Store(0)

		locked, other := make(chan struct{}), make(chan error)
		go func() {
			other <- db.Transaction(ctx, func(ctx context.Context) error {
				if _, err := model.Query[Task]().WhereEq("id", row.ID).Update(ctx, db.Values{"code": "held"}); err != nil {
					return err
				}
				close(locked)
				<-dispatched
				// Let the write wait for the row, then wait for the
				// write's group lock: a deadlock.
				time.Sleep(200 * time.Millisecond)
				a := list[0]
				return tasks.MoveToEnd(ctx, &a)
			})
		}()
		receive(t, locked)

		check := write(t, ctx, list)
		if err := receive(t, other); err != nil {
			t.Fatal(err)
		}
		check()
	}, listener)

	return runs.Load()
}

func TestSortedListenersRunAfterTheCommit(t *testing.T) {
	var runs atomic.Int32
	client := newClient(t, "sqlite::memory:", laraveltest.RefreshDatabase, laravel.Listen(func(ctx context.Context, e itemsSorted) error {
		runs.Add(1)
		return nil
	}))
	ctx := client.Context()
	list := createItems(t, ctx, "a", "b")

	err := db.Transaction(ctx, func(ctx context.Context) error {
		if err := items.MoveToEnd(ctx, &list[0]); err != nil {
			return err
		}
		if n := runs.Load(); n != 0 {
			t.Errorf("the listener ran %d times before the commit", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := runs.Load(); n != 1 {
		t.Errorf("the listener ran %d times after the commit, want 1", n)
	}

	failure := errors.New("rolled back")
	err = db.Transaction(ctx, func(ctx context.Context) error {
		if err := items.MoveToEnd(ctx, &list[1]); err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if n := runs.Load(); n != 1 {
		t.Errorf("the listener ran %d times after a rollback, want still 1", n)
	}
}

// snapshotConflict reports whether err is MariaDB's error 1020, "Record has
// changed since last read", which innodb_snapshot_isolation gives a locking
// read of a row that changed after the transaction's snapshot.
func snapshotConflict(err error) bool {
	return err != nil && strings.Contains(err.Error(), "Error 1020 (HY000)")
}
