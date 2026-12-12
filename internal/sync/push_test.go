package sync_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	syncsvc "github.com/deadbyback/pay-rent-server/internal/sync"
)

func TestFirstPushCreatesPropertyAndPullReturnsParentsFirst(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	p, m, r := newID(), newID(), newID()

	// The request lists the child first: the server sorts parents first.
	res := e.push(alex,
		change("readings", readingRow(r, m, 1, "101.500", time.Minute)),
		change("meters", meterRow(m, p, time.Minute)),
		change("properties", propertyRow(p, "Flat", time.Minute)),
	)
	for _, x := range res {
		e.wantStatus(x, syncsvc.Applied, "")
		if x.Version != 1 {
			t.Errorf("%s version = %d, want 1", x.Table, x.Version)
		}
	}

	got, cursor := e.pullAll(alex, "", 500)
	if want := []string{"properties", "meters", "readings"}; !reflect.DeepEqual(tablesOf(got), want) {
		t.Fatalf("tables = %v, want %v", tablesOf(got), want)
	}
	prop := got[0]
	if prop.PropertyID != p || prop.Version != 1 {
		t.Errorf("property change = %+v", prop)
	}
	// Decimals come back without trailing zeros, times in UTC milliseconds.
	if v := field(t, prop.Row, "area_m2"); v != "54.3" {
		t.Errorf("area_m2 = %v, want 54.3", v)
	}
	if v := field(t, got[2].Row, "value"); v != "101.5" {
		t.Errorf("value = %v, want 101.5", v)
	}
	if v := field(t, got[2].Row, "taken_at"); v != "2026-12-01T00:00:00.000Z" {
		t.Errorf("taken_at = %v", v)
	}
	if v := field(t, got[0].Row, "deleted_at"); v != nil {
		t.Errorf("deleted_at = %v, want null", v)
	}

	// Nothing new after the cursor.
	if again, _ := e.pullAll(alex, cursor, 500); len(again) != 0 {
		t.Errorf("second pull returned %d rows", len(again))
	}
}

func TestLastWriteWinsAndReplay(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	p := newID()
	e.push(alex, change("properties", propertyRow(p, "Flat", time.Minute)))

	// A newer edit wins and gets the next version.
	res := e.push(alex, change("properties", propertyRow(p, "Flat 2", 2*time.Minute)))
	e.wantStatus(res[0], syncsvc.Applied, "")
	if res[0].Version != 2 {
		t.Errorf("version = %d, want 2", res[0].Version)
	}

	// An older edit loses; the answer carries the server's row.
	res = e.push(alex, change("properties", propertyRow(p, "Old", 30*time.Second)))
	e.wantStatus(res[0], syncsvc.Stale, "")
	if v := field(t, res[0].ServerRow, "name"); v != "Flat 2" {
		t.Errorf("server_row name = %v", v)
	}

	// Sending the winning row again changes nothing.
	res = e.push(alex, change("properties", propertyRow(p, "Flat 2", 2*time.Minute)))
	e.wantStatus(res[0], syncsvc.Stale, "")

	got, _ := e.pullAll(alex, "", 500)
	if len(got) != 1 || field(t, got[0].Row, "name") != "Flat 2" {
		t.Fatalf("pull = %+v", got)
	}
}

func TestFutureUpdatedAtIsCapped(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	p := newID()
	// A phone with a clock one day ahead.
	e.push(alex, change("properties", propertyRow(p, "Fast clock", 24*time.Hour)))

	var stored time.Time
	if err := e.pool.QueryRow(context.Background(), `SELECT updated_at FROM properties WHERE id = $1`, p).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if want := e.now.Add(5 * time.Minute); !stored.Equal(want) {
		t.Fatalf("updated_at = %v, want %v", stored, want)
	}

	// A real edit made six minutes later still wins.
	e.now = e.now.Add(6 * time.Minute)
	res := e.push(alex, change("properties", propertyRow(p, "Honest clock", time.Hour+6*time.Minute)))
	e.wantStatus(res[0], syncsvc.Applied, "")
}

