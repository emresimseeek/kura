// Package store opens the database, hides the differences between SQLite and
// PostgreSQL, and applies migrations.
package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"
	"modernc.org/sqlite"
)

type Dialect string

const (
	SQLite   Dialect = "sqlite"
	Postgres Dialect = "postgres"
)

func init() { sqlx.BindDriver("sqlite", sqlx.QUESTION) }

// DB is a connection pool. Queries use ? placeholders on both databases.
type DB struct {
	x        *sqlx.DB
	pgConfig *pgx.ConnConfig
	Dialect  Dialect
	// Path is the database file, empty for PostgreSQL.
	Path  string
	words *wordIndex
}

// pgStatementCacheCapacity keeps pgx's default of 512: service flows exceed
// 64 (and often 256) distinct queries per connection; 64 thrashes and forces
// Deallocate+Prepare round-trips.
const (
	pgMaxOpenConns           = 10
	pgMaxIdleConns           = 3
	pgConnMaxIdleTime        = 15 * time.Minute
	pgStatementCacheCapacity = 512
	pgConnectLimit           = time.Second
)

var pgConnectDelays = []time.Duration{
	100 * time.Millisecond,
	200 * time.Millisecond,
	400 * time.Millisecond,
}

func postgresConfig(databaseURL string) (*pgx.ConnConfig, error) {
	c, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	c.StatementCacheCapacity = pgStatementCacheCapacity
	return c, nil
}

// Open connects to PostgreSQL when databaseURL is set, otherwise to a SQLite
// file in dataDir.
func Open(ctx context.Context, databaseURL, dataDir string) (*DB, error) {
	if databaseURL == "" {
		return openSQLite(ctx, filepath.Join(dataDir, "kura.db"))
	}
	if !strings.HasPrefix(databaseURL, "postgres://") && !strings.HasPrefix(databaseURL, "postgresql://") {
		return nil, errors.New("KURA_DATABASE_URL must start with postgres://")
	}
	c, err := postgresConfig(databaseURL)
	if err != nil {
		return nil, err
	}
	// Compiling the query for a long list takes longer than running it. This is
	// not a startup parameter, because connection poolers refuse those.
	x := sqlx.NewDb(sql.OpenDB(connector{stdlib.GetConnector(*c, stdlib.OptionAfterConnect(func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "SET jit = off")
		return err
	}), stdlib.OptionShouldPing(maybeClosed))}), "pgx")
	x.SetMaxOpenConns(pgMaxOpenConns)
	x.SetMaxIdleConns(pgMaxIdleConns) // Keeps bursts warm while limiting idle memory.
	x.SetConnMaxIdleTime(pgConnMaxIdleTime)
	if err := x.PingContext(ctx); err != nil {
		x.Close()
		return nil, fmt.Errorf("connect to postgres: %w", err)
	}
	return &DB{x: x, pgConfig: c, Dialect: Postgres, words: newWordIndex()}, nil
}

// maybeClosed reports whether a connection from the pool should be asked before
// it is used. After a restart of PostgreSQL all of them are closed, and a request
// must not find out. Asking always would double the time of short queries.
func maybeClosed(_ context.Context, p stdlib.ShouldPingParams) bool {
	return p.IdleDuration > time.Second || waiting(p.Conn.PgConn().Conn())
}

// connector opens connections that tell the pool when they are closed. The driver
// closes one when its request is canceled. The pool would hand it to the next
// request that waits, which fails after getting three of them.
type connector struct{ driver.Connector }

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	opened, err := c.connect(ctx)
	if err != nil {
		return nil, err
	}
	return conn{opened.(*stdlib.Conn)}, nil
}

// connect retries transient DNS and dial failures while opening a new
// PostgreSQL connection. Nothing has been sent to the database yet.
func (c connector) connect(ctx context.Context) (driver.Conn, error) {
	start := time.Now()
	for i := 0; ; i++ {
		opened, err := c.Connector.Connect(ctx)
		if err == nil {
			return opened, nil
		}
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil, ctx.Err()
			}
			return nil, err
		}
		if i >= len(pgConnectDelays) || !Unreachable(err) {
			return nil, err
		}
		delay := pgConnectDelays[i]
		if pgConnectLimit-time.Since(start) < delay {
			return nil, err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil, ctx.Err()
			}
			return nil, err
		case <-timer.C:
		}
	}
}

