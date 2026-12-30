// Package storetest runs a test against every supported database.
package storetest

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	_ "time/tzdata" // Windows has no time zones of its own.

	"github.com/emresimseeek/kura/internal/store"
)

// Main runs the tests of a package and then removes what they shared. Packages
// that use Each call it from TestMain.
//
// The server stands in St. John's: for some hours of a day its date is another
// one than in UTC, its offset has half an hour, and its clocks change. So a date
// that is taken from the server and not from a person comes out wrong.
func Main(m *testing.M) int {
	inMain = true
	var err error
	if time.Local, err = time.LoadLocation(Zone); err != nil {
		panic(err)
	}
	defer cleanupPostgres()
	return m.Run()
}

// Zone is where servers stand in tests.
const Zone = "America/St_Johns"

var inMain bool

// Each runs fn on SQLite, and on PostgreSQL when KURA_TEST_POSTGRES_URL points
// at a server where databases may be created. The tables are there already. The
// test runs beside others, so all it shares with them is the program.
func Each(t *testing.T, fn func(t *testing.T, db *store.DB)) {
	t.Helper()
	if !inMain {
		t.Fatal("the package needs a TestMain that calls storetest.Main")
	}
	t.Parallel()
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			if d == store.Postgres {
				serverOrSkip(t)
				name, err := migratedTemplate()
				if err != nil {
					t.Fatal(err)
				}
				fn(t, checkoutPostgres(t, name))
				return
			}
			raw, err := migratedFile()
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, fileName), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			fn(t, sqlite(t, dir))
		})
	}
}

// Empty makes a database without tables, and skips the test when there is no
// server for it.
func Empty(t *testing.T, d store.Dialect) *store.DB {
	t.Helper()
	if d == store.Postgres {
		serverOrSkip(t)
		return postgres(t, "template1")
	}
	return sqlite(t, t.TempDir())
}

// fileName is how store.Open calls the database in its folder.
const fileName = "kura.db"

// migratedFile is a SQLite database with all tables. The migrations run once,
// and each test gets a copy.
var migratedFile = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "kura-test-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := migrated("", dir); err != nil {
		return nil, err
	}
	// Closing it has put everything into the one file.
	if _, err := os.Stat(filepath.Join(dir, fileName+"-wal")); !os.IsNotExist(err) {
		return nil, fmt.Errorf("the database is still open: %w", err)
	}
	return os.ReadFile(filepath.Join(dir, fileName))
})

// template is the same for PostgreSQL: the server copies it for each test.
var template struct {
	once sync.Once
	name string
	err  error
}

func migratedTemplate() (string, error) {
	template.once.Do(func() {
		name := newName()
		if template.err = onServer(context.Background(), "CREATE DATABASE "+name); template.err != nil {
			return
		}
		template.name = name
		var address string
		if address, template.err = addressOf(name); template.err == nil {
			template.err = migrated(address, "")
		}
	})
	return template.name, template.err
}

func migrated(address, dir string) error {
	ctx := context.Background()
	db, err := store.Open(ctx, address, dir)
	if err != nil {
		return err
	}
	err = db.Migrate(ctx)
	if closed := db.Close(); err == nil {
		err = closed
	}
	return err
}

