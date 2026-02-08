package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"os/signal"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/mickamy/sql-scope/scope"
	"github.com/mickamy/sql-scope/scope/driver"
)

const dsn = "postgres://postgres:postgres@localhost:5432/db?sslmode=disable"

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	s, err := scope.New(ctx)
	if err != nil {
		return fmt.Errorf("scope: %w", err)
	}
	defer s.Close()

	name := driver.Wrap("pgx", s)
	db, err := sql.Open(name, dsn)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer func() { _ = db.Close() }()

	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping: %w", err)
	}
	fmt.Println("connected to postgres, scope server on :9091")

	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS users (
			id SERIAL PRIMARY KEY,
			name TEXT NOT NULL,
			created_at TIMESTAMPTZ DEFAULT NOW()
		)
	`); err != nil {
		return fmt.Errorf("create table: %w", err)
	}

	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	for i := 1; ; i++ {
		doQueries(ctx, db, i)
		doTransaction(ctx, db, i)

		select {
		case <-ctx.Done():
			fmt.Println("shutting down")
			return nil
		case <-ticker.C:
		}
	}
}

func doQueries(ctx context.Context, db *sql.DB, i int) {
	name := fmt.Sprintf("user-%d", i)

	_, err := db.ExecContext(ctx, "INSERT INTO users (name) VALUES ($1)", name)
	if err != nil {
		log.Printf("insert: %v", err)
		return
	}

	var count int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		log.Printf("count: %v", err)
		return
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		log.Printf("begin: %v", err)
		return
	}

	_, err = tx.ExecContext(ctx, "UPDATE users SET name = $1 WHERE name = $2", name+"-updated", name)
	if err != nil {
		_ = tx.Rollback()
		log.Printf("update: %v", err)
		return
	}

	if err := tx.Commit(); err != nil {
		log.Printf("commit: %v", err)
		return
	}

	fmt.Printf("[%d] inserted + updated %s (total: %d)\n", i, name, count)
}

func doTransaction(ctx context.Context, db *sql.DB, i int) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		log.Printf("tx begin: %v", err)
		return
	}
	defer func() { _ = tx.Rollback() }()

	name := fmt.Sprintf("tx-user-%d", i)
	if _, err := tx.ExecContext(ctx, "INSERT INTO users (name) VALUES ($1)", name); err != nil {
		log.Printf("tx insert: %v", err)
		return
	}

	var count int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		log.Printf("tx count: %v", err)
		return
	}

	if err := tx.Commit(); err != nil {
		log.Printf("tx commit: %v", err)
		return
	}

	fmt.Printf("[%d] tx committed %s (total: %d)\n", i, name, count)
}
