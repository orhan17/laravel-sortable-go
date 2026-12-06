package sortable_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/eventtest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	sortable "github.com/orhan17/laravel-sortable-go"
)

func ticketPositions(t *testing.T, ctx context.Context, projectID int64) []int64 {
	t.Helper()

	stored, err := model.Query[Ticket]().WhereEq("project_id", projectID).Scope(tickets.Ordered).Pluck[int64](ctx, "position")
	if err != nil {
		t.Fatal(err)
	}

	return stored
}

func TestAGroupThatBindsAPointerIsOneGroup(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		list := make([]Ticket, 4)
		for i := range list {
			// Each ticket has its own pointer to the same project.
			list[i] = Ticket{ProjectID: project(1)}
			create(t, ctx, &list[i])
		}
		other := Ticket{ProjectID: project(2)}
		create(t, ctx, &other)

		if err := tickets.Swap(ctx, &list[0], &list[3]); err != nil {
			t.Fatal(err)
		}
		if err := tickets.MoveAfter(ctx, &list[1], &list[2]); err != nil {
			t.Fatal(err)
		}
		if err := tickets.MoveBefore(ctx, &list[1], &other); !errors.Is(err, sortable.ErrDifferentGroups) {
			t.Errorf("MoveBefore() into another project = %v, want ErrDifferentGroups", err)
		}

		got := make([]int64, len(list))
		for i := range list {
			stored, err := model.Fresh(ctx, &list[i])
			if err != nil {
				t.Fatal(err)
			}
			got[i] = stored.Position
		}
		if !slices.Equal(got, []int64{4, 3, 2, 1}) {
			t.Errorf("positions %v, want [4 3 2 1]", got)
		}
		if other.Position != 1 {
			t.Errorf("the other project's ticket took %d, want 1", other.Position)
		}
	})
}

func TestCreatesAtOnceInAGroupThatBindsAPointer(t *testing.T) {
	eachConcurrentDatabase(t, func(t *testing.T, ctx context.Context) {
		const n = 16

		atOnce(t, n, func(i int) error {
			return model.Create(ctx, &Ticket{ProjectID: project(1)})
		})

		assertWhole(t, ticketPositions(t, ctx, 1), n)
	})
}

func TestAGroupByATimeComparesInstants(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		day := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
		baku := time.FixedZone("Baku", 4*60*60)
		utc := Shift{Day: day}
		local := Shift{Day: day.In(baku)}
		create(t, ctx, &utc, &local)
		// A time read from the clock carries a monotonic reading and more
		// digits than the database keeps.
		now := time.Now()
		fresh := Shift{Day: now}
		create(t, ctx, &fresh)
		later := Shift{Day: now.In(baku)}
		create(t, ctx, &later)

		if utc.Position != 1 || local.Position != 2 || fresh.Position != 1 || later.Position != 2 {
			t.Errorf("positions %d %d, %d %d, want 1 2, 1 2", utc.Position, local.Position, fresh.Position, later.Position)
		}
		if err := shifts.Swap(ctx, &utc, &local); err != nil {
			t.Fatal(err)
		}
		if err := shifts.MoveAfter(ctx, &later, &fresh); err != nil {
			t.Fatal(err)
		}
		stored, err := model.Fresh(ctx, &utc)
		if err != nil {
			t.Fatal(err)
		}
		if stored.Position != 2 {
			t.Errorf("the swapped shift holds %d, want 2", stored.Position)
		}
		if err := shifts.MoveToEnd(ctx, &stored); err != nil {
			t.Fatal(err)
		}
	})
}

// Board is a group value that the database receives as text.
type Board struct{ name string }

func (b Board) MarshalText() ([]byte, error) { return []byte(b.name), nil }

func (b *Board) UnmarshalText(text []byte) error {
	b.name = string(text)
	return nil
}

// BoardName is a named string type.
type BoardName string

// Opaque is a group value that a database can't bind.
type Opaque struct{ name string }

