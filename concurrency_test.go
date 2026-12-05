package sortable_test

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	sortable "github.com/orhan17/laravel-sortable-go"
)

// These tests run requests at once on a SQLite file, and on PostgreSQL,
// MySQL and MariaDB when their URLs are set (see databases). They drop and
// create the items, tasks and notes tables in those databases, so point the
// URLs at databases for tests only.

// eachConcurrentDatabase runs test on every database with fresh tables and
// without a test transaction, which would run the requests one statement at
// a time.
func eachConcurrentDatabase(t *testing.T, test func(t *testing.T, ctx context.Context), listeners ...laravel.Listener) {
	t.Helper()

	urls := databases(t)
	for _, name := range slices.Sorted(maps.Keys(urls)) {
		t.Run(name, func(t *testing.T) {
			client := newClient(t, urls[name], laraveltest.Env(nil), listeners...)
			ctx := client.Context()
			if err := dropTables(ctx); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := dropTables(context.WithoutCancel(ctx)); err != nil {
					t.Error(err)
				}
			})
			if err := createTables(ctx); err != nil {
				t.Fatal(err)
			}
			test(t, ctx)
		})
	}
}

// atOnce runs n requests at once and fails the test on any error.
func atOnce(t *testing.T, n int, request func(i int) error) {
	t.Helper()

	errs := make([]error, n)
	var start, done sync.WaitGroup
	start.Add(1)
	for i := range n {
		done.Go(func() {
			start.Wait()
			errs[i] = request(i)
		})
	}
	start.Done()
	done.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("request %d: %v", i, err)
		}
	}
}

// createTask creates a task the way the README suggests for MySQL: in a
// transaction that runs again when the database aborts it for a deadlock.
func createTask(ctx context.Context, task *Task) error {
	return db.TransactionWithAttempts(ctx, 10, func(ctx context.Context) error {
		created := *task
		if err := model.Create(ctx, &created); err != nil {
			return err
		}
		*task = created

		return nil
	})
}

// positions returns the stored positions of a project's tasks, lowest
// first.
func positions(t *testing.T, ctx context.Context, projectID *int64) []int64 {
	t.Helper()

	stored, err := model.Query[Task]().Scope(tasks.InGroup(&Task{ProjectID: projectID})).Scope(tasks.Ordered).Pluck[int64](ctx, "position")
	if err != nil {
		t.Fatal(err)
	}

	return stored
}

// assertWhole checks that the positions are 1 to n.
func assertWhole(t *testing.T, got []int64, n int) {
	t.Helper()

	want := make([]int64, n)
	for i := range want {
		want[i] = int64(i + 1)
	}
	if !slices.Equal(got, want) {
		t.Errorf("positions %v, want 1 to %d", got, n)
	}
}

func TestCreatesAtOnceTakeOnePositionEach(t *testing.T) {
	eachConcurrentDatabase(t, func(t *testing.T, ctx context.Context) {
		createTasks(t, ctx, project(1), "a", "b")
		const n = 12

		atOnce(t, 2*n, func(i int) error {
			// Half of the tasks go to a project that has none yet.
			projectID := project(1 + int64(i%2))
			return createTask(ctx, &Task{ProjectID: projectID, Code: fmt.Sprint(i)})
		})

		assertWhole(t, positions(t, ctx, project(1)), n+2)
		assertWhole(t, positions(t, ctx, project(2)), n)
	})
}

func TestMovesAndCreatesAtOnceKeepTheListWhole(t *testing.T) {
	// SetNewOrder isn't among the moves: a list without the new tasks
	// would give them positions twice, as in the Laravel package.
	movesAtOnce(t, 7, 4)
}

func TestMovesAndNewOrdersAtOnceKeepTheListWhole(t *testing.T) {
	movesAtOnce(t, 8, 0)
}

