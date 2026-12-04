package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/deadbyback/pay-rent-server/internal/httpapi/gen"
)

type fakeDB struct{ err error }

func (f fakeDB) Ping(context.Context) error { return f.err }

func newTestRouter(db Pinger) http.Handler {
	return NewRouter(Deps{
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		DB:      db,
		Release: "test",
	})
}

func do(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, path, nil))
	return rec
}

func TestHealthz(t *testing.T) {
	rec := do(t, newTestRouter(fakeDB{}), http.MethodGet, "/healthz")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["release"] != "test" {
		t.Errorf("release = %q", body["release"])
	}
}

func TestReadyz(t *testing.T) {
	tests := []struct {
		name   string
		db     Pinger
		status int
	}{
		{"database up", fakeDB{}, http.StatusOK},
		{"database down", fakeDB{err: errors.New("down")}, http.StatusServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if rec := do(t, newTestRouter(tt.db), http.MethodGet, "/readyz"); rec.Code != tt.status {
				t.Errorf("status = %d, want %d", rec.Code, tt.status)
			}
		})
	}
}

func TestProblemResponses(t *testing.T) {
	h := newTestRouter(fakeDB{})
	tests := []struct {
		method, path, code string
		status             int
	}{
		{http.MethodGet, "/v1/nope", "not_found", http.StatusNotFound},
		{http.MethodPost, "/healthz", "method_not_allowed", http.StatusMethodNotAllowed},
		{http.MethodGet, "/v1/me", "unauthorized", http.StatusUnauthorized},
	}
	for _, tt := range tests {
		rec := do(t, h, tt.method, tt.path)
		if rec.Code != tt.status {
			t.Errorf("%s %s: status = %d", tt.method, tt.path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
			t.Errorf("%s %s: content type = %q", tt.method, tt.path, ct)
		}
		var p gen.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.Code != tt.code {
			t.Errorf("%s %s: problem = %+v, err = %v", tt.method, tt.path, p, err)
		}
	}
}
