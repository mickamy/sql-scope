package driver

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"sync/atomic"

	"github.com/mickamy/sql-scope/scope"
)

var (
	_ driver.Driver    = (*drv)(nil)
	_ driver.Connector = (*connector)(nil)
)

var drvSeq atomic.Uint64

// Wrap registers a new SQL driver that wraps the given driver name
// and publishes captured query events via pub.
// It returns the registered driver name to use with sql.Open.
func Wrap(name string, s *scope.Scope) string {
	inner := resolveDriver(name)
	wrapped := fmt.Sprintf("sql-scope:%s:%d", name, drvSeq.Add(1))
	sql.Register(wrapped, &drv{inner: inner, scope: s})
	return wrapped
}

// resolveDriver looks up a registered driver by name.
// sql.Open with empty DSN does not open any connections.
func resolveDriver(name string) driver.Driver {
	db, err := sql.Open(name, "")
	if err != nil {
		panic(fmt.Sprintf("sql-scope: unknown driver %q: %v", name, err))
	}
	d := db.Driver()
	_ = db.Close()
	return d
}

type drv struct {
	inner driver.Driver
	scope *scope.Scope
}

func (d *drv) Open(dsn string) (driver.Conn, error) {
	c, err := d.inner.Open(dsn)
	if err != nil {
		return nil, fmt.Errorf("open connection: %w", err)
	}
	return &conn{inner: c, pub: d.scope}, nil
}

type connector struct {
	inner driver.Connector
	scope *scope.Scope
	drv   *drv
}

// OpenConnector returns a Connector that wraps the given driver's Connector.
func OpenConnector(name string, dsn string, s *scope.Scope) (driver.Connector, error) {
	inner := resolveDriver(name)
	dc, ok := inner.(driver.DriverContext)
	if !ok {
		return nil, fmt.Errorf("driver %s does not implement driver.DriverContext", name)
	}
	ic, err := dc.OpenConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("open connector: %w", err)
	}
	return &connector{
		inner: ic,
		scope: s,
		drv:   &drv{inner: inner, scope: s},
	}, nil
}

func (c *connector) Connect(ctx context.Context) (driver.Conn, error) {
	inner, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	return &conn{inner: inner, pub: c.scope}, nil
}

func (c *connector) Driver() driver.Driver {
	return c.drv
}