func TestAGroupComparesTheValuesTheDatabaseReceives(t *testing.T) {
	byText := sortable.New("rank", func(n *Note) *Rank { return &n.Rank }, sortable.SortWhenCreating(false)).
		Group(func(q *model.Builder[Note], n *Note) *model.Builder[Note] {
			// A pointer to a value with a MarshalText method.
			return q.WhereEq("board", &Board{n.Board})
		})
	byValuer := sortable.New("rank", func(n *Note) *Rank { return &n.Rank }, sortable.SortWhenCreating(false)).
		Group(func(q *model.Builder[Note], n *Note) *model.Builder[Note] {
			return q.WhereEq("board", sql.NullString{String: n.Board, Valid: true})
		})
	byNamedType := sortable.New("rank", func(n *Note) *Rank { return &n.Rank }, sortable.SortWhenCreating(false)).
		Group(func(q *model.Builder[Note], n *Note) *model.Builder[Note] {
			return q.WhereEq("board", BoardName(n.Board))
		})
	opaque := sortable.New("rank", func(n *Note) *Rank { return &n.Rank }, sortable.SortWhenCreating(false)).
		Group(func(q *model.Builder[Note], n *Note) *model.Builder[Note] {
			return q.WhereEq("board", Opaque{n.Board})
		})
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		a, b := Note{Board: "x", Rank: 1}, Note{Board: "x", Rank: 2}
		create(t, ctx, &a, &b)

		for _, sorter := range []*sortable.Sorter[Note, Rank]{byText, byValuer, byNamedType} {
			if err := sorter.Swap(ctx, &a, &b); err != nil {
				t.Fatal(err)
			}
		}
		if a.Rank != 2 || b.Rank != 1 {
			t.Errorf("ranks %d and %d, want 2 and 1", a.Rank, b.Rank)
		}
		if err := opaque.Swap(ctx, &a, &b); err == nil || !errStartsWith(err, "sortable: a group can't bind a sortable_test.Opaque value") {
			t.Errorf("Swap() with a value a database can't bind = %v", err)
		}
	})
}

func errStartsWith(err error, prefix string) bool {
	return len(err.Error()) >= len(prefix) && err.Error()[:len(prefix)] == prefix
}

func TestMoveToGroup(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		first := createTasks(t, ctx, project(1), "a", "b", "c")
		second := createTasks(t, ctx, project(2), "x", "y")
		client.Travel(time.Hour)
		events := eventtest.New(client)

		if err := tasks.MoveToGroup(ctx, &first[0], func(t *Task) { t.ProjectID = project(2) }); err != nil {
			t.Fatal(err)
		}

		assertOrder(t, taskOrder(t, ctx, project(1)), "b:1", "c:2")
		assertOrder(t, taskOrder(t, ctx, project(2)), "x:1", "y:2", "a:3")
		if *first[0].ProjectID != 2 || first[0].Position != 3 {
			t.Errorf("a holds project %d at %d in memory, want 2 at 3", *first[0].ProjectID, first[0].Position)
		}
		if !first[0].UpdatedAt.After(second[0].UpdatedAt) {
			t.Errorf("a's updated_at %v didn't change", first[0].UpdatedAt)
		}
		events.AssertDispatched(func(e sortable.Sorted[Task]) bool {
			return slices.Equal(e.Keys, []any{first[0].ID, first[1].ID, first[2].ID})
		})
		events.AssertDispatched(func(e model.Updated[Task]) bool {
			return e.Model.ID == first[0].ID
		})

		// To a group of its own, and back.
		if err := tasks.MoveToGroup(ctx, &first[2], func(t *Task) { t.ProjectID = nil }); err != nil {
			t.Fatal(err)
		}
		assertOrder(t, taskOrder(t, ctx, nil), "c:1")
		if err := tasks.MoveToGroup(ctx, &first[2], func(t *Task) { t.ProjectID = project(1) }); err != nil {
			t.Fatal(err)
		}
		assertOrder(t, taskOrder(t, ctx, project(1)), "b:1", "c:2")
	})
}

func TestMoveToGroupWithinTheGroupOnlyUpdates(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		list := createTasks(t, ctx, project(1), "a", "b")
		events := eventtest.New(client)

		if err := tasks.MoveToGroup(ctx, &list[0], func(t *Task) { t.Code = "A"; t.Position = 9 }); err != nil {
			t.Fatal(err)
		}
		if err := tasks.MoveToGroup(ctx, &list[1], func(t *Task) {}); err != nil {
			t.Fatal(err)
		}

		assertOrder(t, taskOrder(t, ctx, project(1)), "A:1", "b:2")
		if list[0].Code != "A" || list[0].Position != 1 {
			t.Errorf("a is %s at %d in memory", list[0].Code, list[0].Position)
		}
		events.AssertNotDispatched[sortable.Sorted[Task]]()
		events.AssertDispatchedTimes[model.Updated[Task]](1)
	})
}

