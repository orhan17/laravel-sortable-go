package sortable

import (
	"context"
	"errors"

	"go.laravel.com/db"
)

// TransactionWithAttempts runs fn in a transaction like
// [db.TransactionWithAttempts], and runs it again, up to attempts times in
// all, when the database aborts it for a deadlock or a lock timeout, or on
// MariaDB for a snapshot conflict: error 1020, "Record has changed since
// last read", which MariaDB 11.6.2 and later return when
// innodb_snapshot_isolation is on, as it is by default. Laravel Go v0.1.1
// doesn't count that error as a deadlock, so db.TransactionWithAttempts
// returns it on the first attempt; Laravel PHP runs a transaction again for
// it.
//
// MariaDB rolls back the whole transaction on error 1020, as it does on a
// deadlock, so only the outermost transaction can run again: inside a
// transaction of the caller, fn runs once as a savepoint and the error
// reaches the caller. Like db.TransactionWithAttempts, it doesn't run fn
// again once ctx is done, and fn should only set fields of values that
// outlive it, because a failed attempt's writes roll back.
func TransactionWithAttempts(ctx context.Context, attempts int, fn func(ctx context.Context) error) error {
	if db.InTransaction(ctx) {
		attempts = 1
	}
	var err error
	for range max(attempts, 1) {
		err = db.Transaction(ctx, fn)
		if !aborted(err) || ctx.Err() != nil {
			return err
		}
	}

	return err
}

// aborted reports whether the database aborted a transaction with err in a
// way that running it again may get past: a deadlock, a lock timeout, or a
// snapshot conflict of MariaDB. Error 1020 counts whatever the connection's
// dialect, because a MariaDB server reached through a mysql:// URL has
// Laravel Go's MySQL dialect, and only MySQL and MariaDB have the code:
// PostgreSQL's are five-character SQLSTATEs, and SQLite errors have none.
func aborted(err error) bool {
	queryErr, ok := errors.AsType[*db.QueryError](err)
	if !ok {
		return false
	}
	switch queryErr.Failure {
	case db.Deadlock, db.LockTimeout:
		return true
	}

	return queryErr.Code == "1020"
}