func sqlite(t *testing.T, dir string) *store.DB {
	t.Helper()
	db, err := store.Open(t.Context(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func postgres(t *testing.T, from string) *store.DB {
	t.Helper()
	name := newName()
	if err := onServer(t.Context(), "CREATE DATABASE "+name+" TEMPLATE "+from); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := onServer(context.Background(), dropDatabase(name)); err != nil {
			t.Error(err)
		}
	})
	address, err := addressOf(name)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), address, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func serverAddress() string { return os.Getenv("KURA_TEST_POSTGRES_URL") }

func serverOrSkip(t *testing.T) {
	t.Helper()
	if serverAddress() == "" {
		t.Skip("KURA_TEST_POSTGRES_URL is not set")
	}
}

func newName() string { return "kura_test_" + strings.ReplaceAll(store.NewID(), "-", "") }

func dropDatabase(name string) string { return "DROP DATABASE " + name + " WITH (FORCE)" }

func addressOf(name string) (string, error) {
	u, err := url.Parse(serverAddress())
	if err != nil {
		return "", err
	}
	u.Path = "/" + name
	return u.String(), nil
}

// pgEntry is a reusable migrated PostgreSQL database with a warm connection pool.
type pgEntry struct {
	name      string
	db        *store.DB
	schemaMD5 string
}

type pgState struct {
	SchemaMD5  string `db:"schema_md5"`
	HasTemp    bool   `db:"has_temp"`
	HasLock    bool   `db:"has_lock"`
	HasStat    bool   `db:"has_stat"`
	OtherConns int    `db:"other_conns"`
}

// schemaCheckSQL fingerprints the schema, schema_migrations, temp relations,
// advisory locks, column statistics, and other client backends in a single round-trip.
// It uses pg_stats instead of pg_statistic so non-superuser test roles can read it.
const schemaCheckSQL = `SELECT
	md5(
		COALESCE((
			SELECT string_agg(nspname::text, ',' ORDER BY nspname)
			FROM pg_catalog.pg_namespace
			WHERE nspname NOT LIKE 'pg_temp_%' AND nspname NOT LIKE 'pg_toast_temp_%'
		), '')
		|| '|' ||
		COALESCE((
			SELECT string_agg(oid::text || ':' || relname::text || ':' || relkind::text || ':' || relnatts::text || ':' || relpersistence::text || ':' || relhasrules::text || ':' || relhastriggers::text || ':' || relrowsecurity::text, ',' ORDER BY oid)
			FROM pg_catalog.pg_class
			WHERE relnamespace = current_schema()::regnamespace
		), '')
		|| '|' ||
		COALESCE((
			SELECT string_agg(a.attrelid::text || ':' || a.attnum::text || ':' || a.attname::text || ':' || a.atttypid::text || ':' || a.attlen::text || ':' || a.attnotnull::text || ':' || a.atthasdef::text || ':' || a.attidentity::text || ':' || a.attgenerated::text || ':' || a.attisdropped::text, ',' ORDER BY a.attrelid, a.attnum)
			FROM pg_catalog.pg_attribute a
			JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
			WHERE c.relnamespace = current_schema()::regnamespace AND a.attnum > 0
		), '')
		|| '|' ||
		COALESCE((
			SELECT string_agg(oid::text || ':' || conrelid::text || ':' || conname::text || ':' || contype::text || ':' || convalidated::text, ',' ORDER BY oid)
			FROM pg_catalog.pg_constraint
			WHERE connamespace = current_schema()::regnamespace
		), '')
		|| '|' ||
		COALESCE((
			SELECT string_agg(i.indexrelid::text || ':' || i.indrelid::text || ':' || i.indisunique::text || ':' || i.indisprimary::text || ':' || i.indisvalid::text || ':' || i.indkey::text || ':' || COALESCE(pg_get_expr(i.indpred, i.indrelid), '') || ':' || COALESCE(pg_get_expr(i.indexprs, i.indrelid), ''), ',' ORDER BY i.indexrelid)
			FROM pg_catalog.pg_index i
			JOIN pg_catalog.pg_class c ON c.oid = i.indrelid
			WHERE c.relnamespace = current_schema()::regnamespace
		), '')
		|| '|' ||
		COALESCE((
			SELECT string_agg(t.oid::text || ':' || t.tgrelid::text || ':' || t.tgname::text || ':' || t.tgenabled::text, ',' ORDER BY t.oid)
			FROM pg_catalog.pg_trigger t
			JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid
			WHERE c.relnamespace = current_schema()::regnamespace AND NOT t.tgisinternal
		), '')
		|| '|' ||
		COALESCE((
			SELECT COUNT(*)::text || ':' || COALESCE(string_agg(version::text, ',' ORDER BY version), '')
			FROM schema_migrations
		), '')
	) AS schema_md5,
	EXISTS (SELECT 1 FROM pg_catalog.pg_class WHERE relpersistence = 't') AS has_temp,
	EXISTS (SELECT 1 FROM pg_catalog.pg_locks WHERE locktype = 'advisory' AND database = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database())) AS has_lock,
	EXISTS (SELECT 1 FROM pg_catalog.pg_stats WHERE schemaname = current_schema()) AS has_stat,
	(SELECT COUNT(*) FROM pg_catalog.pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() AND backend_type = 'client backend') AS other_conns`

// resetTablesSQL truncates only tables that contain rows in a single constant
// statement so pgx's statement cache is not polluted with per-test table subsets.
const resetTablesSQL = `DO $$
DECLARE
	tbl text;
	dirty text[] := ARRAY[]::text[];
	has_row boolean;
BEGIN
	FOR tbl IN
		SELECT tablename::text
		FROM pg_catalog.pg_tables
		WHERE schemaname = current_schema() AND tablename <> 'schema_migrations'
		ORDER BY tablename
	LOOP
		EXECUTE format('SELECT EXISTS (SELECT 1 FROM %I)', tbl) INTO has_row;
		IF has_row THEN
			dirty := array_append(dirty, tbl);
		END IF;
	END LOOP;
	IF array_length(dirty, 1) > 0 THEN
		EXECUTE 'TRUNCATE TABLE ' || (SELECT string_agg(quote_ident(t), ', ') FROM unnest(dirty) AS t) || ' CASCADE';
	END IF;
END $$`

var (
	admin struct {
		mu   sync.Mutex
		addr string
		db   *store.DB
	}
	pgPool struct {
		mu    sync.Mutex
		addr  string
		idle  []*pgEntry
		total int
	}
)

// pgPoolLimit caps reusable databases so pooled bursts stay comfortably below
// PostgreSQL's default max_connections of 100 (pgMaxOpenConns is 10).
func pgPoolLimit() int {
	return min(max(runtime.GOMAXPROCS(0), 2), 6)
}

func checkoutPostgres(t *testing.T, from string) *store.DB {
	t.Helper()
	addr := serverAddress()
	pgPool.mu.Lock()
	if pgPool.addr != "" && pgPool.addr != addr {
		pgPool.mu.Unlock()
		return postgres(t, from)
	}
	if pgPool.addr == "" {
		pgPool.addr = addr
	}
	if n := len(pgPool.idle); n > 0 {
		entry := pgPool.idle[n-1]
		pgPool.idle = pgPool.idle[:n-1]
		pgPool.mu.Unlock()
		t.Cleanup(func() { releasePostgres(t, entry) })
		return entry.db
	}
	if pgPool.total >= pgPoolLimit() {
		pgPool.mu.Unlock()
		return postgres(t, from)
	}
	pgPool.total++
	pgPool.mu.Unlock()

	name := newName()
	if err := onServer(t.Context(), "CREATE DATABASE "+name+" TEMPLATE "+from); err != nil {
		pgPool.mu.Lock()
		pgPool.total--
		pgPool.mu.Unlock()
		t.Fatal(err)
	}
	address, err := addressOf(name)
	if err != nil {
		discardRawPostgres(t, name, nil)
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), address, "")
	if err != nil {
		discardRawPostgres(t, name, nil)
		t.Fatal(err)
	}
	entry, err := inspectPostgres(t.Context(), name, db)
	if err != nil {
		discardRawPostgres(t, name, db)
		t.Fatal(err)
	}
	t.Cleanup(func() { releasePostgres(t, entry) })
	return entry.db
}

