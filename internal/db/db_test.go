package db_test

import (
	"context"
	"testing"

	"github.com/deadbyback/pay-rent-server/internal/db"
	"github.com/deadbyback/pay-rent-server/internal/testdb"
)

func TestMigrationsDownUp(t *testing.T) {
	pool := testdb.Open(t, "test_db_migrations") // already migrated up
	ctx := context.Background()

	provider, closeDB, err := db.Migrator(pool)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeDB() }()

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
