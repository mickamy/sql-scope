package driver_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"testing"
	"time"

	"github.com/mickamy/sql-scope/scope"
	sdriver "github.com/mickamy/sql-scope/scope/driver"
	"github.com/mickamy/sql-scope/scope/event"
)

var (
	_ driver.Driver         = (*fakeDriver)(nil)
	_ driver.Conn           = (*fakeConn)(nil)
	_ driver.ExecerContext  = (*fakeConn)(nil)
	_ driver.QueryerContext = (*fakeConn)(nil)
	_ driver.Stmt           = (*fakeStmt)(nil)
	_ driver.Tx             = (*fakeTx)(nil)
	_ driver.Result         = (*fakeResult)(nil)
	_ driver.Rows           = (*fakeRows)(nil)
)

func init() {
	sql.Register("fake", &fakeDriver{})
}

type fakeDriver struct{}

func (d *fakeDriver) Open(_ string) (driver.Conn, error) { return &fakeConn{}, nil }

type fakeConn struct{}

func (c *fakeConn) Prepare(query string) (driver.Stmt, error) { return &fakeStmt{q: query}, nil }
func (c *fakeConn) Close() error                              { return nil }
func (c *fakeConn) Begin() (driver.Tx, error)                 { return &fakeTx{}, nil }
func (c *fakeConn) ExecContext(_ context.Context, _ string, _ []driver.NamedValue) (driver.Result, error) {
	return fakeResult{}, nil
}
func (c *fakeConn) QueryContext(_ context.Context, _ string, _ []driver.NamedValue) (driver.Rows, error) {
	return &fakeRows{}, nil
}

type fakeStmt struct{ q string }

func (s *fakeStmt) Close() error                                 { return nil }
func (s *fakeStmt) NumInput() int                                { return -1 }
func (s *fakeStmt) Exec(_ []driver.Value) (driver.Result, error) { return fakeResult{}, nil }
func (s *fakeStmt) Query(_ []driver.Value) (driver.Rows, error)  { return &fakeRows{}, nil }

type fakeTx struct{}

func (t *fakeTx) Commit() error   { return nil }
func (t *fakeTx) Rollback() error { return nil }

type fakeResult struct{}

func (r fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResult) RowsAffected() (int64, error) { return 0, nil }

type fakeRows struct{ closed bool }

func (r *fakeRows) Columns() []string           { return []string{"id"} }
func (r *fakeRows) Close() error                { r.closed = true; return nil }
func (r *fakeRows) Next(_ []driver.Value) error { return io.EOF }

func setup(t *testing.T) (*sql.DB, <-chan event.Query) {
	t.Helper()

	s, err := scope.New(t.Context(), scope.WithPort(0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)

	ch, unsub := s.Subscribe()
	t.Cleanup(unsub)

	name := sdriver.Wrap("fake", s)
	db, err := sql.Open(name, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	return db, ch
}

func recv(t *testing.T, ch <-chan event.Query) event.Query {
	t.Helper()

	select {
	case ev := <-ch:
		return ev
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for event")
		return event.Query{}
	}
}

func TestExecContext(t *testing.T) {
	t.Parallel()

	db, ch := setup(t)

	_, err := db.ExecContext(t.Context(), "INSERT INTO users (name) VALUES (?)", "alice")
	if err != nil {
		t.Fatal(err)
	}

	ev := recv(t, ch)
	if ev.Op != event.OpExec {
		t.Errorf("got Op %v, want OpExec", ev.Op)
	}
	if ev.Query != "INSERT INTO users (name) VALUES (?)" {
		t.Errorf("got Query %q", ev.Query)
	}
}

func TestQueryContext(t *testing.T) {
	t.Parallel()

	db, ch := setup(t)

	rows, err := db.QueryContext(t.Context(), "SELECT id, name FROM users")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	ev := recv(t, ch)
	if ev.Op != event.OpQuery {
		t.Errorf("got Op %v, want OpQuery", ev.Op)
	}
	if ev.Query != "SELECT id, name FROM users" {
		t.Errorf("got Query %q", ev.Query)
	}
}

func TestPrepareAndExec(t *testing.T) {
	t.Parallel()

	db, ch := setup(t)

	stmt, err := db.PrepareContext(t.Context(), "INSERT INTO users (name) VALUES (?)")
	if err != nil {
		t.Fatal(err)
	}
	prepareEv := recv(t, ch)
	if prepareEv.Op != event.OpPrepare {
		t.Errorf("got Op %v, want OpPrepare", prepareEv.Op)
	}

	_, err = stmt.ExecContext(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stmt.Close() }()

	execEv := recv(t, ch)
	if execEv.Op != event.OpExec {
		t.Errorf("got Op %v, want OpExec", execEv.Op)
	}
}

func TestTransaction(t *testing.T) {
	t.Parallel()

	db, ch := setup(t)

	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	beginEv := recv(t, ch)
	if beginEv.Op != event.OpBegin {
		t.Errorf("got Op %v, want OpBegin", beginEv.Op)
	}
	if beginEv.TxID == "" {
		t.Error("expected non-empty TxID on Begin event")
	}

	_, err = tx.ExecContext(t.Context(), "INSERT INTO users (name) VALUES (?)", "bob")
	if err != nil {
		t.Fatal(err)
	}
	recv(t, ch) // drain Exec event

	err = tx.Commit()
	if err != nil {
		t.Fatal(err)
	}
	commitEv := recv(t, ch)
	if commitEv.Op != event.OpCommit {
		t.Errorf("got Op %v, want OpCommit", commitEv.Op)
	}
}

func TestEventHasDurationAndStartTime(t *testing.T) {
	t.Parallel()

	db, ch := setup(t)

	_, err := db.ExecContext(t.Context(), "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}

	ev := recv(t, ch)
	if ev.Duration <= 0 {
		t.Errorf("expected positive duration, got %v", ev.Duration)
	}
	if ev.StartTime.IsZero() {
		t.Error("expected non-zero StartTime")
	}
}