func inspectPostgres(ctx context.Context, name string, db *store.DB) (*pgEntry, error) {
	var st pgState
	if err := db.Q().Get(ctx, &st, schemaCheckSQL); err != nil {
		return nil, err
	}
	return &pgEntry{name: name, db: db, schemaMD5: st.SchemaMD5}, nil
}

func releasePostgres(t *testing.T, entry *pgEntry) {
	if t.Failed() {
		t.Log("discard postgres test database: test failed")
		discardRawPostgres(t, entry.name, entry.db)
		return
	}
	if inUse := entry.db.Stats().InUse; inUse > 0 {
		t.Logf("discard postgres test database: %d connections still in use", inUse)
		discardRawPostgres(t, entry.name, entry.db)
		return
	}
	reason, err := resetPostgres(context.Background(), entry)
	if err != nil {
		t.Error(err)
		discardRawPostgres(t, entry.name, entry.db)
		return
	}
	if reason != "" {
		t.Logf("discard postgres test database: %s", reason)
		discardRawPostgres(t, entry.name, entry.db)
		return
	}
	pgPool.mu.Lock()
	pgPool.idle = append(pgPool.idle, entry)
	pgPool.mu.Unlock()
}

// resetPostgres checks whether entry can be reused and clears its data.
// It returns a non-empty reason for an ordinary discard, or a non-nil err for
// an unexpected SQL error.
func resetPostgres(ctx context.Context, entry *pgEntry) (reason string, err error) {
	if entry.db.Closed() {
		return "database was closed", nil
	}
	var st pgState
	if err := entry.db.Q().Get(ctx, &st, schemaCheckSQL); err != nil {
		if entry.db.Closed() {
			return "database was closed", nil
		}
		return "", fmt.Errorf("check postgres test database: %w", err)
	}
	if reason := discardReason(st, entry.schemaMD5, entry.db.Stats()); reason != "" {
		return reason, nil
	}
	if err := entry.db.Q().Exec(ctx, resetTablesSQL); err != nil {
		if entry.db.Closed() {
			return "database was closed", nil
		}
		return "", fmt.Errorf("reset postgres test database: %w", err)
	}
	if inUse := entry.db.Stats().InUse; inUse > 0 {
		return fmt.Sprintf("%d connections still in use after reset", inUse), nil
	}
	entry.db.ResetSearchWords()
	return "", nil
}

