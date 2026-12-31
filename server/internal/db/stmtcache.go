package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"strings"

	"modernc.org/sqlite"
)

const (
	maxCachedStmts     = 256
	maxCachedQuerySize = 4096
)

func openCachedSQLite(dsn string) (*sql.DB, error) {
	base, err := sqlite.NewConnector(dsn)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(cachedConnector{base: base}), nil
}

type cachedConnector struct {
	base driver.Connector
}

func (c cachedConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.base.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return newCachedConn(conn), nil
}

func (c cachedConnector) Driver() driver.Driver { return c.base.Driver() }

type cachedStmt struct {
	query      string
	stmt       driver.Stmt
	execer     driver.StmtExecContext
	querier    driver.StmtQueryContext
	inUse      bool
	evicted    bool
	prev, next *cachedStmt
}

// cachedConn wraps one SQLite driver.Conn with a bounded per-connection LRU of
// persistent prepared statements. database/sql serializes access to each
// driver.Conn, so no extra lock is required.
type cachedConn struct {
	inner      driver.Conn
	stmts      map[string]*cachedStmt
	head, tail *cachedStmt // MRU at head, LRU at tail
}

func newCachedConn(inner driver.Conn) *cachedConn {
	return &cachedConn{
		inner: inner,
		stmts: make(map[string]*cachedStmt, 64),
	}
}

var (
	_ driver.Conn               = (*cachedConn)(nil)
	_ driver.ConnBeginTx        = (*cachedConn)(nil)
	_ driver.ConnPrepareContext = (*cachedConn)(nil)
	_ driver.ExecerContext      = (*cachedConn)(nil)
	_ driver.QueryerContext     = (*cachedConn)(nil)
	_ driver.Pinger             = (*cachedConn)(nil)
	_ driver.SessionResetter    = (*cachedConn)(nil)
	_ driver.Validator          = (*cachedConn)(nil)
)

func (c *cachedConn) Unwrap() driver.Conn { return c.inner }

func (c *cachedConn) Prepare(query string) (driver.Stmt, error) {
	return c.inner.Prepare(query)
}

func (c *cachedConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	return c.inner.(driver.ConnPrepareContext).PrepareContext(ctx, query)
}

func (c *cachedConn) Begin() (driver.Tx, error) { return c.inner.Begin() }

