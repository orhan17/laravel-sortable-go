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
// primary key, InnoDB locks just that index record, with no gap lock, so a
// request waiting for the group doesn't stop the holder's inserts the way a
// locking read of the group's own rows does, and a request that comes later
// waits for the same row, which a create or a move can't change. Two
// requests that write a new group's row at once wait for each other's row,
// as for an existing one.
func lockRow(ctx context.Context, hash int64) error {
	_, err := db.Table(LockTable).Upsert(ctx, []db.Values{{"id": hash}}, []string{"id"}, []string{})
	if err == nil {
		return nil
	}
	if failure := db.FailureOf(err); failure == db.Deadlock || failure == db.LockTimeout || failure == db.LostConnection {
		return err
	}
	if exists, checkErr := schema.HasTable(ctx, LockTable); checkErr == nil && !exists {
		return fmt.Errorf("%w (%w)", ErrNoLockTable, err)
	}

	return err
}
