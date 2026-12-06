package sortable

import (
	"context"
	"errors"
	"fmt"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

// LockTable is the table whose rows lock sort groups on MySQL and MariaDB:
// one row for each group that the sorter has written, keyed by the group's
// 64-bit hash. [Migrations] creates it.
const LockTable = "sortable_locks"

// Migrations creates [LockTable]. MySQL and MariaDB need it; on PostgreSQL
// and SQLite the table stays empty. Add it to the application's migrations:
//
//	Migrations: append(migrations.All, sortable.Migrations...),
var Migrations = []db.Migration{
	{Name: "2026_12_06_000001_create_sortable_locks_table", Run: createLockTable},
}

func createLockTable(ctx context.Context) error {
	exists, err := schema.HasTable(ctx, LockTable)
	if err != nil || exists {
		return err
	}

	return schema.Create(ctx, LockTable, func(table *schema.Blueprint) {
		table.BigInteger("id").Primary()
	})
}

// ErrNoLockTable is returned by a write on MySQL or MariaDB when the
// database has no [LockTable]: add [Migrations] to the application's
// migrations and run them.
var ErrNoLockTable = errors.New("sortable: MySQL and MariaDB lock sort groups with rows of the " + LockTable + " table, which the database doesn't have. Add the package's migration to your application's migrations and run them:\n\n\tMigrations: append(migrations.All, sortable.Migrations...),")

// lockRow locks the group with the hash on MySQL and MariaDB until ctx's
// transaction ends. It writes the group's row, and an existing row isn't
// changed: INSERT ... ON DUPLICATE KEY UPDATE id = id. On a duplicate
// primary key, InnoDB locks just that index record, with no gap lock, so
// the requests that wait for a group hold nothing that a create in the
// group needs, and every request waits for the same row, which no create
// or move changes.
//
// The first write of a new group's row is the exception: if the
// transaction that inserted it rolls back while others wait for it, InnoDB
// gives the waiters gap locks, and they may deadlock each other. Writing
// the row outside the transaction first would avoid that, but would need a
// second connection while the transaction holds one.
func lockRow(ctx context.Context, hash int64) error {
	_, err := db.Table(LockTable).Upsert(ctx, []db.Values{{"id": hash}}, []string{"id"}, []string{})
	if queryErr, ok := errors.AsType[*db.QueryError](err); ok && queryErr.Code == "1146" {
		return fmt.Errorf("%w\n\nThe database said: %w", ErrNoLockTable, err)
	}

	return err
}