type conn struct{ *stdlib.Conn }

func (c conn) IsValid() bool { return !c.Conn.Conn().IsClosed() }

func openSQLite(ctx context.Context, path string) (*DB, error) {
	if err := private(path); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("_txlock", "immediate")
	q.Set("_busy_timeout", "10000")
	q.Set("_journal_mode", "WAL")
	q.Set("_synchronous", "NORMAL")
	q.Set("_foreign_keys", "on")
	q.Add("_pragma", "cache_size(-8000)")
	dsn := (&url.URL{Scheme: "file", Opaque: (&url.URL{Path: path}).EscapedPath(), RawQuery: q.Encode()}).String()
	connector, err := newSQLiteConnector(dsn, sqliteStatementCacheCapacity)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	x := sqlx.NewDb(sql.OpenDB(connector), "sqlite")
	x.SetMaxOpenConns(4)
	x.SetMaxIdleConns(4) // A new connection reads the whole schema first.
	if err := x.PingContext(ctx); err != nil {
		x.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &DB{x: x, Dialect: SQLite, Path: path, words: newWordIndex()}, nil
}

// tempStoreDirMu guards SQLite's process-global sqlite3_temp_directory setting
// while CheckDumpInto runs so concurrent checks never clobber or delete it.
var tempStoreDirMu sync.Mutex

func setTempStoreDir(ctx context.Context, db *DB, dir string) error {
	escaped := strings.ReplaceAll(dir, "'", "''")
	return db.Q().Exec(ctx, "PRAGMA temp_store_directory = '"+escaped+"'")
}

// openTempSQLite opens a single-connection throwaway SQLite database used for
// checking a backup dump. It uses a rollback journal (not WAL) to avoid
// doubling disk usage during a single bulk transaction, keeps temporary tables
// on disk (directed into the check folder by the caller), and skips fsync
// because the file is deleted right after the check.
func openTempSQLite(ctx context.Context, path string) (*DB, error) {
	if err := private(path); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("_txlock", "immediate")
	q.Set("_journal_mode", "DELETE")
	q.Set("_synchronous", "OFF")
	q.Set("_foreign_keys", "on")
	q.Add("_pragma", "cache_size(-8000)")
	q.Add("_pragma", "temp_store(FILE)")
	dsn := (&url.URL{Scheme: "file", Opaque: (&url.URL{Path: path}).EscapedPath(), RawQuery: q.Encode()}).String()
	connector, err := newSQLiteConnector(dsn, sqliteStatementCacheCapacity)
	if err != nil {
		return nil, fmt.Errorf("open temp sqlite: %w", err)
	}
	x := sqlx.NewDb(sql.OpenDB(connector), "sqlite")
	x.SetMaxOpenConns(1)
	x.SetMaxIdleConns(1)
	if err := x.PingContext(ctx); err != nil {
		x.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &DB{x: x, Dialect: SQLite, Path: path, words: newWordIndex()}, nil
}

// OpenReadOnly opens an existing PostgreSQL database or SQLite file without
// creating or modifying it.
func OpenReadOnly(ctx context.Context, databaseURL, sqlitePath string) (*DB, error) {
	if databaseURL != "" {
		return Open(ctx, databaseURL, "")
	}
	if sqlitePath == "" {
		return nil, errors.New("database URL or SQLite path is required")
	}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Set("_busy_timeout", "10000")
	q.Set("_query_only", "1")
	dsn := (&url.URL{Scheme: "file", Opaque: (&url.URL{Path: sqlitePath}).EscapedPath(), RawQuery: q.Encode()}).String()
	connector, err := newSQLiteConnector(dsn, sqliteStatementCacheCapacity)
	if err != nil {
		return nil, fmt.Errorf("open sqlite read-only: %w", err)
	}
	x := sqlx.NewDb(sql.OpenDB(connector), "sqlite")
	x.SetMaxOpenConns(4)
	x.SetMaxIdleConns(4)
	if err := x.PingContext(ctx); err != nil {
		x.Close()
		return nil, fmt.Errorf("open %s read-only: %w", sqlitePath, err)
	}
	return &DB{x: x, Dialect: SQLite, Path: sqlitePath, words: newWordIndex()}, nil
}

// private creates a missing database file that only its owner can read. SQLite
// fills an empty file, and gives its other files the same permissions.
func private(path string) error {
	f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}

func (db *DB) Close() error                   { return db.x.Close() }
func (db *DB) Ping(ctx context.Context) error { return db.x.PingContext(ctx) }
func (db *DB) Stats() sql.DBStats             { return db.x.Stats() }

// Q runs queries, either directly on the pool or inside a transaction.
type Q struct {
	x interface {
		sqlx.ExtContext
		GetContext(ctx context.Context, dest any, query string, args ...any) error
		SelectContext(ctx context.Context, dest any, query string, args ...any) error
	}
	db       *DB
	Dialect  Dialect
	readOnly bool
	before   *[]func() error
	after    *[]func()
	// What Collect was given in this transaction, and who gets it.
	collected   []any
	handle      func([]any) error
	searchWords map[string]struct{}
}

func (db *DB) Q() *Q { return &Q{x: db.x, db: db, Dialect: db.Dialect} }

// Tx runs fn in a transaction. Functions passed to AfterCommit run only when
// the transaction succeeded.
func (db *DB) Tx(ctx context.Context, fn func(q *Q) error) (err error) {
	defer func() { err = givenUp(ctx, err) }()
	if fn := writeFaultHook.Load(); fn != nil {
		if err := (*fn)(false); err != nil {
			return err
		}
	}
	tx, err := db.x.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var before []func() error
	var after []func()
	q := &Q{x: tx, db: db, Dialect: db.Dialect, before: &before, after: &after}
	if err := fn(q); err != nil {
		return err
	}
	if q.handle != nil {
		if err := q.handle(q.collected); err != nil {
			return err
		}
	}
	for _, f := range before {
		if err := f(); err != nil {
			return err
		}
	}
	// Flush new search words after all BeforeCommit hooks and immediately before
	// Commit so searchWordLockKey is never held while waiting on row locks.
	if err := q.flushSearchWords(ctx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if fn := writeFaultHook.Load(); fn != nil {
		if err := (*fn)(true); err != nil {
			return err
		}
	}
	for _, f := range after {
		f()
	}
	return nil
}

// givenUp names the real cause when a transaction ended below its user: the caller gave up,
// and database/sql rolled back by itself, or pgx saw the ended context before sending a query
// and returned driver.ErrBadConn, which database/sql does not retry inside a transaction.
func givenUp(ctx context.Context, err error) error {
	if (errors.Is(err, sql.ErrTxDone) || errors.Is(err, driver.ErrBadConn)) && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// ReadTx runs fn in a read-only transaction with one consistent snapshot on
// SQLite (WAL) and PostgreSQL (REPEATABLE READ).
func (db *DB) ReadTx(ctx context.Context, fn func(q *Q) error) (err error) {
	defer func() { err = givenUp(ctx, err) }()
	opts := &sql.TxOptions{ReadOnly: true}
	if db.Dialect == Postgres {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := db.x.BeginTxx(ctx, opts)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return fn(&Q{x: tx, db: db, Dialect: db.Dialect, readOnly: true})
}

// BeforeCommit runs f inside the transaction after Collect handlers (such as
// queueRunnerJobs) and right before Commit. Outside a transaction it runs at once.
func (q *Q) BeforeCommit(f func() error) error {
	if q.before == nil {
		return f()
	}
	*q.before = append(*q.before, f)
	return nil
}

func (q *Q) AfterCommit(f func()) {
	if q.after == nil {
		f()
		return
	}
	*q.after = append(*q.after, f)
}

// Collect keeps value until fn of the transaction is done. Then handle gets all
// that was collected at once, while the transaction can still fail. The first
// call decides on handle. Outside of a transaction nothing waits.
func (q *Q) Collect(value any, handle func(all []any) error) error {
	if q.after == nil {
		return handle([]any{value})
	}
	q.collected = append(q.collected, value)
	if q.handle == nil {
		q.handle = handle
	}
	return nil
}

// clean makes texts storable. PostgreSQL refuses a NUL and bytes that are not
// UTF-8, and both databases should keep and find the same.
func clean(args []any) []any {
	for i, arg := range args {
		switch v := arg.(type) {
		case string:
			args[i] = cleanText(v)
		case *string:
			if v != nil {
				args[i] = cleanText(*v)
			}
		}
	}
	return args
}

func cleanText(v string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(v, "\uFFFD"), "\x00", "")
}

// Get scans one row into dest and returns sql.ErrNoRows when there is none. The
// pointers in a struct are set even then, so do not use it.
func (q *Q) Get(ctx context.Context, dest any, query string, args ...any) error {
	return q.x.GetContext(ctx, dest, q.x.Rebind(query), clean(args)...)
}

// Select scans all rows into the slice dest and replaces what it held.
func (q *Q) Select(ctx context.Context, dest any, query string, args ...any) error {
	return q.x.SelectContext(ctx, dest, q.x.Rebind(query), clean(args)...)
}

// SelectIn is Select for queries with IN (?) and slice arguments.
func (q *Q) SelectIn(ctx context.Context, dest any, query string, args ...any) error {
	query, args, err := sqlx.In(query, args...)
	if err != nil {
		return err
	}
	return q.Select(ctx, dest, query, args...)
}

// ScanRows streams rows from query until fn returns false or iteration ends.
func (q *Q) ScanRows(ctx context.Context, query string, fn func(scan func(dest ...any) error) (bool, error), args ...any) error {
	rows, err := q.x.QueryxContext(ctx, q.x.Rebind(query), clean(args)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		more, err := fn(rows.Scan)
		if err != nil {
			return err
		}
		if !more {
			break
		}
	}
	return rows.Err()
}

func (q *Q) Exec(ctx context.Context, query string, args ...any) error {
	if q.before == nil && !q.readOnly {
		if fn := writeFaultHook.Load(); fn != nil {
			if err := (*fn)(false); err != nil {
				return err
			}
		}
	}
	_, err := q.x.ExecContext(ctx, q.x.Rebind(query), clean(args)...)
	if err != nil {
		return err
	}
	if q.before == nil && !q.readOnly {
		if fn := writeFaultHook.Load(); fn != nil {
			return (*fn)(true)
		}
	}
	return nil
}

// ExecN is Exec that also returns the number of affected rows.
func (q *Q) ExecN(ctx context.Context, query string, args ...any) (int64, error) {
	if q.before == nil && !q.readOnly {
		if fn := writeFaultHook.Load(); fn != nil {
			if err := (*fn)(false); err != nil {
				return 0, err
			}
		}
	}
	r, err := q.x.ExecContext(ctx, q.x.Rebind(query), clean(args)...)
	if err != nil {
		return 0, err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return 0, err
	}
	if q.before == nil && !q.readOnly {
		if fn := writeFaultHook.Load(); fn != nil {
			if err := (*fn)(true); err != nil {
				return n, err
			}
		}
	}
	return n, nil
}

// Insert writes one row. columns is a comma separated list matching args.
func (q *Q) Insert(ctx context.Context, table, columns string, args ...any) error {
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(args)), ", ")
	return q.Exec(ctx, "INSERT INTO "+table+" ("+columns+") VALUES ("+marks+")", args...)
}

// ForceCustomPlan asks PostgreSQL to plan statements in the current transaction
// with the given parameter values. Full-text search needs this because
// selectivity depends on the term frequency; generic plans assume a fixed
// fraction and scan hundreds of thousands of GIN entries on common words.
// No-op on SQLite.
func (q *Q) ForceCustomPlan(ctx context.Context) error {
	if q.Dialect == SQLite {
		return nil
	}
	return q.Exec(ctx, `SET LOCAL plan_cache_mode = force_custom_plan`)
}

// Lock makes other transactions that lock the same row wait until this one
// ends. SQLite already runs one writing transaction at a time. Rows that refer
// to the locked one can still be added, or two transactions that do both would
// wait for each other.
func (q *Q) Lock(ctx context.Context, table, id string) error {
	if q.Dialect == SQLite {
		return nil
	}
	return q.Exec(ctx, "SELECT 1 FROM "+table+" WHERE id = ? FOR NO KEY UPDATE", id)
}

// Share lets other transactions share the row as well, but makes those that lock
// it wait, and waits for them.
func (q *Q) Share(ctx context.Context, table, id string) error {
	if q.Dialect == SQLite {
		return nil
	}
	return q.Exec(ctx, "SELECT 1 FROM "+table+" WHERE id = ? FOR SHARE", id)
}

// LockAuthProviders serializes changes to database-stored sign-in provider
// settings within a PostgreSQL transaction. No-op on SQLite, which already
// runs one writing transaction at a time.
func (q *Q) LockAuthProviders(ctx context.Context) error {
	if q.Dialect == SQLite {
		return nil
	}
	return q.Exec(ctx, `SELECT pg_advisory_xact_lock(?)`, authProviderLockKey)
}

func NotFound(err error) bool { return errors.Is(err, sql.ErrNoRows) }

// Conflict reports whether err is a unique constraint violation.
func Conflict(err error) bool {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code == "23505"
	}
	var lite *sqlite.Error
	if errors.As(err, &lite) {
		return lite.Code() == 2067 || lite.Code() == 1555
	}
	return false
}

// Broken reports whether err is about the values of a statement: one that
// refers to nothing, fails a check or does not fit its column.
func Broken(err error) bool {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return strings.HasPrefix(pg.Code, "22") || strings.HasPrefix(pg.Code, "23")
	}
	var lite *sqlite.Error
	// The low byte is the primary code, here SQLITE_CONSTRAINT.
	return errors.As(err, &lite) && lite.Code()&0xff == 19
}

