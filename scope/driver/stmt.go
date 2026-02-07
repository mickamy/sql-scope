package driver

import (
	"context"
	"database/sql/driver"
	"time"

	"github.com/mickamy/sql-scope/scope/event"
)

var (
	_ driver.Stmt             = (*stmt)(nil)
	_ driver.StmtExecContext  = (*stmt)(nil)
	_ driver.StmtQueryContext = (*stmt)(nil)
)

type stmt struct {
	inner driver.Stmt
	pub   publisher
	query string
	txID  string
}

func (s *stmt) Close() error {
	return s.inner.Close()
}

func (s *stmt) NumInput() int {
	return s.inner.NumInput()
}

// Exec implements driver.Stmt. Deprecated by database/sql in favor of ExecContext.
func (s *stmt) Exec(args []driver.Value) (driver.Result, error) {
	start := time.Now()
	result, err := s.inner.Exec(args) //nolint:staticcheck // required by driver.Stmt interface
	publish(s.pub, event.OpExec, s.query, valuesToAny(args), start, err, s.txID)
	return result, err
}

// Query implements driver.Stmt. Deprecated by database/sql in favor of QueryContext.
func (s *stmt) Query(args []driver.Value) (driver.Rows, error) {
	start := time.Now()
	rows, err := s.inner.Query(args) //nolint:staticcheck // required by driver.Stmt interface
	publish(s.pub, event.OpQuery, s.query, valuesToAny(args), start, err, s.txID)
	return rows, err
}

func (s *stmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if ec, ok := s.inner.(driver.StmtExecContext); ok {
		start := time.Now()
		result, err := ec.ExecContext(ctx, args)
		publish(s.pub, event.OpExec, s.query, namedValuesToAny(args), start, err, s.txID)
		return result, err
	}
	return s.Exec(namedValuesToValues(args))
}

func (s *stmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if qc, ok := s.inner.(driver.StmtQueryContext); ok {
		start := time.Now()
		rows, err := qc.QueryContext(ctx, args)
		publish(s.pub, event.OpQuery, s.query, namedValuesToAny(args), start, err, s.txID)
		return rows, err
	}
	return s.Query(namedValuesToValues(args))
}

func valuesToAny(vals []driver.Value) []any {
	out := make([]any, len(vals))
	for i, v := range vals {
		out[i] = v
	}
	return out
}

func namedValuesToAny(named []driver.NamedValue) []any {
	out := make([]any, len(named))
	for i, nv := range named {
		out[i] = nv.Value
	}
	return out
}

func namedValuesToValues(named []driver.NamedValue) []driver.Value {
	out := make([]driver.Value, len(named))
	for i, nv := range named {
		out[i] = nv.Value
	}
	return out
}