func TestOtherUsersCannotTouchAProperty(t *testing.T) {
	e := newEnv(t)
	alex, bob := e.user("alex@example.com"), e.user("bob@example.com")
	p, m := newID(), newID()
	e.push(alex, change("properties", propertyRow(p, "Alex's flat", time.Minute)), change("meters", meterRow(m, p, time.Minute)))

	// Overwriting the property row, adding to it, or adopting its meter.
	res := e.push(bob,
		change("properties", propertyRow(p, "Mine now", time.Hour)),
		change("meters", meterRow(newID(), p, time.Hour)),
		change("readings", readingRow(newID(), m, 2, "1", time.Hour)),
	)
	for _, x := range res {
		e.wantStatus(x, syncsvc.Forbidden, "")
	}
	// A meter id of Alex's pushed under Bob's own property.
	bobsFlat := newID()
	res = e.push(bob, change("properties", propertyRow(bobsFlat, "Bob's", time.Minute)), change("meters", meterRow(m, bobsFlat, time.Hour)))
	e.wantStatus(res[0], syncsvc.Applied, "")
	e.wantStatus(res[1], syncsvc.Forbidden, "property_mismatch")

	if got, _ := e.pullAll(bob, "", 500); len(got) != 1 || got[0].PropertyID != bobsFlat {
		t.Errorf("bob sees %+v", got)
	}
	var name string
	if err := e.pool.QueryRow(context.Background(), `SELECT name FROM properties WHERE id = $1`, p).Scan(&name); err != nil || name != "Alex's flat" {
		t.Errorf("property name = %q, %v", name, err)
	}
}

func TestInvalidRows(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	p, m := newID(), newID()
	e.push(alex, change("properties", propertyRow(p, "Flat", time.Minute)), change("meters", meterRow(m, p, time.Minute)))

	tests := []struct {
		name string
		c    syncsvc.Change
		code string
	}{
		{"unknown table", change("widgets", rowMap{"id": newID().String()}), "unknown_table"},
		{"not an object", syncsvc.Change{Table: "readings", Row: json.RawMessage(`[1]`)}, "bad_row"},
		{"unknown field", change("readings", merge(readingRow(newID(), m, 2, "1", time.Hour), rowMap{"colour": "red"})), "unknown_field:colour"},
		{"missing field", change("readings", rowMap{"id": newID().String()}), "missing_field:created_at"},
		{"decimal as number", change("readings", merge(readingRow(newID(), m, 2, "1", time.Hour), rowMap{"value": 1.5})), "bad_field:value"},
		{"too many digits", change("readings", readingRow(newID(), m, 2, "1234567890123", time.Hour)), "bad_field:value"},
		{"bad enum", change("readings", merge(readingRow(newID(), m, 2, "1", time.Hour), rowMap{"source": "guess"})), "bad_field:source"},
		{"bad time", change("readings", merge(readingRow(newID(), m, 2, "1", time.Hour), rowMap{"taken_at": "yesterday"})), "bad_field:taken_at"},
		{"nil uuid", change("readings", merge(readingRow(newID(), m, 2, "1", time.Hour), rowMap{"meter_id": uuid.Nil.String()})), "bad_field:meter_id"},
		{"missing parent", change("readings", readingRow(newID(), newID(), 2, "1", time.Hour)), "parent_missing"},
		{"photo without property", change("photos", merge(base(newID(), time.Hour), rowMap{"sha256": strings.Repeat("a", 64), "taken_at": ts(0)})), "property_required"},
		{"photo bad hash", change("photos", merge(base(newID(), time.Hour), rowMap{"sha256": "xyz", "taken_at": ts(0)}), p), "constraint"},
		{"wrong property claimed", change("readings", readingRow(newID(), m, 2, "1", time.Hour), newID()), "property_mismatch"},
		{"missing photo", change("readings", merge(readingRow(newID(), m, 2, "1", time.Hour), rowMap{"photo_id": newID().String()})), "parent_missing"},
		{"empty name", change("properties", propertyRow(newID(), "", time.Hour)), "constraint"},
		{"statement id not derived", change("statements", merge(base(newID(), time.Hour), rowMap{
			"property_id": p.String(), "period": "2026-11", "status": "draft", "total_minor": nil, "closed_at": nil})), "bad_statement_id"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := e.push(alex, tc.c)
			e.wantStatus(res[0], syncsvc.Invalid, tc.code)
		})
	}

	// One bad row does not take the good ones down with it.
	good := newID()
	res := e.push(alex,
		change("readings", readingRow(newID(), newID(), 3, "1", time.Hour)),
		change("readings", readingRow(good, m, 3, "5", time.Hour)),
	)
	e.wantStatus(res[0], syncsvc.Invalid, "parent_missing")
	e.wantStatus(res[1], syncsvc.Applied, "")
}

