package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/deadbyback/pay-rent-server/internal/httpapi/gen"
)

// childTables are the tables that hold the rows of a property.
var childTables = []string{
	"submissions", "reminders", "payments", "statement_lines", "statements", "tariff_rates",
	"charges", "readings", "meter_schemes", "meters", "photos", "property_clocks", "property_members",
}

// seedProperty creates a property owned by token's account with a row in every
// table that references another one, photos included.
func (e *env) seedProperty(token string, owner uuid.UUID) uuid.UUID {
	e.t.Helper()
	p := uuid.New()
	e.expect(e.call("POST", "/v1/sync/push", token,
		map[string]any{"changes": []any{propertyChange(e.t, p, "Flat")}}, syncHeaders()...), http.StatusOK, "")
	photo, meter, reading, charge, stmt := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	const ts = "'2026-12-01T10:00:00Z', '2026-12-01T10:00:00Z', '2026-12-01T10:00:00Z'"
	steps := []string{
		`INSERT INTO photos (id, property_id, version, sha256, taken_at, created_at, updated_at)
		 VALUES ('` + photo.String() + `', '` + p.String() + `', 2, repeat('a', 64), ` + ts + `)`,
		`INSERT INTO meters (id, property_id, version, type, unit, digits, installed_at, initial_value, initial_photo_id, created_at, updated_at)
		 VALUES ('` + meter.String() + `', '` + p.String() + `', 3, 'cold_water', 'm3', 5, '2026-01-01T00:00:00Z', 0, '` + photo.String() + `', '2026-12-01T10:00:00Z', '2026-12-01T10:00:00Z')`,
		`INSERT INTO readings (id, property_id, version, meter_id, taken_at, value, source, photo_id, created_at, updated_at)
		 VALUES ('` + reading.String() + `', '` + p.String() + `', 4, '` + meter.String() + `', '2026-12-01T10:00:00Z', 10, 'manual', '` + photo.String() + `', '2026-12-01T10:00:00Z', '2026-12-01T10:00:00Z')`,
		`INSERT INTO charges (id, property_id, version, kind, meter_id, title, created_at, updated_at)
		 VALUES ('` + charge.String() + `', '` + p.String() + `', 5, 'per_unit', '` + meter.String() + `', 'Water', '2026-12-01T10:00:00Z', '2026-12-01T10:00:00Z')`,
		`INSERT INTO statements (id, property_id, version, period, status, created_at, updated_at)
		 VALUES ('` + stmt.String() + `', '` + p.String() + `', 6, '2026-12', 'draft', '2026-12-01T10:00:00Z', '2026-12-01T10:00:00Z')`,
		`INSERT INTO statement_lines (id, property_id, version, statement_id, charge_id, title, kind, unit, created_at, updated_at)
		 VALUES ('` + uuid.NewString() + `', '` + p.String() + `', 7, '` + stmt.String() + `', '` + charge.String() + `', 'Water', 'per_unit', 'm3', '2026-12-01T10:00:00Z', '2026-12-01T10:00:00Z')`,
		`INSERT INTO payments (id, property_id, version, statement_id, paid_at, amount_minor, created_at, updated_at)
		 VALUES ('` + uuid.NewString() + `', '` + p.String() + `', 8, '` + stmt.String() + `', '2026-12-02T10:00:00Z', 100, '2026-12-01T10:00:00Z', '2026-12-01T10:00:00Z')`,
	}
	for _, q := range steps {
		if _, err := e.pool.Exec(e.t.Context(), q); err != nil {
			e.t.Fatalf("seed: %v\n%s", err, q)
		}
	}
	return p
}

func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(e.t.Context(), query, args...).Scan(&n); err != nil {
		e.t.Fatalf("count: %v", err)
	}
	return n
}

func (e *env) propertyRows(p uuid.UUID) int {
	e.t.Helper()
	n := e.count("SELECT count(*) FROM properties WHERE id = $1", p)
	for _, table := range childTables {
		n += e.count("SELECT count(*) FROM "+table+" WHERE property_id = $1", p)
	}
	return n
}

