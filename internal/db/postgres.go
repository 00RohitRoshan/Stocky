package db

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"time"

	_ "github.com/lib/pq"
	"github.com/sirupsen/logrus"
)

//go:embed migrations/001_init.sql
var initMigrationSQL string

// Connect opens a PostgreSQL connection pool and verifies connectivity.
func Connect(dsn string, log *logrus.Logger) (*sql.DB, error) {
	conn, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open postgres connection: %w", err)
	}

	conn.SetMaxOpenConns(25)
	conn.SetMaxIdleConns(10)
	conn.SetConnMaxLifetime(30 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := conn.PingContext(ctx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("failed to ping postgres: %w", err)
	}

	log.Info("Connected to PostgreSQL database")
	return conn, nil
}

// RunMigrations executes the embedded SQL schema initialization idempotently.
func RunMigrations(ctx context.Context, conn *sql.DB, log *logrus.Logger) error {
	if _, err := conn.ExecContext(ctx, initMigrationSQL); err != nil {
		return fmt.Errorf("failed to run initial migration: %w", err)
	}
	log.Info("Database migrations applied successfully")
	return nil
}