func TestUnknownPropertyWithoutItsRow(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	p := newID()
	res := e.push(alex, change("meters", meterRow(newID(), p, time.Minute)))
	e.wantStatus(res[0], syncsvc.Invalid, "parent_missing")
	// A property whose own row is bad is not created, and nothing hangs on it.
	res = e.push(alex, change("properties", propertyRow(p, "", time.Minute)), change("meters", meterRow(newID(), p, time.Minute)))
	e.wantStatus(res[0], syncsvc.Invalid, "constraint")
	e.wantStatus(res[1], syncsvc.Invalid, "parent_missing")
	if got, _ := e.pullAll(alex, "", 500); len(got) != 0 {
		t.Errorf("pull = %+v", got)
	}
}

func TestDuplicateReadingOfADay(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	p, m := newID(), newID()
	e.push(alex, change("properties", propertyRow(p, "Flat", time.Minute)), change("meters", meterRow(m, p, time.Minute)))

	first, later, earlier := newID(), newID(), newID()
	e.wantStatus(e.push(alex, change("readings", readingRow(first, m, 5, "10", 2*time.Minute)))[0], syncsvc.Applied, "")

	// The same day from another phone, written later: it wins and the first
	// reading becomes a deletion.
	res := e.push(alex, change("readings", readingRow(later, m, 5, "11", 3*time.Minute)))
	e.wantStatus(res[0], syncsvc.Applied, "")
	got, _ := e.pullAll(alex, "", 500)
	live := map[string]any{}
	for _, c := range got {
		if c.Table == "readings" {
			live[field(t, c.Row, "id").(string)] = field(t, c.Row, "deleted_at")
		}
	}
	if live[first.String()] == nil || live[later.String()] != nil {
		t.Fatalf("deleted_at by reading = %v", live)
	}

	// A third one written earlier than the winner loses: it is kept as a
	// deletion and the answer names the winner.
	res = e.push(alex, change("readings", readingRow(earlier, m, 5, "9", 90*time.Second)))
	e.wantStatus(res[0], syncsvc.Duplicate, "")
	if res[0].WinnerID == nil || *res[0].WinnerID != later {
		t.Errorf("winner = %v, want %v", res[0].WinnerID, later)
	}
	if field(t, res[0].ServerRow, "deleted_at") == nil {
		t.Errorf("server_row is not a deletion: %s", res[0].ServerRow)
	}
	// A submission can still point at the loser; the app re-points it later.
	sub := merge(base(newID(), 4*time.Minute), rowMap{
		"meter_id": m.String(), "reading_id": earlier.String(), "submitted_at": ts(time.Minute),
		"channel": "viber", "confirmation": nil, "photo_id": nil,
	})
	e.wantStatus(e.push(alex, change("submissions", sub))[0], syncsvc.Applied, "")

	// Deleting the winner frees the day.
	del := readingRow(later, m, 5, "11", 5*time.Minute)
	del["deleted_at"] = ts(5 * time.Minute)
	e.wantStatus(e.push(alex, change("readings", del))[0], syncsvc.Applied, "")
	e.wantStatus(e.push(alex, change("readings", readingRow(newID(), m, 5, "12", 6*time.Minute)))[0], syncsvc.Applied, "")
}