// movesAtOnce runs 16 requests at once that each make 6 random moves of
// the first kinds of moves: MoveToStart, MoveToEnd, MoveOrderUp,
// MoveOrderDown, MoveAfter, MoveBefore, Swap and SetNewOrder. The first
// creates requests then create a task too.
func movesAtOnce(t *testing.T, kinds, creates int) {
	eachConcurrentDatabase(t, func(t *testing.T, ctx context.Context) {
		list := createTasks(t, ctx, project(1), "a", "b", "c", "d", "e", "f", "g", "h")
		createTasks(t, ctx, project(2), "x", "y", "z")

		atOnce(t, 16, func(i int) error {
			// Every request works on its own copies, loaded before the
			// others moved anything.
			own := slices.Clone(list)
			random := rand.New(rand.NewPCG(uint64(i), 7))
			for range 6 {
				m, other := &own[random.IntN(len(own))], &own[random.IntN(len(own))]
				var err error
				switch random.IntN(kinds) {
				case 0:
					err = tasks.MoveToStart(ctx, m)
				case 1:
					err = tasks.MoveToEnd(ctx, m)
				case 2:
					err = tasks.MoveOrderUp(ctx, m)
				case 3:
					err = tasks.MoveOrderDown(ctx, m)
				case 4:
					err = tasks.MoveAfter(ctx, m, other)
				case 5:
					err = tasks.MoveBefore(ctx, m, other)
				case 6:
					err = tasks.Swap(ctx, m, other)
				default:
					ids := make([]int64, len(own))
					for j, p := range random.Perm(len(own)) {
						ids[j] = own[p].ID
					}
					err = tasks.SetNewOrder(ctx, ids)
				}
				if err != nil {
					return fmt.Errorf("moving %s: %w", m.Code, err)
				}
			}
			if i < creates {
				return createTask(ctx, &Task{ProjectID: project(1), Code: fmt.Sprint("new", i)})
			}

			return nil
		})

		assertWhole(t, positions(t, ctx, project(1)), len(list)+creates)
		assertWhole(t, positions(t, ctx, project(2)), 3)
	})
}

func TestACreateWaitsForANewOrder(t *testing.T) {
	// The listener holds the new order's transaction open after its write.
	written, release := make(chan struct{}), make(chan struct{})
	hold := laravel.ListenAtDispatch(func(ctx context.Context, e sortable.Sorted[Task]) error {
		written <- struct{}{}
		<-release
		return nil
	})
	eachConcurrentDatabase(t, func(t *testing.T, ctx context.Context) {
		list := createTasks(t, ctx, project(1), "a", "b", "c", "d")
		reversed := []int64{list[3].ID, list[2].ID, list[1].ID, list[0].ID}

		ordered := make(chan error)
		go func() { ordered <- tasks.SetNewOrder(ctx, reversed) }()
		<-written
		created := make(chan error)
		task := Task{ProjectID: project(1), Code: "new"}
		go func() { created <- model.Create(ctx, &task) }()
		// Give the create time to read the highest position: without the
		// group lock, PostgreSQL would wait for the lock of task d, then
		// read d at its new position 1.
		time.Sleep(300 * time.Millisecond)
		release <- struct{}{}

		if err := <-ordered; err != nil {
			t.Fatal(err)
		}
		if err := <-created; err != nil {
			t.Fatal(err)
		}
		if task.Position != 5 {
			t.Errorf("the new task took %d, want 5", task.Position)
		}
		assertWhole(t, positions(t, ctx, project(1)), 5)
	}, hold)
}

func TestNewOrdersAtOnceDontMix(t *testing.T) {
	eachConcurrentDatabase(t, func(t *testing.T, ctx context.Context) {
		created := createItems(t, ctx, "a", "b", "c", "d", "e", "f")
		const requests = 10
		orders := make([][]int64, requests)
		for i := range orders {
			random := rand.New(rand.NewPCG(uint64(i), 3))
			for _, p := range random.Perm(len(created)) {
				orders[i] = append(orders[i], created[p].ID)
			}
		}

		atOnce(t, requests, func(i int) error {
			return items.SetNewOrder(ctx, orders[i], sortable.StartAt(1))
		})

		got, err := model.Query[Item]().Scope(items.Ordered).Pluck[int64](ctx, "id")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(orders, func(order []int64) bool { return slices.Equal(order, got) }) {
			t.Errorf("order %v is none of the orders %v", got, orders)
		}
		assertOrder(t, positionsOfItems(t, ctx), "1", "2", "3", "4", "5", "6")
	})
}

func positionsOfItems(t *testing.T, ctx context.Context) []string {
	t.Helper()

	stored, err := model.Query[Item]().Scope(items.Ordered).Pluck[int64](ctx, "order_column")
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(stored))
	for i, p := range stored {
		out[i] = fmt.Sprint(p)
	}

	return out
}
