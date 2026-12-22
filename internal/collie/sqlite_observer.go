package collie

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync/atomic"
	"time"

	"modernc.org/sqlite"
)

// One observer per pool. Do not log SQL, DSNs, arguments or error strings.
type observedSQLite struct {
	sqlite.Driver
	dsn                                 string
	busy, transactions, nanos, maxNanos atomic.Int64
}

func openObservedSQLite(dsn string) (*sql.DB, error) {
	return sql.OpenDB(&sqliteConnector{&observedSQLite{dsn: dsn}}), nil
}

type sqliteConnector struct{ pool *observedSQLite }

func (c *sqliteConnector) Driver() driver.Driver { return c.pool }
func (c *sqliteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := c.pool.Open(c.pool.dsn)
	if err != nil {
		return nil, c.pool.observe(err)
	}
	return &observedConn{raw.(sqliteConn), c.pool, sqliteConnID.Add(1)}, nil
}
func (p *observedSQLite) observe(err error) error {
	var e *sqlite.Error
	if errors.As(err, &e) && (e.Code()&255 == 5 || e.Code()&255 == 6) {
		p.busy.Add(1)
	}
	return err
}

type sqliteConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

var sqliteConnID atomic.Uint64

type observedConn struct {
	sqliteConn
	pool *observedSQLite
	id   uint64
}

func (c *observedConn) ExecContext(ctx context.Context, q string, a []driver.NamedValue) (driver.Result, error) {
	r, e := c.sqliteConn.ExecContext(ctx, q, a)
	return r, c.pool.observe(e)
}
func (c *observedConn) QueryContext(ctx context.Context, q string, a []driver.NamedValue) (driver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r, e := c.sqliteConn.QueryContext(context.Background(), q, a)
	return c.pool.rows(ctx, r, e)
}
func (c *observedConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	stmt, e := c.sqliteConn.PrepareContext(ctx, q)
	if e != nil {
		return nil, c.pool.observe(e)
	}
	return &observedStmt{stmt, c.pool}, nil
}

type observedStmt struct {
	driver.Stmt
	pool *observedSQLite
}

func (s *observedStmt) ExecContext(ctx context.Context, a []driver.NamedValue) (driver.Result, error) {
	r, e := s.Stmt.(driver.StmtExecContext).ExecContext(ctx, a)
	return r, s.pool.observe(e)
}
func (s *observedStmt) QueryContext(ctx context.Context, a []driver.NamedValue) (driver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r, e := s.Stmt.(driver.StmtQueryContext).QueryContext(context.Background(), a)
	return s.pool.rows(ctx, r, e)
}

type observedRows struct {
	driver.Rows
	pool *observedSQLite
}

// modernc v1.34.5 can drop an already-stepped statement on cancellation.
// Keep its interrupt goroutine out of both query paths. Until database/sql
// takes ownership we must finalize rows ourselves if the caller went away.
func (p *observedSQLite) rows(ctx context.Context, r driver.Rows, e error) (driver.Rows, error) {
	if e != nil {
		return nil, p.observe(e)
	}
	if err := ctx.Err(); err != nil {
		p.observe(r.Close())
		return nil, err
	}
	return &observedRows{r, p}, nil
}
func (r *observedRows) Next(v []driver.Value) error { return r.pool.observe(r.Rows.Next(v)) }
func (c *observedConn) BeginTx(ctx context.Context, o driver.TxOptions) (driver.Tx, error) {
	start := time.Now()
	tx, err := c.sqliteConn.BeginTx(ctx, o)
	if err != nil {
		return nil, c.pool.observe(err)
	}
	return &observedTx{tx, c.pool, start}, nil
}

type observedTx struct {
	driver.Tx
	pool  *observedSQLite
	start time.Time
}

func (t *observedTx) Commit() error   { return t.finish(t.Tx.Commit()) }
func (t *observedTx) Rollback() error { return t.finish(t.Tx.Rollback()) }
func (t *observedTx) finish(err error) error {
	n := time.Since(t.start).Nanoseconds()
	t.pool.transactions.Add(1)
	t.pool.nanos.Add(n)
	for m := t.pool.maxNanos.Load(); m < n && !t.pool.maxNanos.CompareAndSwap(m, n); m = t.pool.maxNanos.Load() {
	}
	return t.pool.observe(err)
}

type storagePool struct {
	WaitCount, WaitDurationNS, Busy, Transactions, TransactionNS, MaxTransactionNS int64
}

func poolStats(db *sql.DB) (s storagePool) {
	if db == nil {
		return
	}
	info := db.Stats()
	s.WaitCount, s.WaitDurationNS = info.WaitCount, info.WaitDuration.Nanoseconds()
	if p, ok := db.Driver().(*observedSQLite); ok {
		s.Busy, s.Transactions, s.TransactionNS, s.MaxTransactionNS = p.busy.Load(), p.transactions.Load(), p.nanos.Load(), p.maxNanos.Load()
	}
	return
}