func discardReason(st pgState, wantSchema string, stats sql.DBStats) string {
	switch {
	case stats.InUse > 0:
		return fmt.Sprintf("%d connections still in use", stats.InUse)
	case st.SchemaMD5 != wantSchema:
		return "schema changed"
	case st.HasTemp:
		return "temporary table present"
	case st.HasLock:
		return "advisory lock held"
	case st.HasStat:
		return "column statistics present"
	case st.OtherConns > max(stats.OpenConnections-1, 0):
		n := st.OtherConns - max(stats.OpenConnections-1, 0)
		if n == 1 {
			return "1 foreign connection open"
		}
		return fmt.Sprintf("%d foreign connections open", n)
	default:
		return ""
	}
}

func discardRawPostgres(t *testing.T, name string, db *store.DB) {
	if db != nil {
		db.Close()
	}
	err := onServer(context.Background(), dropDatabase(name))
	pgPool.mu.Lock()
	pgPool.total--
	pgPool.mu.Unlock()
	if err != nil {
		t.Error(err)
	}
}

func cleanupPostgres() {
	pgPool.mu.Lock()
	idle := pgPool.idle
	pgPool.idle = nil
	pgPool.total -= len(idle)
	pgPool.addr = ""
	pgPool.mu.Unlock()

	for _, entry := range idle {
		entry.db.Close()
		if err := onServer(context.Background(), dropDatabase(entry.name)); err != nil {
			fmt.Fprintln(os.Stderr, "drop test database:", err)
		}
	}
	if template.name != "" {
		if err := onServer(context.Background(), dropDatabase(template.name)); err != nil {
			fmt.Fprintln(os.Stderr, "drop the template:", err)
		}
	}
	admin.mu.Lock()
	if admin.db != nil {
		admin.db.Close()
		admin.db = nil
		admin.addr = ""
	}
	admin.mu.Unlock()
}

// onServer runs a statement outside of the databases of the tests, reusing a
// single admin connection pool so CREATE/DROP DATABASE do not reopen one each time.
func onServer(ctx context.Context, statement string) error {
	addr := serverAddress()
	admin.mu.Lock()
	if admin.addr != "" && admin.addr != addr {
		admin.mu.Unlock()
		db, err := store.Open(ctx, addr, "")
		if err != nil {
			return err
		}
		defer db.Close()
		return db.Q().Exec(ctx, statement)
	}
	if admin.db == nil {
		db, err := store.Open(ctx, addr, "")
		if err != nil {
			admin.mu.Unlock()
			return err
		}
		admin.db = db
		admin.addr = addr
	}
	err := admin.db.Q().Exec(ctx, statement)
	admin.mu.Unlock()
	return err
}