func TestMoveToGroupKeepsAPositionThatAnotherModelHolds(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		list := createTasks(t, ctx, project(1), "a", "b", "c", "d")
		if err := tasks.SetNewOrder(ctx, []int64{list[2].ID}, sortable.StartAt(2)); err != nil {
			t.Fatal(err)
		}
		// a:1, b:2, c:2, d:4. Moving c away leaves b at 2: no gap to close.
		if err := model.Refresh(ctx, &list[2]); err != nil {
			t.Fatal(err)
		}

		if err := tasks.MoveToGroup(ctx, &list[2], func(t *Task) { t.ProjectID = project(2) }); err != nil {
			t.Fatal(err)
		}

		assertOrder(t, taskOrder(t, ctx, project(1)), "a:1", "b:2", "d:4")
		assertOrder(t, taskOrder(t, ctx, project(2)), "c:1")
	})
}

func TestMoveToGroupFailures(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		list := createTasks(t, ctx, project(1), "a", "b")
		stale := list[0]
		if err := tasks.MoveToGroup(ctx, &list[0], func(t *Task) { t.ProjectID = project(2) }); err != nil {
			t.Fatal(err)
		}

		// stale still names project 1.
		err := tasks.MoveToGroup(ctx, &stale, func(t *Task) { t.ProjectID = project(3) })
		if !errors.Is(err, sortable.ErrNotInGroup) {
			t.Errorf("MoveToGroup() of a stale model = %v, want ErrNotInGroup", err)
		}
		if *stale.ProjectID != 1 {
			t.Errorf("stale moved to project %d in memory", *stale.ProjectID)
		}
		assertOrder(t, taskOrder(t, ctx, project(2)), "a:1")
		assertOrder(t, taskOrder(t, ctx, project(3)))

		slot := Slot{Shelf: "top"}
		if err := db.Table("slots").Insert(ctx, db.Values{"shelf": "full", "position": 32767}); err != nil {
			t.Fatal(err)
		}
		create(t, ctx, &slot)
		if err := slots.MoveToGroup(ctx, &slot, func(s *Slot) { s.Shelf = "full" }); !errors.Is(err, sortable.ErrOutOfRange) {
			t.Errorf("MoveToGroup() after position 32767 = %v, want ErrOutOfRange", err)
		}
	})
}

func TestMoveToGroupWithoutGroups(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		list := createItems(t, ctx, "a", "b")

		if err := items.MoveToGroup(ctx, &list[0], func(i *Item) { i.Name = "A" }); err != nil {
			t.Fatal(err)
		}

		assertOrder(t, itemOrder(t, ctx), "A:1", "b:2")
	})
}

func TestMoveToGroupAndMovesAtOnceKeepTheListsWhole(t *testing.T) {
	eachConcurrentDatabase(t, func(t *testing.T, ctx context.Context) {
		first := createTasks(t, ctx, project(1), "a", "b", "c", "d", "e", "f")
		second := createTasks(t, ctx, project(2), "x", "y", "z")

		atOnce(t, 12, func(i int) error {
			switch {
			case i < len(first):
				// Half of project 1 moves to project 2, the others to project 3.
				task := first[i]
				to := project(2)
				if i%2 == 1 {
					to = project(3)
				}
				return tasks.MoveToGroup(ctx, &task, func(t *Task) { t.ProjectID = to })
			case i < len(first)+len(second):
				task := second[i-len(first)]
				return tasks.MoveToEnd(ctx, &task)
			default:
				// Creates run beside writes to the neighbouring groups,
				// so they retry as the README says.
				return createWithRetries(ctx, &Task{ProjectID: project(int64(1 + i%3)), Code: fmt.Sprint("new", i)})
			}
		})

		counts := map[int64]int{1: 0, 2: 3, 3: 0}
		for i := range first {
			counts[int64(2+i%2)]++
		}
		for i := len(first) + len(second); i < 12; i++ {
			counts[int64(1+i%3)]++
		}
		for id, n := range counts {
			assertWhole(t, positions(t, ctx, project(id)), n)
		}
	})
}

