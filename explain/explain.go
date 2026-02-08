package explain

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Result holds the output of an EXPLAIN ANALYZE query.
type Result struct {
	Plan     string
	Duration time.Duration
}

// Client wraps a database connection for running EXPLAIN ANALYZE queries.
type Client struct {
	db *sql.DB
}

// NewClient creates a new Client from an existing *sql.DB.
func NewClient(db *sql.DB) *Client {
	return &Client{db: db}
}

// Run executes EXPLAIN ANALYZE for the given query with optional args.
func (c *Client) Run(ctx context.Context, query string, args []string) (*Result, error) {
	anyArgs := make([]any, len(args))
	for i, a := range args {
		anyArgs[i] = a
	}

	start := time.Now()
	rows, err := c.db.QueryContext(ctx, "EXPLAIN ANALYZE "+query, anyArgs...)
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows: %w", err)
	}

	return &Result{
		Plan:     strings.Join(lines, "\n"),
		Duration: time.Since(start),
	}, nil
}

// Close closes the underlying database connection.
func (c *Client) Close() error {
	if err := c.db.Close(); err != nil {
		return fmt.Errorf("close: %w", err)
	}
	return nil
}
