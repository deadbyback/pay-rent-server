package db

import (
	"context"
	"os"
	"testing"
)

// Runs only when PAYRENT_TEST_DATABASE_URL points to a disposable database
// (CI provides one; locally: docker compose up -d postgres, see README).
func TestMigrationsUpDownUp(t *testing.T) {
	url := os.Getenv("PAYRENT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("PAYRENT_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	provider, closeDB, err := Migrator(pool)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeDB() }()

	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("up: %v", err)
	}
	if _, err := provider.DownTo(ctx, 0); err != nil {
		t.Fatalf("down: %v", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}

	// uuidv7() comes from PostgreSQL 18; fail loudly on an older server.
	var id string
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (email) VALUES ('test@example.com') RETURNING id::text`).Scan(&id); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if id[14] != '7' {
		t.Errorf("id %s is not UUID v7", id)
	}
}