func TestMoveToGroupOfAStaleCopy(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		first := createTasks(t, ctx, project(1), "a", "b")
		createTasks(t, ctx, project(3), "w")
		if err := tasks.MoveToGroup(ctx, &first[0], func(t *Task) { t.ProjectID = project(2) }); err != nil {
			t.Fatal(err)
		}

		// b holds 2 in memory, but 1 is stored, and 2 is its new position.
		if err := tasks.MoveToGroup(ctx, &first[1], func(t *Task) { t.ProjectID = project(3) }); err != nil {
			t.Fatal(err)
		}

		assertOrder(t, taskOrder(t, ctx, project(3)), "w:1", "b:2")
		assertOrder(t, taskOrder(t, ctx, project(1)))
	})
}

func TestAPlainUpdateOfTheGroupLeavesAGap(t *testing.T) {
	eachConcurrentDatabase(t, func(t *testing.T, ctx context.Context) {
		first := createTasks(t, ctx, project(1), "a", "b", "c")
		createTasks(t, ctx, project(2), "x", "y")

		if err := model.Update(ctx, &first[0], db.Values{"project_id": 2}); err != nil {
			t.Fatal(err)
		}

		assertOrder(t, taskOrder(t, ctx, project(1)), "b:2", "c:3")
		if got := positions(t, ctx, project(2)); !slices.Equal(got, []int64{1, 1, 2}) {
			t.Errorf("positions in project 2 %v, want [1 1 2]", got)
		}
	})
}

func TestMoveToGroupRunsTheUpdatingHook(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		ticket := Ticket{ProjectID: project(1)}
		create(t, ctx, &ticket)
		before := ticketUpdates.Load()

		if err := tickets.MoveToGroup(ctx, &ticket, func(t *Ticket) { t.ProjectID = project(2) }); err != nil {
			t.Fatal(err)
		}

		if n := ticketUpdates.Load() - before; n != 1 {
			t.Errorf("the Updating hook ran %d times, want 1", n)
		}
		if *ticket.ProjectID != 2 || ticket.Position != 1 {
			t.Errorf("the ticket holds project %d at %d", *ticket.ProjectID, ticket.Position)
		}
	})
}

func TestMovesToGroupsInOppositeDirectionsDontDeadlock(t *testing.T) {
	eachConcurrentDatabase(t, func(t *testing.T, ctx context.Context) {
		first := createTasks(t, ctx, project(1), "a", "b", "c", "d", "e", "f", "g", "h")
		second := createTasks(t, ctx, project(2), "s", "t", "u", "v", "w", "x", "y", "z")
		all := append(first, second...)

		// Inside a transaction of the caller, the sorter doesn't run a
		// transaction again, so a deadlock would reach the caller.
		atOnce(t, len(all), func(i int) error {
			task := all[i]
			for range 6 {
				to := project(3 - *task.ProjectID)
				err := db.Transaction(ctx, func(ctx context.Context) error {
					return tasks.MoveToGroup(ctx, &task, func(t *Task) { t.ProjectID = to })
				})
				if err != nil {
					return err
				}
			}
			return nil
		})

		assertWhole(t, positions(t, ctx, project(1)), len(first))
		assertWhole(t, positions(t, ctx, project(2)), len(second))
	})
}

func TestGroupByMatchesNullForAnInvalidNullInt64(t *testing.T) {
	eachDatabase(t, func(t *testing.T, client *laraveltest.Client) {
		ctx := client.Context()
		var created []Chore
		for _, project := range []sql.NullInt64{{}, {Int64: 1, Valid: true}, {}, {}} {
			card := Chore{ProjectID: project}
			if err := model.Create(ctx, &card); err != nil {
				t.Fatal(err)
			}
			created = append(created, card)
		}
		var got []int64
		for _, c := range created {
			got = append(got, c.Position)
		}
		if want := []int64{1, 1, 2, 3}; !slices.Equal(got, want) {
			t.Fatalf("positions %v, want %v", got, want)
		}

		if err := chores.MoveToEnd(ctx, &created[0]); err != nil {
			t.Fatal(err)
		}
		stored, err := model.Query[Chore]().WhereNull("project_id").Scope(chores.Ordered).Pluck[int64](ctx, "id")
		if err != nil {
			t.Fatal(err)
		}
		if want := []int64{created[2].ID, created[3].ID, created[0].ID}; !slices.Equal(stored, want) {
			t.Errorf("chores without a project are %v, want %v", stored, want)
		}
	})
}