func isSQLiteMismatch(err error) bool {
	var lite *sqlite.Error
	// SQLITE_MISMATCH (20): wrong type for e.g. an INTEGER PRIMARY KEY column.
	return errors.As(err, &lite) && lite.Code()&0xff == 20
}

// IsDiskFull reports whether err indicates the local disk ran out of space.
func IsDiskFull(err error) bool {
	if errors.Is(err, syscall.ENOSPC) {
		return true
	}
	var lite *sqlite.Error
	// SQLITE_FULL (13).
	return errors.As(err, &lite) && lite.Code()&0xff == 13
}

// Unreachable reports whether opening a PostgreSQL connection failed during DNS
// lookup or dialing. Server errors (such as a wrong password or unknown
// database), TLS failures, lost queries, and errors from other hosts return
// false.
func Unreachable(err error) bool {
	var ce *pgconn.ConnectError
	return errors.As(err, &ce) && isDialOrDNS(ce.Unwrap())
}

func isDialOrDNS(err error) bool {
	for err != nil {
		switch e := err.(type) {
		case *net.DNSError:
			return true
		case *net.OpError:
			return e.Op == "dial"
		case interface{ Unwrap() []error }:
			subs := e.Unwrap()
			if len(subs) == 0 {
				return false
			}
			for _, sub := range subs {
				if !isDialOrDNS(sub) {
					return false
				}
			}
			return true
		case interface{ Unwrap() error }:
			err = e.Unwrap()
		default:
			return false
		}
	}
	return false
}

