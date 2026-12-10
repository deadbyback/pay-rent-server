package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/deadbyback/pay-rent-server/internal/httpapi/gen"
)

func syncHeaders() []string { return []string{"X-Schema-Version", "10", "X-App-Version", "0.6.0"} }

func propertyChange(t *testing.T, id uuid.UUID, name string) map[string]any {
	t.Helper()
	now := "2026-12-01T10:00:00.000Z"
	return map[string]any{"table": "properties", "row": map[string]any{
		"id": id.String(), "name": name, "address": nil, "region_code": nil, "city": nil, "area_m2": nil,
		"residents": 1, "currency": "UAH", "role": "own", "created_at": now, "updated_at": now, "deleted_at": nil,
	}}
}

func TestSyncEndpoints(t *testing.T) {
	e := newEnv(t)
	alex := e.signInByEmail("alex@example.com").AccessToken
	bob := e.signInByEmail("bob@example.com").AccessToken
	p := uuid.New()
	push := map[string]any{"changes": []any{propertyChange(t, p, "Flat")}}

	// Signed in, current app, or nothing.
	e.expect(e.call("POST", "/v1/sync/push", "", push, syncHeaders()...), http.StatusUnauthorized, "unauthorized")
	e.expect(e.call("POST", "/v1/sync/push", alex, push), http.StatusBadRequest, "invalid_request") // no schema version
	e.expect(e.call("POST", "/v1/sync/push", alex, push, "X-Schema-Version", "9"), http.StatusUpgradeRequired, "upgrade_required")
	e.expect(e.call("GET", "/v1/sync/pull", alex, nil, "X-Schema-Version", "9"), http.StatusUpgradeRequired, "upgrade_required")

	r := e.call("POST", "/v1/sync/push", alex, push, syncHeaders()...)
	e.expect(r, http.StatusOK, "")
	res := decode[gen.PushResponse](t, r)
	if len(res.Results) != 1 || res.Results[0].Status != gen.Applied || res.Results[0].Version == nil || *res.Results[0].Version != 1 {
		t.Fatalf("push result = %s", r.body)
	}

	r = e.call("GET", "/v1/sync/pull", alex, nil, syncHeaders()...)
	e.expect(r, http.StatusOK, "")
	page := decode[gen.PullResponse](t, r)
	if len(page.Changes) != 1 || page.Changes[0].Table != gen.SyncTableProperties || page.Changes[0].PropertyId != p || page.HasMore {
		t.Fatalf("pull = %s", r.body)
	}
	var row map[string]any
	if err := json.Unmarshal(page.Changes[0].Row, &row); err != nil || row["name"] != "Flat" {
		t.Fatalf("row = %s", page.Changes[0].Row)
	}

	// The cursor is passed back; with it nothing is new.
	r = e.call("GET", "/v1/sync/pull?limit=10&cursor="+page.Cursor, alex, nil, syncHeaders()...)
	e.expect(r, http.StatusOK, "")
	if again := decode[gen.PullResponse](t, r); len(again.Changes) != 0 || again.Cursor != page.Cursor {
		t.Fatalf("second pull = %s", r.body)
	}
	e.expect(e.call("GET", "/v1/sync/pull?cursor=%21", alex, nil, syncHeaders()...), http.StatusBadRequest, "invalid_cursor")
	e.expect(e.call("GET", "/v1/sync/pull?limit=0", alex, nil, syncHeaders()...), http.StatusBadRequest, "invalid_request")

	// Another account sees nothing and cannot write into it.
	r = e.call("GET", "/v1/sync/pull", bob, nil, syncHeaders()...)
	if other := decode[gen.PullResponse](t, r); len(other.Changes) != 0 {
		t.Fatalf("bob pulled %s", r.body)
	}
	r = e.call("POST", "/v1/sync/push", bob, push, syncHeaders()...)
	e.expect(r, http.StatusOK, "")
	if got := decode[gen.PushResponse](t, r).Results[0].Status; got != gen.Forbidden {
		t.Fatalf("bob's push = %s", r.body)
	}
}

func TestSyncPushLimits(t *testing.T) {
	e := newEnv(t)
	alex := e.signInByEmail("alex@example.com").AccessToken

	many := make([]any, 501)
	for i := range many {
		many[i] = propertyChange(t, uuid.New(), "Flat")
	}
	e.expect(e.call("POST", "/v1/sync/push", alex, map[string]any{"changes": many}, syncHeaders()...), http.StatusRequestEntityTooLarge, "payload_too_large")

	big := propertyChange(t, uuid.New(), strings.Repeat("x", 2<<20))
	e.expect(e.call("POST", "/v1/sync/push", alex, map[string]any{"changes": []any{big}}, syncHeaders()...), http.StatusRequestEntityTooLarge, "payload_too_large")

	// A table this server does not know is that row's problem, not the request's.
	r := e.call("POST", "/v1/sync/push", alex, map[string]any{"changes": []any{map[string]any{"table": "nope", "row": map[string]any{}}}}, syncHeaders()...)
	e.expect(r, http.StatusOK, "")
	if res := decode[gen.PushResponse](t, r).Results[0]; res.Status != gen.Invalid || res.Error == nil || *res.Error != "unknown_table" {
		t.Fatalf("result = %s", r.body)
	}
}
