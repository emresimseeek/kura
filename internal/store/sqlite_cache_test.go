package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jmoiron/sqlx"
)

func openTestSQLiteCacheDB(t *testing.T, path string, capacity int) (*sqlx.DB, *DB) {
	t.Helper()
	dsn := "file:" + path + "?_txlock=immediate&_busy_timeout=10000&_journal_mode=WAL&_synchronous=NORMAL&_foreign_keys=on"
	connector, err := newSQLiteConnector(dsn, capacity)
	if err != nil {
		t.Fatal(err)
	}
	x := sqlx.NewDb(sql.OpenDB(connector), "sqlite")
	x.SetMaxOpenConns(4)
	x.SetMaxIdleConns(4)
	if err := x.PingContext(t.Context()); err != nil {
		x.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { x.Close() })
	return x, &DB{x: x, Dialect: SQLite, Path: path, words: newWordIndex()}
}

func TestSQLiteCacheTransactionsAndNestedQueries(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if err := db.Q().Exec(ctx, `CREATE TABLE items (id INTEGER PRIMARY KEY, val TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}

	// Outside transactions, repeated INSERT/UPDATE/SELECT/DELETE reuse cached statements.
	for i := 1; i <= 5; i++ {
		if err := db.Q().Exec(ctx, `INSERT INTO items (id, val) VALUES (?, ?)`, i, fmt.Sprintf("v%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	var got string
	if err := db.Q().Get(ctx, &got, `SELECT val FROM items WHERE id = ?`, 3); err != nil || got != "v3" {
		t.Fatalf("outside tx get = %q, %v", got, err)
	}
	if err := db.Q().Exec(ctx, `UPDATE items SET val = ? WHERE id = ?`, "v3b", 3); err != nil {
		t.Fatal(err)
	}
	if err := db.Q().Get(ctx, &got, `SELECT val FROM items WHERE id = ?`, 3); err != nil || got != "v3b" {
		t.Fatalf("outside tx get after update = %q, %v", got, err)
	}
	// DML RETURNING through both Exec and Query paths.
	var returned string
	if err := db.Q().Get(ctx, &returned, `INSERT INTO items (id, val) VALUES (?, ?) RETURNING val`, 6, "v6"); err != nil || returned != "v6" {
		t.Fatalf("returning get = %q, %v", returned, err)
	}
	if err := db.Q().Exec(ctx, `DELETE FROM items WHERE id = ?`, 6); err != nil {
		t.Fatal(err)
	}

	// Rolled-back transaction must not leave stale state or break cached statements.
	rollbackErr := errors.New("rollback")
	err = db.Tx(ctx, func(q *Q) error {
		if err := q.Exec(ctx, `INSERT INTO items (id, val) VALUES (?, ?)`, 7, "temp"); err != nil {
			return err
		}
		if err := q.Get(ctx, &got, `SELECT val FROM items WHERE id = ?`, 7); err != nil || got != "temp" {
			return fmt.Errorf("inside rollback tx get = %q, %v", got, err)
		}
		return rollbackErr
	})
	if !errors.Is(err, rollbackErr) {
		t.Fatalf("rollback tx err = %v", err)
	}
	if err := db.Q().Get(ctx, &got, `SELECT val FROM items WHERE id = ?`, 7); !NotFound(err) {
		t.Fatalf("after rollback expected not found, got %q, %v", got, err)
	}

	// Inside Tx, nested query with the exact same SQL string must not collide.
	const sameSQL = `SELECT val FROM items WHERE id = ?`
	if err := db.Tx(ctx, func(q *Q) error {
		if err := q.Exec(ctx, `UPDATE items SET val = ? WHERE id = ?`, "committed", 1); err != nil {
			return err
		}
		var outer, inner string
		if err := q.ScanRows(ctx, sameSQL, func(scan func(dest ...any) error) (bool, error) {
			if err := scan(&outer); err != nil {
				return false, err
			}
			if err := q.Get(ctx, &inner, sameSQL, 2); err != nil {
				return false, err
			}
			return true, nil
		}, 1); err != nil {
			return err
		}
		if outer != "committed" || inner != "v2" {
			return fmt.Errorf("nested same-SQL got outer=%q inner=%q", outer, inner)
		}
		// Early stop in ScanRows must reset the statement cleanly for reuse.
		var first int
		if err := q.ScanRows(ctx, `SELECT id FROM items ORDER BY id`, func(scan func(dest ...any) error) (bool, error) {
			return false, scan(&first)
		}); err != nil {
			return err
		}
		if first != 1 {
			return fmt.Errorf("early stop first=%d, want 1", first)
		}
		var ids []int
		if err := q.Select(ctx, &ids, `SELECT id FROM items ORDER BY id`); err != nil {
			return err
		}
		if len(ids) != 5 {
			return fmt.Errorf("after early stop got %v, want 5 rows", ids)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// ReadTx sees committed state using the same cached SQL.
	if err := db.ReadTx(ctx, func(q *Q) error {
		var v string
		if err := q.Get(ctx, &v, sameSQL, 1); err != nil {
			return err
		}
		if v != "committed" {
			return fmt.Errorf("ReadTx got %q, want committed", v)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Unique constraint error and canceled context must not poison cached statements.
	if err := db.Q().Exec(ctx, `INSERT INTO items (id, val) VALUES (?, ?)`, 1, "dup"); !Conflict(err) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if err := db.Q().Exec(ctx, `INSERT INTO items (id, val) VALUES (?, ?)`, 8, "after-conflict"); err != nil {
		t.Fatalf("insert after conflict failed: %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := db.Q().Get(canceled, &got, sameSQL, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if err := db.Q().Get(ctx, &got, sameSQL, 8); err != nil || got != "after-conflict" {
		t.Fatalf("get after cancel = %q, %v", got, err)
	}
}

func TestSQLiteCacheAfterSchemaChange(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "kura.db")
	db1, err := OpenFile(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db1.Close()
	db2, err := OpenFile(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	if err := db1.Q().Exec(ctx, `CREATE TABLE docs (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	// Warm statements on db1.
	if err := db1.Q().Exec(ctx, `INSERT INTO docs (id, name) VALUES (?, ?)`, 1, "one"); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := db1.Q().Get(ctx, &name, `SELECT name FROM docs WHERE id = ?`, 1); err != nil || name != "one" {
		t.Fatalf("initial get = %q, %v", name, err)
	}
	if err := db1.Q().ScanRows(ctx, `SELECT * FROM docs WHERE id = ?`, func(scan func(dest ...any) error) (bool, error) {
		var id int
		var n string
		return true, scan(&id, &n)
	}, 1); err != nil {
		t.Fatal(err)
	}

	// Alter schema from a second connection while db1 keeps cached statements.
	if err := db2.Q().Exec(ctx, `ALTER TABLE docs ADD COLUMN extra TEXT NOT NULL DEFAULT 'added'`); err != nil {
		t.Fatal(err)
	}
	if err := db1.Q().Exec(ctx, `INSERT INTO docs (id, name) VALUES (?, ?)`, 2, "two"); err != nil {
		t.Fatalf("cached insert after ALTER TABLE failed: %v", err)
	}
	if err := db1.Q().Get(ctx, &name, `SELECT name FROM docs WHERE id = ?`, 2); err != nil || name != "two" {
		t.Fatalf("cached select after ALTER TABLE = %q, %v", name, err)
	}
	var row struct {
		ID    int    `db:"id"`
		Name  string `db:"name"`
		Extra string `db:"extra"`
	}
	if err := db1.Q().Get(ctx, &row, `SELECT * FROM docs WHERE id = ?`, 2); err != nil {
		t.Fatalf("cached SELECT * after ALTER TABLE failed: %v", err)
	}
	if row.ID != 2 || row.Name != "two" || row.Extra != "added" {
		t.Fatalf("cached SELECT * got %+v", row)
	}
	if err := db1.Q().ScanRows(ctx, `SELECT * FROM docs WHERE id = ?`, func(scan func(dest ...any) error) (bool, error) {
		return false, nil
	}, 2); err != nil {
		t.Fatal(err)
	}

	// Drop and recreate the table on db2; db1 must fail cleanly then recover.
	if err := db2.Q().Exec(ctx, `DROP TABLE docs`); err != nil {
		t.Fatal(err)
	}
	if err := db1.Q().Get(ctx, &name, `SELECT name FROM docs WHERE id = ?`, 2); err == nil {
		t.Fatal("expected error after DROP TABLE")
	}
	if err := db2.Q().Exec(ctx, `CREATE TABLE docs (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := db1.Q().Exec(ctx, `INSERT INTO docs (id, name) VALUES (?, ?)`, 3, "reborn"); err != nil {
		t.Fatalf("insert after recreate failed: %v", err)
	}
	if err := db1.Q().Get(ctx, &name, `SELECT name FROM docs WHERE id = ?`, 3); err != nil || name != "reborn" {
		t.Fatalf("get after recreate = %q, %v", name, err)
	}
}

func TestSQLiteCacheBoundAndEviction(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "bound.db")
	x, _ := openTestSQLiteCacheDB(t, path, 3)

	c, err := x.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	if _, err := c.ExecContext(ctx, `CREATE TABLE kv (k TEXT PRIMARY KEY, v INT)`); err != nil {
		t.Fatal(err)
	}
	var sc *sqliteConn
	if err := c.Raw(func(dc any) error {
		var ok bool
		sc, ok = dc.(*sqliteConn)
		if !ok {
			return fmt.Errorf("got %T, want *sqliteConn", dc)
		}
		if sc.Unwrap() == nil {
			return errors.New("Unwrap returned nil")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	queries := []string{
		`SELECT 1 AS a`,
		`SELECT 2 AS b`,
		`SELECT 3 AS c`,
		`SELECT 4 AS d`,
		`SELECT 5 AS e`,
	}
	for i, q := range queries {
		var n int
		if err := c.QueryRowContext(ctx, q).Scan(&n); err != nil || n != i+1 {
			t.Fatalf("query %q = %d, %v", q, n, err)
		}
		if got := len(sc.entries); got > 3 || sc.order.Len() != got {
			t.Fatalf("cache exceeded bound: map=%d list=%d", got, sc.order.Len())
		}
	}
	// Cache should hold the 3 most recent queries (queries[2..4]).
	for _, q := range queries[:2] {
		if _, ok := sc.entries[q]; ok {
			t.Fatalf("expected %q to be evicted", q)
		}
	}
	// Promote queries[2], then add a new query: queries[3] must be evicted instead of queries[2].
	var n int
	if err := c.QueryRowContext(ctx, queries[2]).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if err := c.QueryRowContext(ctx, `SELECT 6 AS f`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, ok := sc.entries[queries[2]]; !ok {
		t.Fatalf("expected promoted query %q to stay cached", queries[2])
	}
	if _, ok := sc.entries[queries[3]]; ok {
		t.Fatalf("expected LRU query %q to be evicted", queries[3])
	}
	if len(sc.entries) != 3 || sc.order.Len() != 3 {
		t.Fatalf("cache size = %d/%d, want 3/3", len(sc.entries), sc.order.Len())
	}

	// Non-cacheable statements (multi-statement, DDL, PRAGMA, oversized) must bypass the cache.
	oversized := `SELECT '` + strings.Repeat("x", sqliteStatementCacheMaxQueryBytes) + `'`
	for _, skip := range []string{
		`INSERT INTO kv (k, v) VALUES ('a', 1); INSERT INTO kv (k, v) VALUES ('b', 2)`,
		`PRAGMA user_version = 1`,
		oversized,
	} {
		if _, err := c.ExecContext(ctx, skip); err != nil {
			t.Fatalf("uncached query failed: %v", err)
		}
		if _, ok := sc.entries[skip]; ok {
			t.Fatalf("non-cacheable query entered cache: %.40q", skip)
		}
	}
	if len(sc.entries) != 3 {
		t.Fatalf("non-cacheable queries altered cache size: got %d, want 3", len(sc.entries))
	}

	// Verify closing the pool closes cached statements and marks the connection invalid.
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := x.Close(); err != nil {
		t.Fatal(err)
	}
	if len(sc.entries) != 0 || sc.order.Len() != 0 {
		t.Fatalf("Close left %d/%d cached entries", len(sc.entries), sc.order.Len())
	}
	if sc.IsValid() {
		t.Fatal("closed connection reported IsValid() = true")
	}
}

func TestSQLiteCacheManyConnections(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "concurrent.db")
	x, db := openTestSQLiteCacheDB(t, path, 8)
	x.SetMaxOpenConns(8)
	x.SetMaxIdleConns(8)

	if err := db.Q().Exec(ctx, `CREATE TABLE counts (id INTEGER PRIMARY KEY, n INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	const workers = 16
	const iters = 25
	for i := range workers {
		if err := db.Q().Exec(ctx, `INSERT INTO counts (id, n) VALUES (?, 0)`, i); err != nil {
			t.Fatal(err)
		}
	}

	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range iters {
				if err := db.Tx(ctx, func(q *Q) error {
					if err := q.Exec(ctx, `UPDATE counts SET n = n + 1 WHERE id = ?`, w); err != nil {
						return err
					}
					var n int
					if err := q.Get(ctx, &n, `SELECT n FROM counts WHERE id = ?`, w); err != nil {
						return err
					}
					if n != j+1 {
						return fmt.Errorf("worker %d iter %d got n=%d", w, j, n)
					}
					return nil
				}); err != nil {
					errs <- err
					return
				}
				// Mix in distinct queries to trigger LRU eviction across concurrent connections.
				var v int
				if err := db.Q().Get(ctx, &v, fmt.Sprintf(`SELECT n + %d FROM counts WHERE id = ?`, j%12), w); err != nil {
					errs <- err
					return
				}
				if err := db.ReadTx(ctx, func(q *Q) error {
					var got int
					return q.Get(ctx, &got, `SELECT n FROM counts WHERE id = ?`, w)
				}); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	var total int
	if err := db.Q().Get(ctx, &total, `SELECT SUM(n) FROM counts`); err != nil {
		t.Fatal(err)
	}
	if total != workers*iters {
		t.Fatalf("total = %d, want %d", total, workers*iters)
	}
}