var (
	clockHook      atomic.Pointer[func() time.Time]
	newIDHook      atomic.Pointer[func() string]
	writeFaultHook atomic.Pointer[func(after bool) error]
)

// SetWriteFault intercepts write transactions and standalone Exec/ExecN calls
// outside a transaction for deterministic crash simulations, and returns a
// function that restores the previous hook. It is called with after=false
// before the write starts and with after=true right after it commits (before
// AfterCommit callbacks run). Do not use in parallel tests.
func SetWriteFault(fn func(after bool) error) func() {
	var p *func(after bool) error
	if fn != nil {
		p = &fn
	}
	prev := writeFaultHook.Swap(p)
	return func() { writeFaultHook.Store(prev) }
}

// SetClock replaces the clock used by Now for deterministic simulations and
// returns a function that restores the previous clock. Do not use in parallel tests.
func SetClock(fn func() time.Time) func() {
	var p *func() time.Time
	if fn != nil {
		p = &fn
	}
	prev := clockHook.Swap(p)
	return func() { clockHook.Store(prev) }
}

// SetNewID replaces the ID generator used by NewID for deterministic simulations
// and returns a function that restores the previous generator. Do not use in parallel tests.
func SetNewID(fn func() string) func() {
	var p *func() string
	if fn != nil {
		p = &fn
	}
	prev := newIDHook.Swap(p)
	return func() { newIDHook.Store(prev) }
}

func NewID() string {
	if fn := newIDHook.Load(); fn != nil {
		return (*fn)()
	}
	return uuid.Must(uuid.NewV7()).String()
}

// IDAt comes directly before all IDs made at a time in milliseconds or later.
func IDAt(ms int64) string { return fmt.Sprintf("%08x-%04x", ms>>16, ms&0xffff) }

func Now() int64 {
	if fn := clockHook.Load(); fn != nil {
		return (*fn)().UnixMilli()
	}
	return time.Now().UnixMilli()
}
