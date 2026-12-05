package sortable

import (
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

// chunkSize is the most rows that one UPDATE statement moves, and that one
// query of SetNewOrder reads. Each row binds its key twice, which keeps a
// statement under SQLite's limit of 32766 bindings. Tests make it smaller.
var chunkSize = 5000

// lock locks the sort groups of models until ctx's transaction ends, so
// that only one transaction at a time reads and writes a group's
// positions. It locks each group once, in the order of [groupID.compare],
// so that two transactions that lock the same groups can't wait for each
// other:
//
//   - PostgreSQL: a transaction-level advisory lock on a hash of the group.
//     It also covers a group without rows.
//   - MySQL and MariaDB: a row lock on the group's row with the highest
//     position (SELECT ... ORDER BY position DESC LIMIT 1 FOR UPDATE), which
//     every write of the sorter takes first. The reads after it lock the
//     rows they read, so they read the latest committed positions.
//   - SQLite: nothing, because Laravel Go begins SQLite transactions
//     IMMEDIATE, so one transaction at a time writes the database.
//
// It returns the groups of models, in the order of models.
func (s *Sorter[M, N]) lock(ctx context.Context, models ...*M) ([]groupID, error) {
	ids := make([]groupID, len(models))
	order := make([]int, 0, len(models))
	for i, m := range models {
		id, err := s.groupOf(ctx, m)
		if err != nil {
			return nil, err
		}
		ids[i] = id
		if !slices.ContainsFunc(order, func(j int) bool { return ids[j].text == id.text }) {
			order = append(order, i)
		}
	}
	slices.SortFunc(order, func(a, b int) int { return ids[a].compare(ids[b]) })

	dialect := db.From(ctx).Dialect()
	for _, i := range order {
		switch dialect {
		case db.Postgres:
			if _, err := db.Exec(ctx, "select pg_advisory_xact_lock(?)", ids[i].hash); err != nil {
				return nil, err
			}
		case db.MySQL, db.MariaDB:
			if _, err := s.query(models[i]).OrderByDesc(s.column).Limit(1).LockForUpdate().Pluck[any](ctx, s.key); err != nil {
				return nil, err
			}
		}
	}

	return ids, nil
}

// entry is a row of a group: its key and its position.
type entry struct {
	key      any
	position int64
}

// entries returns the key and position of the rows of m's locked group that
// narrow keeps, ordered by position and then by key, and locks them. Rows
// without a position are left out. The read locks the rows, which on MySQL
// also makes it read the latest committed rows rather than the
// transaction's snapshot.
func (s *Sorter[M, N]) entries(ctx context.Context, m *M, narrow Scope[M]) ([]entry, error) {
	q := s.query(m).WhereNotNull(s.column)
	if narrow != nil {
		q = q.Scope(narrow)
	}

	return s.read(ctx, q.OrderBy(s.column).OrderBy(s.key))
}

// read returns the key and position of the rows that q reads, and locks
// them.
func (s *Sorter[M, N]) read(ctx context.Context, q *model.Builder[M]) ([]entry, error) {
	var rows []M
	if err := q.LockForUpdate().Select(s.key, s.column).GetInto(ctx, &rows); err != nil {
		return nil, err
	}
	list := make([]entry, len(rows))
	for i := range rows {
		list[i] = entry{keyOf(&rows[i]), int64(*s.field(&rows[i]))}
	}

	return list, nil
}

// stored returns the position that m's row holds in m's locked group, and
// locks the row. It returns [ErrNotInGroup] when the group has no row for
// m, or the row has no position.
func (s *Sorter[M, N]) stored(ctx context.Context, m *M) (int64, error) {
	key := keyOf(m)
	list, err := s.entries(ctx, m, func(q *model.Builder[M]) *model.Builder[M] {
		return q.WhereEq(s.key, key)
	})
	if err != nil {
		return 0, err
	}
	if len(list) == 0 {
		return 0, ErrNotInGroup
	}

	return list[0].position, nil
}

// edge returns the highest position in m's group, or the lowest one with
// lowest, and 0 for a group without positions. Like the Laravel package's
// max() and min(), it skips rows without a position. With lock, it locks
// the row it reads, which on MySQL makes it read the latest committed rows,
// like entries.
func (s *Sorter[M, N]) edge(ctx context.Context, m *M, lowest, lock bool) (int64, error) {
	q := s.query(m).WhereNotNull(s.column).OrderByDesc(s.column)
	if lowest {
		q = s.query(m).WhereNotNull(s.column).OrderBy(s.column)
	}
	if lock {
		q = q.LockForUpdate()
	}
	position, err := q.Limit(1).Value[int64](ctx, s.column)
	if db.IsNotFound(err) {
		return 0, nil
	}

	return position, err
}

// change is a new position for the row with key.
type change struct {
	key      any
	position int64
}

// values returns the values of an UPDATE that sets the order column to
// expr, which keep updated_at with [IgnoreTimestamps].
func (s *Sorter[M, N]) values(ctx context.Context, expr db.Expr) db.Values {
	values := db.Values{s.column: expr}
	if s.ignoreTimestamps && s.timestamped {
		values["updated_at"] = db.Raw(db.From(ctx).Dialect().Quote("updated_at"))
	}

	return values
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

		q := model.Query[M]().WhereIn(column, keys)
		if scope != nil {
			q = q.Scope(scope)
		}
		if _, err := q.Update(ctx, s.values(ctx, db.Raw(sql.String(), keys...))); err != nil {
			return err
		}
	}

	return nil
}

// shift moves the rows of m's group between the positions from and to,
// which hold one row each, one position toward from, and the row with key
// to to, with one UPDATE statement, like the Laravel package's increment
// and decrement:
//
//	update tasks set position = case when id = ? then 5 else position - 1 end where project_id = ? and position between 2 and 5
func (s *Sorter[M, N]) shift(ctx context.Context, m *M, key any, from, to int64) error {
	dialect := db.From(ctx).Dialect()
	step := " - 1"
	if to < from {
		step = " + 1"
	}
	expr := db.Raw("case when "+dialect.Quote(s.key)+" = ? then "+strconv.FormatInt(to, 10)+" else "+dialect.Quote(s.column)+step+" end", key)
	_, err := s.query(m).WhereBetween(s.column, min(from, to), max(from, to)).Update(ctx, s.values(ctx, expr))

	return err
}
