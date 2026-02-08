package explain_test

import (
	"database/sql"
	"testing"

	"github.com/mickamy/sql-scope/explain"
)

func TestNewClient(t *testing.T) {
	t.Parallel()

	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Skipf("sqlite3 driver not available: %v", err)
	}
	defer func() { _ = db.Close() }()

	client := explain.NewClient(db)
	if client == nil {
		t.Fatal("expected non-nil client")
	}
	if err := client.Close(); err != nil {
		t.Fatalf("unexpected close error: %v", err)
	}
}

func TestRun_InvalidDB(t *testing.T) {
	t.Parallel()

	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Skipf("sqlite3 driver not available: %v", err)
	}
	// Close the DB first to force an error.
	_ = db.Close()

	client := explain.NewClient(db)
	_, err = client.Run(t.Context(), "SELECT 1", nil)
	if err == nil {
		t.Fatal("expected error from closed DB, got nil")
	}
}
