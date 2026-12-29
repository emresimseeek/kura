package store

import (
	"container/list"
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"

	"modernc.org/sqlite"
)

const (
	// Kura's issue/agent flows run 200+ distinct queries; 64 thrashes the LRU
	// (~55% hit rate in TestAnotherNameDoesNotHelp), while 256 reaches >99%.
	sqliteStatementCacheCapacity      = 256
	sqliteStatementCacheMaxQueryBytes = 32 << 10
)

type sqliteCachingConnector struct {
	driver.Connector
	capacity int
}

func newSQLiteConnector(dsn string, capacity int) (driver.Connector, error) {
	base, err := sqlite.NewConnector(dsn)
	if err != nil {
		return nil, err
	}
	return &sqliteCachingConnector{Connector: base, capacity: capacity}, nil
}

func (c *sqliteCachingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	raw, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	beginTx, ok1 := raw.(driver.ConnBeginTx)
	preparer, ok2 := raw.(driver.ConnPrepareContext)
	execer, ok3 := raw.(driver.ExecerContext)
	queryer, ok4 := raw.(driver.QueryerContext)
	pinger, ok5 := raw.(driver.Pinger)
	resetter, ok6 := raw.(driver.SessionResetter)
	validator, ok7 := raw.(driver.Validator)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !ok7 {
		_ = raw.Close()
		return nil, errors.New("sqlite driver connection does not implement required context interfaces")
	}
	return &sqliteConn{
		inner:     raw,
		beginTx:   beginTx,
		preparer:  preparer,
		execer:    execer,
		queryer:   queryer,
		pinger:    pinger,
		resetter:  resetter,
		validator: validator,
		capacity:  c.capacity,
		order:     list.New(),
		entries:   make(map[string]*list.Element, c.capacity),
	}, nil
}

type cachedStmt struct {
	query string
	stmt  driver.Stmt
	exec  driver.StmtExecContext
	qry   driver.StmtQueryContext
}

// sqliteConn caches prepared statements per physical connection, bounded at
// sqliteStatementCacheCapacity. database/sql serializes access to
// each connection, so no mutex is needed. An entry is removed while a query's
// rows are open and returned only when Close succeeds, so nested queries with
// the same SQL inside a transaction never share an active sqlite3_stmt.
type sqliteConn struct {
	inner     driver.Conn
	beginTx   driver.ConnBeginTx
	preparer  driver.ConnPrepareContext
	execer    driver.ExecerContext
	queryer   driver.QueryerContext
	pinger    driver.Pinger
	resetter  driver.SessionResetter
	validator driver.Validator

	capacity int
	closed   bool
	order    *list.List
	entries  map[string]*list.Element
}

var (
	_ driver.Conn               = (*sqliteConn)(nil)
	_ driver.ConnBeginTx        = (*sqliteConn)(nil)
	_ driver.ConnPrepareContext = (*sqliteConn)(nil)
	_ driver.ExecerContext      = (*sqliteConn)(nil)
	_ driver.QueryerContext     = (*sqliteConn)(nil)
	_ driver.Pinger             = (*sqliteConn)(nil)
	_ driver.SessionResetter    = (*sqliteConn)(nil)
	_ driver.Validator          = (*sqliteConn)(nil)
)

// Unwrap lets modernc.org/sqlite helpers such as Limit reach the underlying conn.
func (c *sqliteConn) Unwrap() driver.Conn { return c.inner }

func (c *sqliteConn) Begin() (driver.Tx, error) { return c.inner.Begin() }

func (c *sqliteConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.beginTx.BeginTx(ctx, opts)
}

func (c *sqliteConn) Prepare(query string) (driver.Stmt, error) { return c.inner.Prepare(query) }

func (c *sqliteConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	return c.preparer.PrepareContext(ctx, query)
}

func (c *sqliteConn) Ping(ctx context.Context) error { return c.pinger.Ping(ctx) }

func (c *sqliteConn) ResetSession(ctx context.Context) error { return c.resetter.ResetSession(ctx) }

func (c *sqliteConn) IsValid() bool { return !c.closed && c.validator.IsValid() }

func (c *sqliteConn) Close() error {
	c.closed = true
	for el := c.order.Front(); el != nil; el = el.Next() {
		_ = el.Value.(*cachedStmt).stmt.Close()
	}
	c.order.Init()
	clear(c.entries)
	return c.inner.Close()
}

func (c *sqliteConn) take(query string) *cachedStmt {
	el, ok := c.entries[query]
	if !ok {
		return nil
	}
	c.order.Remove(el)
	delete(c.entries, query)
	return el.Value.(*cachedStmt)
}

func (c *sqliteConn) put(entry *cachedStmt) {
	if c.closed || c.capacity <= 0 {
		_ = entry.stmt.Close()
		return
	}
	if el, ok := c.entries[entry.query]; ok {
		// Another cursor for the same SQL finished first; keep one copy.
		_ = entry.stmt.Close()
		c.order.MoveToFront(el)
		return
	}
	for c.order.Len() >= c.capacity {
		back := c.order.Back()
		old := c.order.Remove(back).(*cachedStmt)
		delete(c.entries, old.query)
		_ = old.stmt.Close()
	}
	c.entries[entry.query] = c.order.PushFront(entry)
}

func (c *sqliteConn) prepareCached(ctx context.Context, query string) (*cachedStmt, error) {
	stmt, err := c.preparer.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	exec, ok1 := stmt.(driver.StmtExecContext)
	qry, ok2 := stmt.(driver.StmtQueryContext)
	if !ok1 || !ok2 {
		_ = stmt.Close()
		return nil, fmt.Errorf("sqlite driver statement does not implement context execution")
	}
	return &cachedStmt{query: query, stmt: stmt, exec: exec, qry: qry}, nil
}