func TestDeleteAccount(t *testing.T) {
	e := newEnv(t)
	alex := e.signInByEmail("alex@example.com")
	bob := e.signInByEmail("bob@example.com")
	alexProp := e.seedProperty(alex.AccessToken, alex.User.Id)
	bobProp := e.seedProperty(bob.AccessToken, bob.User.Id)
	if e.propertyRows(alexProp) < 10 {
		t.Fatalf("seed produced only %d rows", e.propertyRows(alexProp))
	}
	// A second device of the same account.
	second := e.signInByEmail("alex@example.com")

	e.expect(e.call("DELETE", "/v1/me", "", map[string]any{"code": "123456"}), http.StatusUnauthorized, "unauthorized")
	e.expect(e.call("DELETE", "/v1/me", alex.AccessToken, nil), http.StatusBadRequest, "invalid_request")
	e.expect(e.call("DELETE", "/v1/me", alex.AccessToken, map[string]any{"code": "12ab"}), http.StatusBadRequest, "invalid_request")

	// Without a code asked for, or with the wrong one, nothing is deleted.
	e.expect(e.call("DELETE", "/v1/me", alex.AccessToken, map[string]any{"code": "123456"}), http.StatusForbidden, "invalid_code")
	e.expect(e.call("POST", "/v1/auth/email/start", "", map[string]any{"email": "alex@example.com"}), http.StatusNoContent, "")
	code := e.outbox.lastCode(t, "alex@example.com")
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	e.expect(e.call("DELETE", "/v1/me", alex.AccessToken, map[string]any{"code": wrong}), http.StatusForbidden, "invalid_code")
	if e.propertyRows(alexProp) == 0 || e.count("SELECT count(*) FROM users WHERE id = $1", alex.User.Id) != 1 {
		t.Fatal("data deleted without a valid code")
	}
	// A code sent to somebody else does not confirm Alex's deletion.
	e.expect(e.call("POST", "/v1/auth/email/start", "", map[string]any{"email": "bob@example.com"}), http.StatusNoContent, "")
	bobCode := e.outbox.lastCode(t, "bob@example.com")
	if bobCode != code {
		e.expect(e.call("DELETE", "/v1/me", alex.AccessToken, map[string]any{"code": bobCode}), http.StatusForbidden, "invalid_code")
	}

	e.expect(e.call("DELETE", "/v1/me", alex.AccessToken, map[string]any{"code": code}), http.StatusNoContent, "")
	if got := e.call("DELETE", "/v1/me", alex.AccessToken, map[string]any{"code": code}); got.status != http.StatusUnauthorized {
		t.Fatalf("second delete = %d", got.status)
	}

	// Everything of Alex is gone, Bob's data is not touched.
	if n := e.propertyRows(alexProp); n != 0 {
		t.Errorf("%d rows of the deleted property remain", n)
	}
	for q, want := range map[string]int{
		"SELECT count(*) FROM users WHERE lower(email) = 'alex@example.com'":      0,
		"SELECT count(*) FROM auth_identities WHERE subject = 'alex@example.com'": 0,
		"SELECT count(*) FROM sessions":                                           1,
		"SELECT count(*) FROM email_codes WHERE email = 'alex@example.com'":       0,
		"SELECT count(*) FROM users":                                              1,
	} {
		if got := e.count(q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
	if e.propertyRows(bobProp) < 10 {
		t.Error("another account's data was touched")
	}

	// Every token of the account is dead, on every device.
	for _, a := range []struct{ access, refresh string }{
		{alex.AccessToken, alex.RefreshToken}, {second.AccessToken, second.RefreshToken},
	} {
		e.expect(e.call("GET", "/v1/me", a.access, nil), http.StatusUnauthorized, "unauthorized")
		e.expect(e.call("POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": a.refresh}), http.StatusUnauthorized, "invalid_refresh_token")
	}

	// The same address can start over with an empty account.
	again := e.signInByEmail("alex@example.com")
	if again.User.Id == alex.User.Id {
		t.Error("new account reuses the old id")
	}
}

func TestDeleteAccountWithGoogleIdentity(t *testing.T) {
	e := newEnv(t)
	r := e.call("POST", "/v1/auth/google", "", map[string]any{"id_token": "google:sub1:gina@example.com", "device": android})
	e.expect(r, http.StatusOK, "")
	gina := decode[gen.AuthResult](t, r)
	// The code goes to the account's address even though Gina signs in with Google.
	e.expect(e.call("POST", "/v1/auth/email/start", "", map[string]any{"email": "gina@example.com"}), http.StatusNoContent, "")
	code := e.outbox.lastCode(t, "gina@example.com")
	e.expect(e.call("DELETE", "/v1/me", gina.AccessToken, map[string]any{"code": code}), http.StatusNoContent, "")
	if n := e.count("SELECT count(*) FROM users") + e.count("SELECT count(*) FROM auth_identities"); n != 0 {
		t.Errorf("%d rows left", n)
	}
}

func TestDeleteAccountSharedProperty(t *testing.T) {
	e := newEnv(t)
	owner := e.signInByEmail("owner@example.com")
	heir := e.signInByEmail("heir@example.com")
	heir2 := e.signInByEmail("heir2@example.com")
	tenant := e.signInByEmail("tenant@example.com")

	// Shared with family: the longest-standing family member inherits it.
	shared := e.seedProperty(owner.AccessToken, owner.User.Id)
	// Shared only with a tenant: nobody is left to run it, it goes away.
	rented := e.seedProperty(owner.AccessToken, owner.User.Id)
	add := func(p uuid.UUID, u uuid.UUID, role, at string) {
		t.Helper()
		_, err := e.pool.Exec(t.Context(),
			"INSERT INTO property_members (property_id, user_id, role, created_at) VALUES ($1, $2, $3, $4)", p, u, role, at)
		if err != nil {
			t.Fatal(err)
		}
	}
	add(shared, heir2.User.Id, "family", "2026-12-03T00:00:00Z")
	add(shared, heir.User.Id, "family", "2026-12-02T00:00:00Z")
	add(rented, tenant.User.Id, "tenant", "2026-12-02T00:00:00Z")

	e.expect(e.call("POST", "/v1/auth/email/start", "", map[string]any{"email": "owner@example.com"}), http.StatusNoContent, "")
	code := e.outbox.lastCode(t, "owner@example.com")
	e.expect(e.call("DELETE", "/v1/me", owner.AccessToken, map[string]any{"code": code}), http.StatusNoContent, "")

	if e.propertyRows(shared) < 10 {
		t.Error("the shared property was deleted")
	}
	var role string
	if err := e.pool.QueryRow(t.Context(),
		"SELECT role FROM property_members WHERE property_id = $1 AND user_id = $2", shared, heir.User.Id).Scan(&role); err != nil || role != "owner" {
		t.Errorf("heir's role = %q, %v", role, err)
	}
	if got := e.count("SELECT count(*) FROM property_members WHERE property_id = $1 AND role = 'owner'", shared); got != 1 {
		t.Errorf("%d owners", got)
	}
	if n := e.propertyRows(rented); n != 0 {
		t.Errorf("%d rows of the rented property remain", n)
	}
	// The heir still sees the property through sync.
	r := e.call("GET", "/v1/sync/pull", heir.AccessToken, nil, syncHeaders()...)
	e.expect(r, http.StatusOK, "")
}
