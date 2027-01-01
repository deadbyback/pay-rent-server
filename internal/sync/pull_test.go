package sync_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	gosync "sync"
	"testing"
	"time"

	"github.com/google/uuid"

	syncsvc "github.com/deadbyback/pay-rent-server/internal/sync"
)

func TestPullPagesNeverSplitAVersion(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	p, m := newID(), newID()
	e.push(alex, change("properties", propertyRow(p, "Flat", time.Minute)), change("meters", meterRow(m, p, time.Minute)))
	// Version 2 holds 12 readings, version 3 two more.
	var batch []syncsvc.Change
	for day := 1; day <= 12; day++ {
		batch = append(batch, change("readings", readingRow(newID(), m, day, fmt.Sprint(day), 2*time.Minute)))
	}
	e.push(alex, batch...)
	e.push(alex, change("readings", readingRow(newID(), m, 13, "13", 3*time.Minute)), change("readings", readingRow(newID(), m, 14, "14", 3*time.Minute)))

	var seen []syncsvc.PullChange
	cursor := ""
	pages := 0
	for {
		page := e.pull(alex, cursor, 5)
		pages++
		if len(page.Changes) > 0 {
			// Every row of the last version of the page is on the page.
			last := page.Changes[len(page.Changes)-1].Version
			var n int
			for _, c := range page.Changes {
				if c.Version == last {
					n++
				}
			}
			want := map[int64]int{1: 2, 2: 12, 3: 2}[last]
			if n != want {
				t.Fatalf("page %d holds %d of %d rows of version %d", pages, n, want, last)
			}
		}
		seen = append(seen, page.Changes...)
		cursor = page.Cursor
		if !page.HasMore {
			break
		}
		if pages > 10 {
			t.Fatal("too many pages")
		}
	}
	if len(seen) != 16 {
		t.Fatalf("pulled %d rows, want 16", len(seen))
	}
	for i := 1; i < len(seen); i++ {
		if seen[i].Version < seen[i-1].Version {
			t.Fatalf("versions out of order at %d: %d after %d", i, seen[i].Version, seen[i-1].Version)
		}
	}
}

func TestPullFromCursorSeesOnlyNewVersions(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	p, m := newID(), newID()
	e.push(alex, change("properties", propertyRow(p, "Flat", time.Minute)), change("meters", meterRow(m, p, time.Minute)))
	_, cursor := e.pullAll(alex, "", 500)

	r := newID()
	e.push(alex, change("readings", readingRow(r, m, 3, "3", 2*time.Minute)))
	got, cursor := e.pullAll(alex, cursor, 500)
	if len(got) != 1 || got[0].Table != "readings" || got[0].Version != 2 {
		t.Fatalf("pull = %+v", got)
	}
	if again, _ := e.pullAll(alex, cursor, 500); len(again) != 0 {
		t.Fatalf("pull again = %+v", again)
	}
}

func TestSeveralPropertiesAndRevoking(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	p1, p2 := newID(), newID()
	e.push(alex, change("properties", propertyRow(p1, "One", time.Minute)), change("properties", propertyRow(p2, "Two", time.Minute)))

	got, cursor := e.pullAll(alex, "", 1) // one row a page: they must still arrive
	if len(got) != 2 {
		t.Fatalf("pulled %d rows, want 2", len(got))
	}

	// Access to Two is withdrawn (stage 4 does this through membership).
	if _, err := e.pool.Exec(context.Background(), `UPDATE property_members SET removed_at = now() WHERE property_id = $1`, p2); err != nil {
		t.Fatal(err)
	}
	page := e.pull(alex, cursor, 500)
	if !slices.Equal(page.Revoked, []uuid.UUID{p2}) || len(page.Changes) != 0 {
		t.Fatalf("page = %+v", page)
	}
	// The cursor forgets it, so it is not revoked twice.
	if again := e.pull(alex, page.Cursor, 500); len(again.Revoked) != 0 {
		t.Fatalf("revoked again: %+v", again.Revoked)
	}
}

func TestInvalidCursor(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	// Not base64, not JSON, a key that is no UUID, a negative version.
	for _, c := range []string{"!!!", "bm90IGpzb24", "eyJ4IjoxfQ", "eyIwMTkyMDAwMC0wMDAwLTcwMDAtODAwMC0wMDAwMDAwMDAwMDAiOi0xfQ"} {
		if _, err := e.svc.Pull(context.Background(), alex.UserID, c, 10); !errors.Is(err, syncsvc.ErrInvalidCursor) {
			t.Errorf("cursor %q: err = %v", c, err)
		}
	}
}

func TestConcurrentPushesToOneProperty(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	p, m := newID(), newID()
	e.push(alex, change("properties", propertyRow(p, "Flat", time.Minute)), change("meters", meterRow(m, p, time.Minute)))

	const n = 8
	var wg gosync.WaitGroup
	versions := make([]int64, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := e.svc.Push(context.Background(), alex, []syncsvc.Change{
				change("readings", readingRow(newID(), m, i+1, fmt.Sprint(i), 2*time.Minute)),
			})
			if err != nil || res[0].Status != syncsvc.Applied {
				t.Errorf("push %d: %v %+v", i, err, res)
				return
			}
			versions[i] = res[0].Version
		}()
	}
	wg.Wait()
	slices.Sort(versions)
	for i, v := range versions {
		if want := int64(i + 2); v != want {
			t.Fatalf("versions = %v: each push must get its own consecutive version", versions)
		}
	}
	// And the first push of a property raced by two devices of one user.
	q := newID()
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := e.svc.Push(context.Background(), alex, []syncsvc.Change{change("properties", propertyRow(q, "New", 2*time.Minute))}); err != nil {
				t.Errorf("racing create: %v", err)
			}
		}()
	}
	wg.Wait()
	var owners int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM property_members WHERE property_id = $1 AND role = 'owner'`, q).Scan(&owners); err != nil || owners != 1 {
		t.Fatalf("owners = %d, %v", owners, err)
	}
}

// The app keeps property_id in a NOT NULL column: a meter sent back without
// it stops the app's sync.
func TestSentMeterRowsCarryPropertyID(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	p, m := newID(), newID()
	e.push(alex, change("properties", propertyRow(p, "Flat", time.Minute)), change("meters", meterRow(m, p, time.Minute)))

	propertyOf := func(raw json.RawMessage) any {
		t.Helper()
		var row map[string]any
		if err := json.Unmarshal(raw, &row); err != nil {
			t.Fatal(err)
		}
		return row["property_id"]
	}

	changes, _ := e.pullAll(alex, "", 100)
	var pulled bool
	for _, c := range changes {
		if c.Table != "meters" {
			continue
		}
		pulled = true
		if got := propertyOf(c.Row); got != p.String() {
			t.Fatalf("pulled meter property_id = %v, want %s", got, p)
		}
	}
	if !pulled {
		t.Fatal("meter not pulled")
	}

	// An older copy is stale; the answer carries the server's row.
	res := e.push(alex, change("meters", meterRow(m, p, 0)))
	e.wantStatus(res[0], syncsvc.Stale, "")
	if got := propertyOf(res[0].ServerRow); got != p.String() {
		t.Fatalf("server_row property_id = %v, want %s", got, p)
	}
}
