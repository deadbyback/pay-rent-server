// Package testdb gives tests a migrated PostgreSQL schema of their own.
//
// Tests that need it run only when PAYRENT_TEST_DATABASE_URL points to a
// disposable database (CI provides one; locally see README). Each caller
// names its own schema, so test packages running in parallel do not touch
// each other's tables.
package testdb

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/deadbyback/pay-rent-server/internal/db"
)

// Open returns a pool whose search_path is a fresh schema with all
// migrations applied. The schema is dropped when the test ends.
func Open(t *testing.T, schema string) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("PAYRENT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("PAYRENT_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()

	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = admin.Close(ctx) }()
	ident := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "DROP SCHEMA IF EXISTS "+ident+" CASCADE; CREATE SCHEMA "+ident); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	provider, closeDB, err := db.Migrator(pool)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	_ = closeDB()

	t.Cleanup(func() {
		pool.Close()
		c, err := pgx.Connect(context.Background(), url)
		if err != nil {
			return
		}
		defer func() { _ = c.Close(context.Background()) }()
		_, _ = c.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+ident+" CASCADE")
	})
	return pool
}