func (c *cachedConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.inner.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

func (c *cachedConn) Ping(ctx context.Context) error {
	return c.inner.(driver.Pinger).Ping(ctx)
}

func (c *cachedConn) ResetSession(ctx context.Context) error {
	return c.inner.(driver.SessionResetter).ResetSession(ctx)
}

func (c *cachedConn) IsValid() bool {
	return c.inner.(driver.Validator).IsValid()
}

func (c *cachedConn) Close() error {
	for query, entry := range c.stmts {
		delete(c.stmts, query)
		entry.evicted = true
		_ = entry.stmt.Close()
	}
	c.head, c.tail = nil, nil
	return c.inner.Close()
}

func (c *cachedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if !cacheableQuery(query) {
		if mayMutateSchema(query) {
			c.flushIdle()
		}
		return c.inner.(driver.ExecerContext).ExecContext(ctx, query, args)
	}
	entry, err := c.acquire(ctx, query)
	if err != nil {
		return nil, err
	}
	if entry == nil {
		return c.inner.(driver.ExecerContext).ExecContext(ctx, query, args)
	}
	res, err := entry.execer.ExecContext(ctx, args)
	entry.inUse = false
	if err != nil {
		c.handleStmtErr(entry, err)
	}
	return res, err
}

func (c *cachedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if !cacheableQuery(query) {
		return c.inner.(driver.QueryerContext).QueryContext(ctx, query, args)
	}
	entry, err := c.acquire(ctx, query)
	if err != nil {
		return nil, err
	}
	if entry == nil {
		return c.inner.(driver.QueryerContext).QueryContext(ctx, query, args)
	}
	rows, err := entry.querier.QueryContext(ctx, args)
	if err != nil {
		entry.inUse = false
		c.handleStmtErr(entry, err)
		return nil, err
	}
	return &cachedRows{rows: rows, entry: entry}, nil
}

// acquire returns an active (inUse=true) cached statement, or (nil, nil) to fall
// back to an uncached one-shot execution when the query is already active on this
// connection or every cache slot is currently inUse.
func (c *cachedConn) acquire(ctx context.Context, query string) (*cachedStmt, error) {
	if entry, ok := c.stmts[query]; ok {
		if entry.inUse {
			return nil, nil
		}
		c.moveToFront(entry)
		entry.inUse = true
		return entry, nil
	}
	// Reserve an idle slot before preparing/admitting so a full all-inUse cache
	// never evicts and closes the newly prepared statement itself.
	for len(c.stmts) >= maxCachedStmts {
		if !c.evictLRU() {
			return nil, nil
		}
	}
	st, err := c.inner.(driver.ConnPrepareContext).PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	execer, okExec := st.(driver.StmtExecContext)
	querier, okQuery := st.(driver.StmtQueryContext)
	if !okExec || !okQuery {
		_ = st.Close()
		return nil, nil
	}
	entry := &cachedStmt{query: query, stmt: st, execer: execer, querier: querier, inUse: true}
	c.stmts[query] = entry
	c.pushFront(entry)
	return entry, nil
}

func (c *cachedConn) handleStmtErr(entry *cachedStmt, err error) {
	if errors.Is(err, driver.ErrBadConn) || IsBusy(err) || IsConstraintViolation(err) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	c.remove(entry)
}

func (c *cachedConn) flushIdle() {
	for entry := c.tail; entry != nil; {
		prev := entry.prev
		if !entry.inUse {
			c.remove(entry)
		}
		entry = prev
	}
}

func (c *cachedConn) evictLRU() bool {
	for entry := c.tail; entry != nil; entry = entry.prev {
		if !entry.inUse {
			c.remove(entry)
			return true
		}
	}
	return false
}

func (c *cachedConn) remove(entry *cachedStmt) {
	if entry.evicted {
		return
	}
	entry.evicted = true
	delete(c.stmts, entry.query)
	c.unlink(entry)
	_ = entry.stmt.Close()
}

func (c *cachedConn) pushFront(e *cachedStmt) {
	e.prev = nil
	e.next = c.head
	if c.head != nil {
		c.head.prev = e
	} else {
		c.tail = e
	}
	c.head = e
}

func (c *cachedConn) unlink(e *cachedStmt) {
	if e.prev != nil {
		e.prev.next = e.next
	} else if c.head == e {
		c.head = e.next
	}
	if e.next != nil {
		e.next.prev = e.prev
	} else if c.tail == e {
		c.tail = e.prev
	}
	e.prev, e.next = nil, nil
}

func (c *cachedConn) moveToFront(e *cachedStmt) {
	if c.head == e {
		return
	}
	c.unlink(e)
	c.pushFront(e)
}

func cacheableQuery(q string) bool {
	if len(q) == 0 || len(q) > maxCachedQuerySize || strings.ContainsRune(q, ';') {
		return false
	}
	kw := leadingKeyword(q)
	return kw == "SELECT" || kw == "WITH" || kw == "INSERT" || kw == "UPDATE" || kw == "DELETE"
}

func mayMutateSchema(q string) bool {
	if strings.ContainsRune(q, ';') {
		return true
	}
	switch leadingKeyword(q) {
	case "SAVEPOINT", "RELEASE", "ROLLBACK", "BEGIN", "COMMIT", "END", "EXPLAIN", "PRAGMA":
		return false
	default:
		return true
	}
}

func leadingKeyword(q string) string {
	i := 0
	for i < len(q) {
		switch q[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			start := i
			for i < len(q) && ((q[i] >= 'a' && q[i] <= 'z') || (q[i] >= 'A' && q[i] <= 'Z')) {
				i++
			}
			return strings.ToUpper(q[start:i])
		}
	}
	return ""
}

// cachedRows forwards all Go 1.27 driver.Rows interfaces (including RowsColumnScanner)
// and releases the cached statement entry on Close.
type cachedRows struct {
	rows   driver.Rows
	entry  *cachedStmt
	closed bool
}

var (
	_ driver.Rows                           = (*cachedRows)(nil)
	_ driver.RowsColumnScanner              = (*cachedRows)(nil)
	_ driver.RowsColumnTypeDatabaseTypeName = (*cachedRows)(nil)
	_ driver.RowsColumnTypeLength           = (*cachedRows)(nil)
	_ driver.RowsColumnTypeNullable         = (*cachedRows)(nil)
	_ driver.RowsColumnTypePrecisionScale   = (*cachedRows)(nil)
	_ driver.RowsColumnTypeScanType         = (*cachedRows)(nil)
)

func (r *cachedRows) Columns() []string              { return r.rows.Columns() }
func (r *cachedRows) Next(dest []driver.Value) error { return r.rows.Next(dest) }

func (r *cachedRows) NextRow() error {
	return r.rows.(driver.RowsColumnScanner).NextRow()
}

func (r *cachedRows) ScanColumn(scanCtx driver.ScanContext, index int, dest any) error {
	return r.rows.(driver.RowsColumnScanner).ScanColumn(scanCtx, index, dest)
}

func (r *cachedRows) ColumnTypeDatabaseTypeName(index int) string {
	return r.rows.(driver.RowsColumnTypeDatabaseTypeName).ColumnTypeDatabaseTypeName(index)
}

func (r *cachedRows) ColumnTypeLength(index int) (int64, bool) {
	return r.rows.(driver.RowsColumnTypeLength).ColumnTypeLength(index)
}

func (r *cachedRows) ColumnTypeNullable(index int) (bool, bool) {
	return r.rows.(driver.RowsColumnTypeNullable).ColumnTypeNullable(index)
}

func (r *cachedRows) ColumnTypePrecisionScale(index int) (int64, int64, bool) {
	return r.rows.(driver.RowsColumnTypePrecisionScale).ColumnTypePrecisionScale(index)
}

func (r *cachedRows) ColumnTypeScanType(index int) reflect.Type {
	return r.rows.(driver.RowsColumnTypeScanType).ColumnTypeScanType(index)
}

func (r *cachedRows) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	err := r.rows.Close()
	r.entry.inUse = false
	return err
}
