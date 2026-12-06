# Sortable models for Laravel Go

A port of [spatie/eloquent-sortable](https://github.com/spatie/eloquent-sortable) to [Laravel Go](https://laravel.com/go): sortable behavior for your models, with an order column that new models fill in, a new order for a list of IDs, moves and swaps, moves to another group, and an ordered query scope.

- A new model takes the position after the last one, per group if you have groups, such as one list of tasks per project
- `SetNewOrder` for the IDs a drag and drop UI sends, written with one `UPDATE ... CASE` statement per 5000 models instead of one per row
- `MoveOrderUp`, `MoveOrderDown`, `MoveToStart`, `MoveToEnd`, `MoveAfter`, `MoveBefore` and `Swap`, which read only keys and positions and shift a run of models with one `UPDATE` statement, like the Laravel package
- `MoveToGroup` moves a model to another group, such as a card to another column of a board, and closes the gap it leaves
- `Ordered` and `OrderedDesc` query scopes, `IsFirstInOrder`, `IsLastInOrder`, `HighestOrderNumber` and `LowestOrderNumber`
- Every write of the sorter locks the group and runs in one transaction, so two requests that change a list at once through the sorter don't give two models one position or leave a hole in the list
- A `Sorted` event for clearing caches

> **Status:** early release (`v0.x`). The API may change before `v1.0.0`; breaking changes will be listed in the release notes.

## Installation

```shell
go get github.com/orhan17/laravel-sortable-go
```

The package is a plain library: a sorter is a Go value next to your model, and the database and events come from the `context.Context` you pass in.

On MySQL and MariaDB the sorter locks groups with rows of a `sortable_locks` table (see [Requests at once](#requests-at-once)). Add the package's migration to your application's migrations and run `laravel migrate`:

```go
// bootstrap/app.go
Migrations: append(migrations.All, sortable.Migrations...),
```

Without the table, a write on MySQL or MariaDB returns `sortable.ErrNoLockTable` with that line. PostgreSQL and SQLite don't use the table, so the migration is optional there.

## Making a model sortable

Give the model an integer column for its position, describe it with `sortable.New`, and call the sorter from the model's `Creating` hook:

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

The field may be any signed integer type, named ones included. `New` panics when the model has no ID field, has no field for the column, or the function returns a pointer to another field, like a model query with an unknown column. It also panics when the model has no `Creating` hook, with the hook to add:

```text
sortable: Task has no Creating hook, so new models get no position. Add one that calls the sorter:

	func (t *Task) Creating(ctx context.Context) error {
		return sorter.Creating(ctx, t)
	}

or pass sortable.SortWhenCreating(false) to sortable.New
```

`New` can't see what a hook does, so a `Creating` hook that doesn't call the sorter passes the check.

Settings follow the function, like the Laravel package's `$sortable` settings:

```go
var Notes = sortable.New("rank", noteRank,
	sortable.SortWhenCreating(false), // like sort_when_creating; no Creating hook needed
	sortable.IgnoreTimestamps(),      // like ignore_timestamps
)
```

In the migration, index the group columns and the position, so that the sorter's queries read the rows of one group:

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

Like the Laravel package, it replaces a position the model already holds. To set the position yourself in memory, call `SetHighestOrderNumber(ctx, &task)`: it locks the group until the transaction of `ctx` ends, so call it in the transaction that inserts the model, or another request may take the position first. Rows without a position (`NULL`) are skipped, like the Laravel package's `max()`. A position that doesn't fit the field's type, such as 128 for an `int8`, returns `sortable.ErrOutOfRange`.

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

Options change where the list starts and which column it names the models by, and `SetNewOrderWhere` narrows the models it may change:

```go
// Positions 10, 11 and 12.
err := models.Tasks.SetNewOrder(r, ids, sortable.StartAt(10))

// The list holds UUIDs, like setNewOrderByCustomColumn.
err := models.Tasks.SetNewOrder(r, uuids, sortable.ByColumn("uuid"))

// Only the tasks of one project may change, like modifyQuery.
err := models.Tasks.SetNewOrderWhere(r, ids, func(q *model.Builder[models.Task]) *model.Builder[models.Task] {
	return q.WhereEq("project_id", project.ID)
})
```

IDs without a model are skipped, and models the list leaves out keep their positions, as in the Laravel package. So send the whole list: a list without a model that holds one of its positions gives two models that position. Before anything is written, a list that names a model twice returns a `*sortable.DuplicateKeyError`, a `ByColumn` column that the model has no field for returns `sortable.ErrUnknownColumn`, and positions that don't fit the field return `sortable.ErrOutOfRange`.

`SetNewOrder` writes the positions with one statement per 5000 models:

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

A move reads the stored positions, not the ones your copies hold, and sets the stored positions on the models you pass in. Like the Laravel package, `MoveOrderUp` and `MoveOrderDown` swap with the model at the nearest lower or higher position, so a model that shares a position with others still moves. Moving the first model up or the last one down does nothing.

`MoveToStart`, `MoveToEnd`, `MoveAfter` and `MoveBefore` move the models between the old and the new place one position toward the old one, so a list without gaps stays without gaps. They read the keys and positions of those models only. When the models in between hold one position each, without a gap, one statement moves them all, like the Laravel package's `increment` and `decrement`:

```sql
update tasks set position = case when id = ? then 5 else position - 1 end, updated_at = ? where project_id = ? and position between 2 and 5
```

Otherwise the positions in between are handed out again in the new order, row by row, which keeps gaps and duplicates where they are.

The models of `MoveAfter`, `MoveBefore` and `Swap` must be in one group: models of two groups return `sortable.ErrDifferentGroups`. A model whose row is gone, whose group changed since you loaded it, or whose position is `NULL` returns `sortable.ErrNotInGroup`.

```go
first, err := models.Tasks.IsFirstInOrder(r, &task) // compares task.Position with the stored lowest
last, err := models.Tasks.IsLastInOrder(r, &task)
highest, err := models.Tasks.HighestOrderNumber(r, &task) // 0 for an empty group
lowest, err := models.Tasks.LowestOrderNumber(r, &task)
```

## Moving to another group

`MoveToGroup` moves a model to the end of another group, and moves the models after it in its old group one position up:

```go
err := models.Tasks.MoveToGroup(r, &task, func(t *models.Task) {
	t.ProjectID = project.ID
})
```

The function sets the fields that name the new group on a copy of the model, and may run more than once. The copy is shallow, so set a pointer field to a new pointer (`t.ProjectID = &id`) rather than writing through it (`*t.ProjectID = id`), which would change your model too. `MoveToGroup` locks both groups, writes the changed columns and the new position with `model.Update`, which runs the model's `Updating` hook and dispatches `model.Updated`, and then sets the model's group columns and position to the written values. After a deadlock it runs again, `Updating` hook and listeners at dispatch included, while both groups are locked. Move it within the new group afterwards, such as with `MoveAfter`.

A plain `model.Update` or `model.Save` of the group columns doesn't change positions, as in the Laravel package: it leaves a gap in the old group, and the model keeps its position in the new one, which another model may hold.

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

The query must depend only on the model's fields: the sorter tells groups apart, and locks them, by the SQL that the query generates and the values it binds. It compares values, not their Go form: a pointer is the value it points to, a time is its instant at the connection's precision, in any time zone, and a named type, a `driver.Valuer` or an `encoding.TextMarshaler` is the value the database receives. A value that a database can't bind returns an error. An `encoding.TextMarshaler` counts as its text, so two values whose text is the same, such as one whose `MarshalText` folds case, are one group to the locks. In SQL, `project_id = NULL` matches no rows, so for a nil pointer or an invalid `sql.NullInt64` use `WhereNull`, as `GroupBy` does.

## Timestamps

Every row whose position changes gets a new `updated_at`, as in the Laravel package. `IgnoreTimestamps()` keeps it, like the `ignore_timestamps` setting, for moves as well as for `SetNewOrder`. `MoveToGroup` updates the moved model like `model.Update` does.

## Events

After it changed positions, the sorter dispatches `sortable.Sorted[M]`. Its `Keys` are the IDs of the models whose position it wrote. Listen to it for one model type:

```go
func ForgetTasks(ctx context.Context, e sortable.Sorted[models.Task]) error {
	return cache.Forget(ctx, "tasks")
}
```

Like model events, its listeners wait until the transaction commits, and don't run after a rollback. A listener registered with `laravel.ListenAtDispatch` runs inside the transaction, and an error it returns rolls the change back. Such a listener runs again when the sorter runs its transaction again after a deadlock, so keep its side effects inside the database. Moves don't run model hooks or dispatch `model.Updated` for the rows they shift, so code that watches `model.Updated`, such as a search index, doesn't see position changes.

## Requests at once

Two requests that read a list, change it and write it back at the same time could otherwise both take the next position, or move a model with positions that the other request already changed. So every write of the sorter locks the model's group first, inside one transaction, and reads the positions after the lock:

| Database | Lock |
|---|---|
| PostgreSQL | `pg_advisory_xact_lock` on a 64-bit hash of the group, released when the transaction ends. It also covers a group without rows. |
| MySQL, MariaDB | A row lock on the group's row in the `sortable_locks` table, keyed by the same hash: `INSERT ... ON DUPLICATE KEY UPDATE id = id`, released when the transaction ends. InnoDB locks just that primary key record, without gap locks, so it also covers a group without rows, and the requests that wait for it hold no lock that the holder's insert needs. The reads after it lock the rows they read, so they see the latest committed positions. |
| SQLite | Nothing more: Laravel Go begins SQLite transactions `IMMEDIATE`, so one transaction at a time writes. |

A write that needs several groups, such as `SetNewOrder` or `MoveToGroup`, locks them in a fixed order. `SetNewOrder` reads the listed models before it locks their groups; if one of them moved to another group in between, it locks that group too, after the others, so two such writes may still deadlock.

Moves, new orders and `MoveToGroup` run in `sortable.TransactionWithAttempts`, which runs them again when the database aborts them for a deadlock, a lock timeout or, on MariaDB, a snapshot conflict (see below). `Creating` runs in the transaction of `model.Create` and can't do that itself; it waits for the group's lock instead, so models created at once in one group take positions one after the other.

On MySQL and MariaDB, InnoDB's gap locks reach past a group's rows into the next group in the index, so a create can still deadlock with a write to a neighbouring group, such as a create in the next project or a `MoveToGroup` between two other projects. The database rolls one of them back, so no position is taken twice, but the create fails. Creates in one group at once don't deadlock each other. Where creates run beside writes to other groups, create in a transaction that runs again:

```go
err := sortable.TransactionWithAttempts(r, 5, func(ctx context.Context) error {
	created := task
	if err := model.Create(ctx, &created); err != nil {
		return err
	}
	task = created
	return nil
})
```

Rows of `sortable_locks` stay after their group is empty. The first write of a new group's row is the one case where the lock itself may deadlock: if the transaction that inserted the row rolls back while others wait for it, InnoDB gives the waiters gap locks, and the database aborts one of them.

MariaDB 11.6.2 and later turn on `innodb_snapshot_isolation` by default. The sorter's own transactions lock the group before their first read, so they don't hit it. In a transaction of yours, though, any plain read, of any table, starts the snapshot, and the sorter's locking reads after it, or its lock itself, then fail with error 1020, "Record has changed since last read", when another request changed those rows in between. MariaDB rolls back the whole transaction on that error, as on a deadlock, but Laravel Go v0.1.1 doesn't count it as one, so `db.TransactionWithAttempts` doesn't run your transaction again. `sortable.TransactionWithAttempts` works like it and runs the transaction again on error 1020 too, as Laravel PHP does. `SetNewOrder` and `SetNewOrderWhere` read the listed models to find their groups before they lock them; in your transaction, that read is your transaction's too, so it starts the snapshot itself. Call the sorter before your transaction's first read, and run the whole transaction in `sortable.TransactionWithAttempts`:

```go
err := sortable.TransactionWithAttempts(r, 3, func(ctx context.Context) error {
	if err := tasks.SetNewOrder(ctx, ids); err != nil {
		return err
	}
	// your reads and writes
	return nil
})
```

The locks keep the sorter's own writes apart. A position you write yourself with `model.Update` doesn't take them.

### Inside your own transaction

The sorter's writes run as a savepoint of your transaction: an error rolls back only the sorter's part, and your transaction goes on. If your transaction rolls back later, so do the sorter's writes, but the models in memory keep the positions the sorter set. Inside your transaction the sorter doesn't run anything again after a deadlock or a snapshot conflict, so the error reaches you, and on MySQL and MariaDB either rolls back your whole transaction: run the whole transaction in `sortable.TransactionWithAttempts`. The sorter locks the group before it reads or writes rows, so call it before your own writes to rows of the group: a transaction that holds a row of the group and then waits for the group's lock, while the sorter holds the lock and waits for that row, is a deadlock.

### Large groups

A move reads the keys and positions of the models between the old and the new place, and `MoveOrderUp`, `MoveOrderDown` and `Swap` read two rows. `BenchmarkLargeGroup` measures a list of 10,000 models on an Apple M2 Pro:

| | PostgreSQL 17 | SQLite |
|---|---|---|
| `MoveToEnd` of the first model, then `MoveToStart` | 56 ms | 27 ms |
| `MoveOrderUp`, then `MoveOrderDown` | 4.7 ms | 2.2 ms |
| `model.Create` | 2.3 ms | 2.0 ms |
| `SetNewOrder` of all 10,000 | 220 ms | 330 ms |

Run it with `go test -run '^$' -bench LargeGroup`.

## Testing

The package's tests run on SQLite with `go test -race ./...`. SQLite has one writer at a time, so the tests of requests at once only check the locks on the other databases. To run the tests on PostgreSQL, MySQL and MariaDB too, set the URLs of servers whose user may create databases. The tests of a database whose URL isn't set are skipped:

```shell
SORTABLE_TEST_POSTGRES_URL='postgres://postgres:secret@127.0.0.1:5432/sortable?sslmode=disable' \
SORTABLE_TEST_MYSQL_URL='mysql://root:secret@127.0.0.1:3306/sortable' \
SORTABLE_TEST_MARIADB_URL='mariadb://root:secret@127.0.0.1:3307/sortable' \
go test -race ./...
```

Tests that run requests at once drop and create the `items`, `tasks`, `notes`, `slots`, `tickets`, `shifts`, `labels`, `pins`, `chores` and `sortable_locks` tables in those databases, so point the URLs at databases for tests only. CI runs them on SQLite, PostgreSQL 17, MySQL 8.4 and MariaDB 11, and fails when a test that runs on SQLite didn't run on one of the others.

## Differences from the Laravel package

- **Configuration:** a `sortable.Sorter` next to the model instead of a trait, the `Sortable` interface and `$sortable` settings. The column has no default name: pass `"order_column"` for the Laravel package's default. The model's `Creating` hook has to call the sorter, and `New` checks that the model has one.
- **Grouping:** `GroupBy` for columns, or `Group` with a query, instead of overriding `buildSortQuery`. Moves between groups return an error instead of mixing positions of two groups, and `MoveToGroup` moves a model to another group, which the Laravel package leaves to you.
- **Moves keep the list whole:** `MoveToStart`, `MoveAfter` and `MoveBefore` move only the models between the old and the new place. The Laravel package's `moveToStart` adds one to every other model, and `moveAfter` and `moveBefore` add one to every model after the target, which leaves a gap where the model was.
- **Moves read the database:** a move works on the stored positions of the group, under a lock, instead of the positions your copies hold, and writes only the rows that change. It doesn't run model hooks or dispatch `model.Updated`, where the Laravel package saves the moved models.
- **SetNewOrder:** one `UPDATE ... CASE` statement in a transaction instead of one `UPDATE` per ID, and an error for an ID listed twice. Options replace the start and key column arguments, `ByColumn` replaces `setNewOrderByCustomColumn`, and `SetNewOrderWhere` replaces the query argument. There are no global scopes to remove in Laravel Go, so the query only narrows the models.
- **Events:** `Sorted[M]` replaces `EloquentModelSortedEvent`, its type parameter replaces `isFor`, and it carries the keys. Moves, swaps and `MoveToGroup` dispatch it too, not only `setNewOrder`.
- **Timestamps:** `IgnoreTimestamps` applies to moves as well as to `SetNewOrder`.
- **Return values:** methods return an error instead of the model for chaining, and `swapOrder` and `swapOrderWithModel` are both `Swap`.
- **TransactionWithAttempts:** the Laravel package has none, because Laravel PHP's `DB::transaction` with attempts already runs a transaction again for MariaDB's error 1020. Laravel Go v0.1.1's `db.TransactionWithAttempts` doesn't, so the sorter brings its own.

## Contributing

Contributions are welcome, from bug reports to features of the Laravel package that work differently here. If you use the package and miss something, open an issue or send a pull request. [CONTRIBUTING.md](CONTRIBUTING.md) explains how to run the checks.

## License

MIT. See [LICENSE.md](LICENSE.md).
