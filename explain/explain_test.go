package explain_test

import (
	"database/sql"
	"testing"

	"github.com/mickamy/sql-scope/explain"
)

func TestDetectDriver(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		dsn     string
		want    string
		wantErr bool
	}{
		{name: "postgres scheme", dsn: "postgres://user:pass@localhost:5432/db", want: "pgx"},
		{name: "postgresql scheme", dsn: "postgresql://user:pass@localhost/db", want: "pgx"},
		{name: "postgres uppercase", dsn: "POSTGRES://user:pass@localhost/db", want: "pgx"},
		{name: "postgres key=value", dsn: "host=localhost dbname=test user=postgres", want: "pgx"},
		{name: "mysql tcp", dsn: "user:pass@tcp(localhost:3306)/db", want: "mysql"},
		{name: "mysql unix", dsn: "user:pass@unix(/tmp/mysql.sock)/db", want: "mysql"},
		{name: "mysql scheme", dsn: "mysql://user:pass@localhost/db", want: "mysql"},
		{name: "empty", dsn: "", wantErr: true},
		{name: "unrecognizable", dsn: "justgarbage", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := explain.DetectDriver(tt.dsn)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMode_String(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		mode explain.Mode
		want string
	}{
		{name: "explain", mode: explain.Explain, want: "EXPLAIN"},
		{name: "explain analyze", mode: explain.Analyze, want: "EXPLAIN ANALYZE"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.mode.String(); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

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
	_, err = client.Run(t.Context(), explain.Explain, "SELECT 1", nil)
	if err == nil {
		t.Fatal("expected error from closed DB, got nil")
	}
}
