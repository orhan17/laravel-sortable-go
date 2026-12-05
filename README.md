# Sortable models for Laravel Go

A port of [spatie/eloquent-sortable](https://github.com/spatie/eloquent-sortable) to [Laravel Go](https://laravel.com/go): sortable behavior for your models, with an order column that new models fill in, a new order for a list of IDs, moves and swaps, and an ordered query scope.

- A new model takes the position after the last one, per group if you have groups, such as one list of tasks per project
- `SetNewOrder` for the IDs a drag and drop UI sends, written with one `UPDATE ... CASE` statement instead of one per row
- `MoveOrderUp`, `MoveOrderDown`, `MoveToStart`, `MoveToEnd`, `MoveAfter`, `MoveBefore` and `Swap`
- `Ordered` and `OrderedDesc` query scopes, `IsFirstInOrder`, `IsLastInOrder`, `HighestOrderNumber` and `LowestOrderNumber`
- Every write locks the group and runs in one transaction, so two requests that reorder a list at once can't leave two models at one position or a hole in the list
- A `Sorted` event for clearing caches

> **Status:** early release (`v0.x`). The API may change before `v1.0.0`; breaking changes will be listed in the release notes.

## Installation

```shell
go get github.com/orhan17/laravel-sortable-go
```

The package is a plain library: there is nothing to list in `bootstrap/app.go`. A sorter is a Go value next to your model, and the database and events come from the `context.Context` you pass in.

## Making a model sortable

Give the model an integer column for its position, and describe it with `sortable.New`:

```go
// models/task.go
package models

import (
	"context"
	"time"

	sortable "github.com/orhan17/laravel-sortable-go"
)

type Task struct {
	ID        int64     `json:"id"`
	ProjectID int64     `json:"project_id"`
	Title     string    `json:"title"`
	Position  int64     `json:"position"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

var Tasks = sortable.New("position", func(t *Task) *int64 { return &t.Position }).
	GroupBy("project_id")

func (t *Task) Creating(ctx context.Context) error {
	return Tasks.Creating(ctx, t)
}
```

The field may be any signed integer type, named ones included. `New` panics when the model has no ID field or no field for the column, like a model query with an unknown column.

In the migration, an index on the group columns and the position keeps the sorter's queries on the rows of one group:

```go
table.BigInteger("position")
table.Index("project_id", "position")
```

### Positions of new models

`Creating` gives a new model the position after the highest one in its group, like the Laravel package's `sort_when_creating`:

```go
task := models.Task{ProjectID: project.ID, Title: "Write the README"}
err := model.Create(r, &task) // task.Position is 1, then 2, 3...
```

Like the Laravel package, it replaces a position the model already holds. Turn it off with `SortWhenCreating(false)`, or set the position yourself in memory with `SetHighestOrderNumber(ctx, &task)`.

### Reading models in order

`Ordered` and `OrderedDesc` are query scopes, and `InGroup` keeps the models of one group:

```go
tasks, err := model.Query[models.Task]().
	Scope(models.Tasks.InGroup(&task)).
	Scope(models.Tasks.Ordered).
	Get(r)
```

## A new order

`SetNewOrder` gives the models of a list the positions 1, 2, 3 and so on, in the order of the list:

```go
// Task 3 gets position 1, task 1 position 2, and task 2 position 3.
err := models.Tasks.SetNewOrder(r, []int64{3, 1, 2})
```

Options change where the list starts, which column it names the models by, and which models it may change:

```go
// Positions 10, 11 and 12.
err := models.Tasks.SetNewOrder(r, ids, sortable.StartAt(10))

// The list holds UUIDs, like setNewOrderByCustomColumn.
err := models.Tasks.SetNewOrder(r, uuids, sortable.ByColumn("uuid"))

// Only the tasks of one project may change, like modifyQuery.
err := models.Tasks.SetNewOrder(r, ids, sortable.Where(func(q *model.Builder[models.Task]) *model.Builder[models.Task] {
	return q.WhereEq("project_id", project.ID)
}))
```

IDs without a model are skipped, and models the list leaves out keep their positions, as in the Laravel package. So send the whole list: a list without a model that holds one of its positions gives two models that position. A list that names a model twice returns a `*sortable.DuplicateKeyError` before anything is written.

`SetNewOrder` writes the positions with one statement per 5000 models, which every supported database runs the same way:

```sql
update tasks set position = case id when ? then 1 when ? then 2 when ? then 3 end, updated_at = ? where id in (?, ?, ?)
```

## Moving models

```go
err := models.Tasks.MoveOrderUp(r, &task)        // swaps with the task before it
err := models.Tasks.MoveOrderDown(r, &task)      // swaps with the task after it
err := models.Tasks.MoveToStart(r, &task)
err := models.Tasks.MoveToEnd(r, &task)
err := models.Tasks.MoveAfter(r, &task, &other)  // right after other
err := models.Tasks.MoveBefore(r, &task, &other) // right before other
err := models.Tasks.Swap(r, &task, &other)
```

A move reads the group's stored positions, not the ones your copies hold, and sets the new positions on the models you pass in. The models between the old and the new place move one position toward the old one, so a list without gaps stays without gaps, and only the rows whose position changes are written. Moving the first model up or the last one down does nothing.

The models of `MoveAfter`, `MoveBefore` and `Swap` must be in one group: models of two groups return `sortable.ErrDifferentGroups`. A model whose row is gone, or whose group changed since you loaded it, returns `sortable.ErrNotInGroup`.

```go
first, err := models.Tasks.IsFirstInOrder(r, &task)
last, err := models.Tasks.IsLastInOrder(r, &task)
highest, err := models.Tasks.HighestOrderNumber(r, &task) // 0 for an empty group
lowest, err := models.Tasks.LowestOrderNumber(r, &task)
```

## Grouping

`GroupBy` keeps one order per value of its columns. A nil pointer field matches `NULL`, so tasks without a project are a list of their own:

```go
var Tasks = sortable.New("position", taskPosition).GroupBy("project_id")
```

For any other group, such as the Laravel package's `buildSortQuery` override, give `Group` the query of a model's group:

```go
var Tasks = sortable.New("position", taskPosition).
	Group(func(q *model.Builder[Task], t *Task) *model.Builder[Task] {
		return q.WhereEq("project_id", t.ProjectID).WhereEq("archived", t.Archived)
	})
```

The query must depend only on the model's fields: the sorter tells groups apart, and locks them, by the SQL and bindings that the query generates.

## Timestamps

Every row whose position changes gets a new `updated_at`, as in the Laravel package. `IgnoreTimestamps()` keeps it, like the `ignore_timestamps` setting, for moves as well as for `SetNewOrder`.

## Events

After it changed positions, the sorter dispatches `sortable.Sorted[M]`. Its `Keys` are the IDs of the models a move changed, or the list that `SetNewOrder` was given. Listen to it for one model type:

```go
func ForgetTasks(ctx context.Context, e sortable.Sorted[models.Task]) error {
	return cache.Forget(ctx, "tasks")
}
```

Like model events, its listeners wait until the transaction commits. A listener registered with `laravel.ListenAtDispatch` runs inside it, and an error it returns rolls the new order back.

## Requests at once

Two requests that read a list, change it and write it back at the same time could otherwise both take the next position, or move a model with positions that the other request already changed. So every write of the sorter locks the model's group first, inside one transaction, and reads the positions after the lock:

| Database | Lock |
|---|---|
| PostgreSQL | `pg_advisory_xact_lock` on a hash of the group's query, released when the transaction ends. It also covers a group without rows. |
| MySQL, MariaDB | `SELECT ... FOR UPDATE` on the rows of the group. The reads after it lock the rows too, so they see the latest committed positions under `REPEATABLE READ`. |
| SQLite | Nothing more: Laravel Go begins SQLite transactions `IMMEDIATE`, so one transaction at a time writes. |

`SetNewOrder` locks the groups of all the models in its list, ordered by group, so two new orders can't deadlock each other.

Moves and new orders run in `db.TransactionWithAttempts` with 3 attempts, which runs them again when the database aborts them for a deadlock. `Creating` runs in the transaction of `model.Create` and can't do that itself. On MySQL and MariaDB, the gap locks of a group without rows don't stop two requests from inserting into it, so the first models of a group created at once may deadlock. The database rolls one of them back, so no position is taken twice, but the request fails. Create those models in a transaction that runs again:

```go
err := db.TransactionWithAttempts(r, 3, func(ctx context.Context) error {
	return model.Create(ctx, &task)
})
```

The locks keep the sorter's own writes apart. A position you write directly with `model.Update` doesn't take them. On MySQL and MariaDB, the locks also rely on InnoDB's default `REPEATABLE READ` isolation: under `READ COMMITTED`, there are no gap locks, and models created at once in an empty group may take one position.

## Testing

The package's tests run on SQLite with `go test -race ./...`. To run them on PostgreSQL, MySQL and MariaDB too, set the URLs of servers whose user may create databases. The tests of a database whose URL isn't set are skipped:

```shell
SORTABLE_TEST_POSTGRES_URL='postgres://postgres:secret@127.0.0.1:5432/sortable?sslmode=disable' \
SORTABLE_TEST_MYSQL_URL='mysql://root:secret@127.0.0.1:3306/sortable' \
SORTABLE_TEST_MARIADB_URL='mariadb://root:secret@127.0.0.1:3307/sortable' \
go test -race ./...
```

Tests that run requests at once drop and create the `items`, `tasks`, `notes` and `slots` tables in those databases, so point the URLs at databases for tests only. The CI runs them on PostgreSQL, MySQL and MariaDB.

## Differences from the Laravel package

- **Configuration:** a `sortable.Sorter` next to the model instead of a trait, the `Sortable` interface and `$sortable` settings. The column has no default name: pass `"order_column"` for the Laravel package's default. The model's `Creating` hook has to call the sorter.
- **Grouping:** `GroupBy` for columns, or `Group` with a query, instead of overriding `buildSortQuery`. Moves between groups return an error instead of mixing positions of two groups.
- **Moves keep the list whole:** `MoveToStart`, `MoveAfter` and `MoveBefore` move only the models between the old and the new place. The Laravel package's `moveToStart` adds one to every other model, and `moveAfter` and `moveBefore` add one to every model after the target, which leaves a gap where the model was.
- **Moves read the database:** a move works on the stored positions of the group, under a lock, instead of the positions your copies hold, and writes only the rows that change. It doesn't run model hooks or dispatch `model.Updated`, where the Laravel package saves the moved models.
- **SetNewOrder:** one `UPDATE ... CASE` statement in a transaction instead of one `UPDATE` per ID, and an error for an ID listed twice. Options replace the start, key column and query arguments, and `ByColumn` replaces `setNewOrderByCustomColumn`. There are no global scopes to remove in Laravel Go, so `Where` only narrows the models.
- **Events:** `Sorted[M]` replaces `EloquentModelSortedEvent`, its type parameter replaces `isFor`, and it carries the keys. Moves and swaps dispatch it too, not only `setNewOrder`.
- **Timestamps:** `IgnoreTimestamps` applies to moves as well as to `SetNewOrder`.
- **Return values:** methods return an error instead of the model for chaining, and `swapOrder` and `swapOrderWithModel` are both `Swap`.

## Contributing

Contributions are welcome, from bug reports to features of the Laravel package that work differently here. If you use the package and miss something, open an issue or send a pull request. [CONTRIBUTING.md](CONTRIBUTING.md) explains how to run the checks.

## License

MIT. See [LICENSE.md](LICENSE.md).
