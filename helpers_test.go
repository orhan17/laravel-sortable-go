package sortable_test

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/schema"

	sortable "github.com/orhan17/laravel-sortable-go"
)

// Item is a model whose whole table is one list, with the Laravel package's
// default column name and an int position.
type Item struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	OrderColumn int       `json:"order_column"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

var items = sortable.New("order_column", func(i *Item) *int { return &i.OrderColumn })

func (i *Item) Creating(ctx context.Context) error {
	return items.Creating(ctx, i)
}

// Task is a model with one list per project, and one for tasks without a
// project.
type Task struct {
	ID        int64     `json:"id"`
	ProjectID *int64    `json:"project_id"`
	Code      string    `json:"code"`
	Position  int64     `json:"position"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

var tasks = sortable.New("position", func(t *Task) *int64 { return &t.Position }).GroupBy("project_id")

func (t *Task) Creating(ctx context.Context) error {
	return tasks.Creating(ctx, t)
}

// Rank is a named position type.
type Rank int32

// Note is a model with a custom group query, a named position type, kept
// timestamps and no position when it's created.
type Note struct {
	ID        int64     `json:"id"`
	Board     string    `json:"board"`
	Archived  bool      `json:"archived"`
	Rank      Rank      `json:"rank"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

var notes = sortable.New("rank", func(n *Note) *Rank { return &n.Rank }).
	Group(func(q *model.Builder[Note], n *Note) *model.Builder[Note] {
		return q.WhereEq("board", n.Board).WhereEq("archived", n.Archived)
	}).
	SortWhenCreating(false).
	IgnoreTimestamps()

func (n *Note) Creating(ctx context.Context) error {
	return notes.Creating(ctx, n)
}

// Slot is a model without timestamps, grouped by a column that isn't a
// pointer.
type Slot struct {
	ID       int64  `json:"id"`
	Shelf    string `json:"shelf"`
	Position int16  `json:"position"`
}

var slots = sortable.New("position", func(s *Slot) *int16 { return &s.Position }).GroupBy("shelf").IgnoreTimestamps()

func (s *Slot) Creating(ctx context.Context) error {
	return slots.Creating(ctx, s)
}

func createTables(ctx context.Context) error {
	err := schema.Create(ctx, "slots", func(table *schema.Blueprint) {
		table.ID()
		table.String("shelf")
		table.SmallInteger("position")
	})
	if err != nil {
		return err
	}
	err = schema.Create(ctx, "items", func(table *schema.Blueprint) {
		table.ID()
		table.String("name")
		table.Integer("order_column")
		table.Timestamps()
	})
	if err != nil {
		return err
	}
	err = schema.Create(ctx, "tasks", func(table *schema.Blueprint) {
		table.ID()
		table.BigInteger("project_id").Nullable()
		table.String("code")
		table.BigInteger("position")
		table.Timestamps()
		table.Index("project_id", "position")
	})
	if err != nil {
		return err
	}

	return schema.Create(ctx, "notes", func(table *schema.Blueprint) {
		table.ID()
		table.String("board")
		table.Boolean("archived")
		table.Integer("rank")
		table.Timestamps()
	})
}

func dropTables(ctx context.Context) error {
	for _, table := range []string{"items", "tasks", "notes", "slots"} {
		if err := schema.DropIfExists(ctx, table); err != nil {
			return err
		}
	}

	return nil
}

// databases returns the DATABASE_URL of each database the tests run on:
// a SQLite file always, and PostgreSQL, MySQL and MariaDB when their URLs
// are set:
//
//	SORTABLE_TEST_POSTGRES_URL=postgres://postgres:secret@127.0.0.1:5432/sortable?sslmode=disable
//	SORTABLE_TEST_MYSQL_URL=mysql://root:secret@127.0.0.1:3306/sortable
//	SORTABLE_TEST_MARIADB_URL=mariadb://root:secret@127.0.0.1:3307/sortable
func databases(t *testing.T) map[string]string {
	urls := map[string]string{"sqlite": "sqlite:" + filepath.Join(t.TempDir(), "database.sqlite")}
	for name, env := range map[string]string{
		"postgres": "SORTABLE_TEST_POSTGRES_URL",
		"mysql":    "SORTABLE_TEST_MYSQL_URL",
		"mariadb":  "SORTABLE_TEST_MARIADB_URL",
	} {
		if u := os.Getenv(env); u != "" {
			urls[name] = u
		}
	}

	return urls
}

// eachDatabase runs test on a fresh application for every database, with
// every query of the test in a transaction that rolls back.
func eachDatabase(t *testing.T, test func(t *testing.T, client *laraveltest.Client)) {
	t.Helper()

	urls := databases(t)
	for _, name := range slices.Sorted(maps.Keys(urls)) {
		t.Run(name, func(t *testing.T) {
			test(t, newClient(t, urls[name], laraveltest.RefreshDatabase))
		})
	}
}

// newClient returns a client of an application on the database at url,
// prepared with refresh, with listeners.
func newClient(t testing.TB, url string, refresh laraveltest.Option, listeners ...laravel.Listener) *laraveltest.Client {
	t.Helper()

	return laraveltest.New(t, laravel.Options{
		Drivers:    []db.Driver{sqlite.Driver, postgres.Driver, mysql.Driver},
		Listeners:  listeners,
		Migrations: []db.Migration{{Name: "0001_01_01_000000_create_sortable_tables", Run: createTables}},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": url}), refresh)
}

// newClientWith returns a client of an application on an in-memory SQLite
// database with listener, which runs at dispatch, inside the transaction.
func newClientWith[E any](t testing.TB, listener func(ctx context.Context, e E) error) *laraveltest.Client {
	t.Helper()

	return laraveltest.New(t, laravel.Options{
		Drivers:    []db.Driver{sqlite.Driver},
		Listeners:  []laravel.Listener{laravel.ListenAtDispatch(listener)},
		Migrations: []db.Migration{{Name: "0001_01_01_000000_create_sortable_tables", Run: createTables}},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}), laraveltest.RefreshDatabase)
}

func create[M any](t testing.TB, ctx context.Context, models ...*M) {
	t.Helper()

	for _, m := range models {
		if err := model.Create(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
}

func createItems(t testing.TB, ctx context.Context, names ...string) []Item {
	t.Helper()

	created := make([]Item, len(names))
	for i, name := range names {
		created[i] = Item{Name: name}
		create(t, ctx, &created[i])
	}

	return created
}

func project(id int64) *int64 {
	return &id
}

func createTasks(t testing.TB, ctx context.Context, projectID *int64, codes ...string) []Task {
	t.Helper()

	created := make([]Task, len(codes))
	for i, code := range codes {
		created[i] = Task{ProjectID: projectID, Code: code}
		create(t, ctx, &created[i])
	}

	return created
}

// itemOrder returns the names of the items ordered by position, each with
// its position.
func itemOrder(t testing.TB, ctx context.Context) []string {
	t.Helper()

	stored, err := model.Query[Item]().Scope(items.Ordered).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	order := make([]string, len(stored))
	for i, item := range stored {
		order[i] = item.Name + ":" + itoa(int64(item.OrderColumn))
	}

	return order
}

// taskOrder returns the codes of the tasks of a project ordered by position,
// each with its position.
func taskOrder(t testing.TB, ctx context.Context, projectID *int64) []string {
	t.Helper()

	stored, err := model.Query[Task]().Scope(tasks.InGroup(&Task{ProjectID: projectID})).Scope(tasks.Ordered).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	order := make([]string, len(stored))
	for i, task := range stored {
		order[i] = task.Code + ":" + itoa(task.Position)
	}

	return order
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}

func assertOrder(t testing.TB, got []string, want ...string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Fatalf("order\n got %v\nwant %v", got, want)
	}
}
