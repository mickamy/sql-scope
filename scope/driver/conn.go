package driver

import (
	"context"
	"database/sql/driver"
	"time"

	"github.com/mickamy/sql-scope/scope/event"
)

var (
	_ driver.Conn               = (*conn)(nil)
	_ driver.ConnPrepareContext = (*conn)(nil)
	_ driver.ConnBeginTx        = (*conn)(nil)
	_ driver.ExecerContext      = (*conn)(nil)
	_ driver.QueryerContext     = (*conn)(nil)
)

type conn struct {
	inner      driver.Conn
	pub        publisher
	activeTxID string
}

func (c *conn) Prepare(query string) (driver.Stmt, error) {
	start := time.Now()
	s, err := c.inner.Prepare(query)
	publish(c.pub, event.OpPrepare, query, nil, start, err, "")
	if err != nil {
		return nil, err
	}
	return &stmt{inner: s, pub: c.pub, query: query}, nil
}

func (c *conn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if pc, ok := c.inner.(driver.ConnPrepareContext); ok {
		start := time.Now()
		s, err := pc.PrepareContext(ctx, query)
		publish(c.pub, event.OpPrepare, query, nil, start, err, "")
		if err != nil {
			return nil, err
		}
		return &stmt{inner: s, pub: c.pub, query: query}, nil
	}
	return c.Prepare(query)
}

func (c *conn) Close() error {
	return c.inner.Close()
}

func (c *conn) Begin() (driver.Tx, error) {
	start := time.Now()
	t, err := c.inner.Begin() //nolint:staticcheck // required by driver.Conn interface
	txID := c.pub.GenerateID()
	publish(c.pub, event.OpBegin, "", nil, start, err, txID)
	if err != nil {
		return nil, err
	}
	c.activeTxID = txID
	return &tx{inner: t, pub: c.pub, txID: txID, conn: c}, nil
}

func (c *conn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if bt, ok := c.inner.(driver.ConnBeginTx); ok {
		start := time.Now()
		t, err := bt.BeginTx(ctx, opts)
		txID := c.pub.GenerateID()
		publish(c.pub, event.OpBegin, "", nil, start, err, txID)
		if err != nil {
			return nil, err
		}
		c.activeTxID = txID
		return &tx{inner: t, pub: c.pub, txID: txID, conn: c}, nil
	}
	return c.Begin()
}

func (c *conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if ec, ok := c.inner.(driver.ExecerContext); ok {
		start := time.Now()
		result, err := ec.ExecContext(ctx, query, args)
		publish(c.pub, event.OpExec, query, namedValuesToAny(args), start, err, c.activeTxID)
		return result, err
	}
	return nil, driver.ErrSkip
}

func (c *conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if qc, ok := c.inner.(driver.QueryerContext); ok {
		start := time.Now()
		rows, err := qc.QueryContext(ctx, query, args)
		publish(c.pub, event.OpQuery, query, namedValuesToAny(args), start, err, c.activeTxID)
		return rows, err
	}
	return nil, driver.ErrSkip
}
