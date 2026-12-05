package sortable

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/model"
)

// attempts is how often the sorter runs a transaction that the database
// aborted with a deadlock or a lock timeout. Inside a transaction of the
// caller, it runs once and the error reaches the caller.
const attempts = 3

// chunkSize is the most rows that one UPDATE statement moves. Each row
// binds its key twice, which keeps a statement under SQLite's limit of
// 32766 bindings. Tests make it smaller.
var chunkSize = 5000

// lock locks m's sort group until ctx's transaction ends, so that only one
// transaction at a time reads and writes the group's positions:
//
//   - PostgreSQL: a transaction-level advisory lock on a hash of the group's
//     query, which also covers a group without rows.
//   - MySQL and MariaDB: row locks on every row of the group (SELECT ... FOR
//     UPDATE), with InnoDB's gap locks against new rows in the group.
//   - SQLite: nothing, because Laravel Go begins SQLite transactions
//     IMMEDIATE, so one transaction at a time writes the database.
func (s *Sorter[M, N]) lock(ctx context.Context, m *M) error {
	switch db.From(ctx).Dialect() {
	case db.Postgres:
		key, err := s.groupKey(ctx, m)
		if err != nil {
			return err
		}
		_, err = db.Exec(ctx, "select pg_advisory_xact_lock(hashtextextended(?, 0))", "laravel-sortable-go "+key)

		return err
	case db.MySQL, db.MariaDB:
		_, err := s.query(m).LockForUpdate().Pluck[any](ctx, s.key)

		return err
	}

	return nil
}

// rows returns the models of m's locked group, ordered by position and then
// by key. The read locks the rows, which on MySQL also makes it read the
// latest committed rows rather than the transaction's snapshot.
func (s *Sorter[M, N]) rows(ctx context.Context, m *M) ([]M, error) {
	rows, err := s.query(m).LockForUpdate().OrderBy(s.column).OrderBy(s.key).Get(ctx)
	if err != nil {
		return nil, err
	}
	// PostgreSQL sorts before it locks, so a row that changed while the
	// read waited for its lock may be out of place.
	slices.SortStableFunc(rows, func(a, b M) int {
		return cmp.Compare(*s.field(&a), *s.field(&b))
	})

	return rows, nil
}

// edge returns the highest position in m's group, or the lowest one with
// lowest, and 0 for a group without rows. With lock, it reads the latest
// committed rows on MySQL, like rows.
func (s *Sorter[M, N]) edge(ctx context.Context, m *M, lowest, lock bool) (N, error) {
	q := s.query(m).OrderByDesc(s.column)
	if lowest {
		q = s.query(m).OrderBy(s.column)
	}
	if lock {
		q = q.LockForUpdate()
	}
	position, err := q.Limit(1).Value[int64](ctx, s.column)
	if db.IsNotFound(err) {
		return 0, nil
	}

	return N(position), err
}

// change is a new position for the row with key.
type change struct {
	key      any
	position int64
}

// write moves the rows whose column holds a change's key to its position,
// with one UPDATE statement per chunk of rows:
//
//	update tasks set position = case id when ? then 1 when ? then 2 end, updated_at = ? where id in (?, ?)
//
// scope, when not nil, narrows the rows that may change.
func (s *Sorter[M, N]) write(ctx context.Context, column string, changes []change, scope Scope[M]) error {
	dialect := db.From(ctx).Dialect()
	for chunk := range slices.Chunk(changes, chunkSize) {
		var sql strings.Builder
		sql.WriteString("case " + dialect.Quote(column))
		keys := make([]any, len(chunk))
		for i, c := range chunk {
			// Positions are integers, written as literals so that every
			// database reads the CASE as an integer.
			sql.WriteString(" when ? then " + strconv.FormatInt(c.position, 10))
			keys[i] = c.key
		}
		sql.WriteString(" end")

		values := db.Values{s.column: db.Raw(sql.String(), keys...)}
		if s.ignoreTimestamps && s.timestamped {
			values["updated_at"] = db.Raw(dialect.Quote("updated_at"))
		}
		q := model.Query[M]().WhereIn(column, keys)
		if scope != nil {
			q = q.Scope(scope)
		}
		if _, err := q.Update(ctx, values); err != nil {
			return err
		}
	}

	return nil
}
