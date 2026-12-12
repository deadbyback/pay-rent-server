package sync_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	syncsvc "github.com/deadbyback/pay-rent-server/internal/sync"
	"github.com/deadbyback/pay-rent-server/internal/testdb"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

type env struct {
	t    *testing.T
	svc  *syncsvc.Service
	pool *pgxpool.Pool
	now  time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := testdb.Open(t, "test_sync")
	// The server clock is an hour ahead of t0, so the small offsets the tests
	// write rows at are in the past and not capped.
	e := &env{t: t, pool: pool, now: t0.Add(time.Hour)}
	e.svc = syncsvc.NewService(pool, slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return e.now })
	return e
}

func (e *env) user(email string) syncsvc.Actor {
	e.t.Helper()
	var id uuid.UUID
	if err := e.pool.QueryRow(context.Background(), `INSERT INTO users (email) VALUES ($1) RETURNING id`, email).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return syncsvc.Actor{UserID: id, SessionID: uuid.New()}
}

type rowMap = map[string]any

func ts(offset time.Duration) string { return t0.Add(offset).Format("2006-01-02T15:04:05.000Z") }

func newID() uuid.UUID { return uuid.Must(uuid.NewV7()) }

func change(table string, row rowMap, property ...uuid.UUID) syncsvc.Change {
	raw, err := json.Marshal(row)
	if err != nil {
		panic(err)
	}
	c := syncsvc.Change{Table: table, Row: raw}
	if len(property) > 0 {
		c.PropertyID = &property[0]
	}
	return c
}

func base(id uuid.UUID, at time.Duration) rowMap {
	return rowMap{"id": id.String(), "created_at": ts(0), "updated_at": ts(at), "deleted_at": nil}
}

func merge(m rowMap, more rowMap) rowMap {
	for k, v := range more {
		m[k] = v
	}
	return m
}

func propertyRow(id uuid.UUID, name string, at time.Duration) rowMap {
	return merge(base(id, at), rowMap{
		"name": name, "address": nil, "region_code": nil, "city": nil, "area_m2": "54.30", "residents": 2, "currency": "UAH", "role": "own",
	})
}

func meterRow(id, property uuid.UUID, at time.Duration) rowMap {
	return merge(base(id, at), rowMap{
		"property_id": property.String(), "type": "gas", "unit": "m3", "serial": nil, "digits": 5, "fraction_digits": 3,
		"installed_at": ts(0), "initial_value": "100.000", "initial_value_night": nil, "initial_photo_id": nil,
		"replaced_by_id": nil, "supplier_id": nil, "supplier_name": nil, "supplier_account": nil, "supplier_link": nil,
		"submit_from_day": nil, "submit_to_day": nil,
	})
}

func readingRow(id, meter uuid.UUID, day int, value string, at time.Duration) rowMap {
	return merge(base(id, at), rowMap{
		"meter_id": meter.String(), "taken_at": time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC).Format("2006-01-02T15:04:05.000Z"),
		"value": value, "value_night": nil, "source": "manual", "photo_id": nil, "note": nil,
	})
}

func (e *env) push(a syncsvc.Actor, changes ...syncsvc.Change) []syncsvc.Result {
	e.t.Helper()
	res, err := e.svc.Push(context.Background(), a, changes)
	if err != nil {
		e.t.Fatalf("push: %v", err)
	}
	if len(res) != len(changes) {
		e.t.Fatalf("got %d results for %d changes", len(res), len(changes))
	}
	return res
}

func (e *env) pull(a syncsvc.Actor, cursor string, limit int) syncsvc.PullPage {
	e.t.Helper()
	page, err := e.svc.Pull(context.Background(), a.UserID, cursor, limit)
	if err != nil {
		e.t.Fatalf("pull: %v", err)
	}
	return page
}

// pullAll follows the cursor to the end.
func (e *env) pullAll(a syncsvc.Actor, cursor string, limit int) ([]syncsvc.PullChange, string) {
	e.t.Helper()
	var all []syncsvc.PullChange
	for range 100 {
		page := e.pull(a, cursor, limit)
		all = append(all, page.Changes...)
		cursor = page.Cursor
		if !page.HasMore {
			return all, cursor
		}
	}
	e.t.Fatal("pull never ended")
	return nil, ""
}

func (e *env) wantStatus(res syncsvc.Result, status syncsvc.Status, code string) {
	e.t.Helper()
	if res.Status != status || res.Error != code {
		e.t.Fatalf("result = %s %q (%s), want %s %q", res.Status, res.Error, res.Table, status, code)
	}
}

func field(t *testing.T, raw json.RawMessage, name string) any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("row is not JSON: %s", raw)
	}
	return m[name]
}

func tablesOf(changes []syncsvc.PullChange) []string {
	out := make([]string, len(changes))
	for i, c := range changes {
		out[i] = c.Table
	}
	return out
}