func (c *sqliteConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if c.closed || c.capacity <= 0 || !cacheableSQLiteQuery(query) {
		return c.execer.ExecContext(ctx, query, args)
	}
	entry := c.take(query)
	if entry == nil {
		var err error
		if entry, err = c.prepareCached(ctx, query); err != nil {
			return nil, err
		}
	}
	res, err := entry.exec.ExecContext(ctx, args)
	if err != nil {
		_ = entry.stmt.Close()
		return nil, err
	}
	c.put(entry)
	return res, nil
}

func (c *sqliteConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if c.closed || c.capacity <= 0 || !cacheableSQLiteQuery(query) {
		return c.queryer.QueryContext(ctx, query, args)
	}
	entry := c.take(query)
	if entry == nil {
		var err error
		if entry, err = c.prepareCached(ctx, query); err != nil {
			return nil, err
		}
	}
	rows, err := entry.qry.QueryContext(ctx, args)
	if err != nil {
		_ = entry.stmt.Close()
		return nil, err
	}
	base := cachedRows{inner: rows, conn: c, entry: entry}
	if scanner, ok := rows.(driver.RowsColumnScanner); ok {
		return &cachedScanRows{cachedRows: base, scanner: scanner}, nil
	}
	return &base, nil
}

// cacheableSQLiteQuery restricts the cache to single DML/query statements
// within the size cap, skipping scripts (such as migrations), DDL, PRAGMA,
// VACUUM, transaction control, and oversized bulk inserts.
func cacheableSQLiteQuery(query string) bool {
	if len(query) == 0 || len(query) > sqliteStatementCacheMaxQueryBytes || strings.ContainsRune(query, ';') {
		return false
	}
	s := strings.TrimLeft(query, " \t\r\n")
	if s == "" {
		return false
	}
	if end := strings.IndexAny(s, " \t\r\n("); end >= 0 {
		s = s[:end]
	}
	switch {
	case strings.EqualFold(s, "SELECT"),
		strings.EqualFold(s, "INSERT"),
		strings.EqualFold(s, "UPDATE"),
		strings.EqualFold(s, "DELETE"),
		strings.EqualFold(s, "WITH"),
		strings.EqualFold(s, "REPLACE"):
		return true
	default:
		return false
	}
}

type cachedRows struct {
	inner   driver.Rows
	conn    *sqliteConn
	entry   *cachedStmt
	discard bool
}

var (
	_ driver.Rows                           = (*cachedRows)(nil)
	_ driver.RowsColumnTypeDatabaseTypeName = (*cachedRows)(nil)
	_ driver.RowsColumnTypeLength           = (*cachedRows)(nil)
	_ driver.RowsColumnTypeNullable         = (*cachedRows)(nil)
	_ driver.RowsColumnTypePrecisionScale   = (*cachedRows)(nil)
	_ driver.RowsColumnTypeScanType         = (*cachedRows)(nil)
	_ driver.RowsColumnScanner              = (*cachedScanRows)(nil)
)

func (r *cachedRows) Columns() []string { return r.inner.Columns() }

func (r *cachedRows) Next(dest []driver.Value) error {
	err := r.inner.Next(dest)
	if err != nil && !errors.Is(err, io.EOF) {
		r.discard = true
	}
	return err
}

func (r *cachedRows) Close() error {
	if r.entry == nil {
		return nil
	}
	entry, conn, discard := r.entry, r.conn, r.discard
	r.entry = nil
	err := r.inner.Close()
	if err != nil || discard {
		_ = entry.stmt.Close()
		return err
	}
	conn.put(entry)
	return nil
}

func (r *cachedRows) ColumnTypeDatabaseTypeName(index int) string {
	if t, ok := r.inner.(driver.RowsColumnTypeDatabaseTypeName); ok {
		return t.ColumnTypeDatabaseTypeName(index)
	}
	return ""
}

func (r *cachedRows) ColumnTypeLength(index int) (int64, bool) {
	if t, ok := r.inner.(driver.RowsColumnTypeLength); ok {
		return t.ColumnTypeLength(index)
	}
	return 0, false
}

func (r *cachedRows) ColumnTypeNullable(index int) (bool, bool) {
	if t, ok := r.inner.(driver.RowsColumnTypeNullable); ok {
		return t.ColumnTypeNullable(index)
	}
	return false, false
}

func (r *cachedRows) ColumnTypePrecisionScale(index int) (int64, int64, bool) {
	if t, ok := r.inner.(driver.RowsColumnTypePrecisionScale); ok {
		return t.ColumnTypePrecisionScale(index)
	}
	return 0, 0, false
}

func (r *cachedRows) ColumnTypeScanType(index int) reflect.Type {
	if t, ok := r.inner.(driver.RowsColumnTypeScanType); ok {
		return t.ColumnTypeScanType(index)
	}
	return nil
}

type cachedScanRows struct {
	cachedRows
	scanner driver.RowsColumnScanner
}

func (r *cachedScanRows) NextRow() error {
	err := r.scanner.NextRow()
	if err != nil && !errors.Is(err, io.EOF) {
		r.discard = true
	}
	return err
}

func (r *cachedScanRows) ScanColumn(scanCtx driver.ScanContext, index int, dest any) error {
	err := r.scanner.ScanColumn(scanCtx, index, dest)
	if err != nil {
		r.discard = true
	}
	return err
}