func statementRow(p uuid.UUID, period, status string, at time.Duration) rowMap {
	r := merge(base(syncsvc.StatementID(p, period), at), rowMap{
		"property_id": p.String(), "period": period, "status": status, "total_minor": nil, "closed_at": nil,
	})
	if status == "closed" {
		r["total_minor"] = 12345
		r["closed_at"] = ts(at)
	}
	return r
}

func lineRow(statement, charge uuid.UUID, at time.Duration, amount int) rowMap {
	return merge(base(newID(), at), rowMap{
		"statement_id": statement.String(), "charge_id": charge.String(), "position": 0, "title": "Gas", "kind": "per_unit",
		"unit": "m3", "meter_id": nil, "quantity": "10.5", "unit_price": "7.9596", "amount_minor": amount,
		"prev_value": nil, "curr_value": nil, "prev_reading_id": nil, "curr_reading_id": nil, "adjustment_minor": 0, "comment": nil,
	})
}

func chargeRow(id, p uuid.UUID) rowMap {
	return merge(base(id, time.Minute), rowMap{
		"property_id": p.String(), "kind": "per_unit", "meter_id": nil, "zone": "any", "title": "Gas",
		"annual_capacity": nil, "active_months": 4095,
	})
}

func TestStatementClosedTwiceKeepsOneSnapshot(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	p, charge := newID(), newID()
	e.push(alex, change("properties", propertyRow(p, "Flat", time.Minute)), change("charges", chargeRow(charge, p)))
	st := syncsvc.StatementID(p, "2026-11")

	// Phone A closes November at minute 10.
	a1, a2 := lineRow(st, charge, 10*time.Minute, 100), lineRow(st, charge, 10*time.Minute, 200)
	res := e.push(alex, change("statements", statementRow(p, "2026-11", "closed", 10*time.Minute)), change("statement_lines", a1), change("statement_lines", a2))
	for _, x := range res {
		e.wantStatus(x, syncsvc.Applied, "")
	}

	// Phone B closed it later, with different lines. Its set replaces A's.
	b1 := lineRow(st, charge, 20*time.Minute, 300)
	res = e.push(alex, change("statements", statementRow(p, "2026-11", "closed", 20*time.Minute)), change("statement_lines", b1))
	e.wantStatus(res[0], syncsvc.Applied, "")
	e.wantStatus(res[1], syncsvc.Applied, "")

	live := func() int {
		var n int
		if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM statement_lines WHERE statement_id = $1 AND deleted_at IS NULL`, st).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := live(); n != 1 {
		t.Fatalf("live lines = %d, want 1 (B's)", n)
	}

	// Phone A, offline for a while, pushes its old lines now: they lose.
	late := lineRow(st, charge, 10*time.Minute, 400)
	res = e.push(alex, change("statement_lines", late))
	e.wantStatus(res[0], syncsvc.Stale, "")
	if field(t, res[0].ServerRow, "deleted_at") == nil {
		t.Errorf("late line was not turned into a deletion: %s", res[0].ServerRow)
	}
	if n := live(); n != 1 {
		t.Errorf("live lines = %d, want 1", n)
	}

	// The loser's own statement row is stale too.
	res = e.push(alex, change("statements", statementRow(p, "2026-11", "closed", 10*time.Minute)))
	e.wantStatus(res[0], syncsvc.Stale, "")

	// Draft adjustments are plain rows: a later line on a draft is accepted.
	dst := syncsvc.StatementID(p, "2026-12")
	adj := lineRow(dst, charge, 30*time.Minute, 0)
	res = e.push(alex, change("statements", statementRow(p, "2026-12", "draft", 30*time.Minute)), change("statement_lines", adj))
	e.wantStatus(res[0], syncsvc.Applied, "")
	e.wantStatus(res[1], syncsvc.Applied, "")
	res = e.push(alex, change("statement_lines", lineRow(dst, charge, 31*time.Minute, 0)))
	e.wantStatus(res[0], syncsvc.Applied, "")
}

func TestPaymentsAndPhotos(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	p, m := newID(), newID()
	photo := newID()
	photoRow := merge(base(photo, time.Minute), rowMap{"sha256": strings.Repeat("ab", 32), "taken_at": ts(time.Minute)})
	reading := merge(readingRow(newID(), m, 4, "7", time.Minute), rowMap{"photo_id": photo.String()})
	e.wantStatus(e.push(alex, change("properties", propertyRow(p, "Flat", time.Minute)))[0], syncsvc.Applied, "")
	res := e.push(alex, change("meters", meterRow(m, p, time.Minute)), change("readings", reading), change("photos", photoRow, p))
	for _, x := range res {
		e.wantStatus(x, syncsvc.Applied, "")
	}
	// The photo cannot move to another property afterwards.
	other := newID()
	e.wantStatus(e.push(alex, change("properties", propertyRow(other, "Other", time.Minute)))[0], syncsvc.Applied, "")
	moved := merge(base(photo, time.Hour), rowMap{"sha256": strings.Repeat("ab", 32), "taken_at": ts(time.Minute)})
	e.wantStatus(e.push(alex, change("photos", moved, other))[0], syncsvc.Forbidden, "property_mismatch")

	st := syncsvc.StatementID(p, "2026-11")
	e.push(alex, change("statements", statementRow(p, "2026-11", "closed", 10*time.Minute)))
	pay := func(amount int) rowMap {
		return merge(base(newID(), 11*time.Minute), rowMap{"statement_id": st.String(), "paid_at": ts(0), "amount_minor": amount, "note": nil})
	}
	// Two phones each add a payment: both survive.
	res = e.push(alex, change("payments", pay(1000)), change("payments", pay(2000)))
	e.wantStatus(res[0], syncsvc.Applied, "")
	e.wantStatus(res[1], syncsvc.Applied, "")
	e.wantStatus(e.push(alex, change("payments", pay(0)))[0], syncsvc.Invalid, "constraint")

	got, _ := e.pullAll(alex, "", 500)
	n := 0
	for _, c := range got {
		if c.Table == "payments" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("pulled %d payments, want 2", n)
	}
}

func TestMeterReplacementMayComeInTheSameBatch(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	p, old, replacement := newID(), newID(), newID()
	oldRow := meterRow(old, p, time.Minute)
	oldRow["replaced_by_id"] = replacement.String()
	res := e.push(alex,
		change("properties", propertyRow(p, "Flat", time.Minute)),
		change("meters", oldRow),
		change("meters", meterRow(replacement, p, time.Minute)),
	)
	for _, x := range res {
		e.wantStatus(x, syncsvc.Applied, "")
	}
	// A replacement that is nowhere is refused.
	bad := meterRow(newID(), p, time.Minute)
	bad["replaced_by_id"] = newID().String()
	e.wantStatus(e.push(alex, change("meters", bad))[0], syncsvc.Invalid, "parent_missing")
}

func TestPushLimit(t *testing.T) {
	e := newEnv(t)
	alex := e.user("alex@example.com")
	changes := make([]syncsvc.Change, syncsvc.MaxChanges+1)
	if _, err := e.svc.Push(context.Background(), alex, changes); !errors.Is(err, syncsvc.ErrTooManyChanges) {
		t.Fatalf("err = %v, want ErrTooManyChanges", err)
	}
	if res, err := e.svc.Push(context.Background(), alex, nil); err != nil || len(res) != 0 {
		t.Fatalf("empty push = %v, %v", res, err)
	}
}
