package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/getsentry/sentry-go"

	"github.com/deadbyback/pay-rent-server/internal/auth"
	"github.com/deadbyback/pay-rent-server/internal/httpapi/gen"
	syncsvc "github.com/deadbyback/pay-rent-server/internal/sync"
)

var (
	errDatabaseUnavailable = errors.New("database unavailable")
	errUpgradeRequired     = errors.New("app too old for sync")
)

type problemSpec struct {
	status int
	code   string
}

var problems = []struct {
	err  error
	spec problemSpec
}{
	{auth.ErrInvalidEmail, problemSpec{http.StatusBadRequest, "invalid_email"}},
	{auth.ErrInvalidRequest, problemSpec{http.StatusBadRequest, "invalid_request"}},
	{auth.ErrRateLimited, problemSpec{http.StatusTooManyRequests, "rate_limited"}},
	{auth.ErrInvalidCode, problemSpec{http.StatusUnauthorized, "invalid_code"}},
	{auth.ErrConfirmationFailed, problemSpec{http.StatusForbidden, "invalid_code"}},
	{auth.ErrInvalidToken, problemSpec{http.StatusUnauthorized, "invalid_token"}},
	{auth.ErrInvalidRefresh, problemSpec{http.StatusUnauthorized, "invalid_refresh_token"}},
	{auth.ErrRefreshReused, problemSpec{http.StatusUnauthorized, "refresh_reused"}},
	{auth.ErrRefreshSuperseded, problemSpec{http.StatusUnauthorized, "refresh_superseded"}},
	{auth.ErrUnauthorized, problemSpec{http.StatusUnauthorized, "unauthorized"}},
	{auth.ErrNotFound, problemSpec{http.StatusNotFound, "not_found"}},
	{auth.ErrGoogleNotAvailable, problemSpec{http.StatusServiceUnavailable, "google_unavailable"}},
	{errDatabaseUnavailable, problemSpec{http.StatusServiceUnavailable, "database_unavailable"}},
	{errUpgradeRequired, problemSpec{http.StatusUpgradeRequired, "upgrade_required"}},
	{syncsvc.ErrTooManyChanges, problemSpec{http.StatusRequestEntityTooLarge, "payload_too_large"}},
	{syncsvc.ErrInvalidCursor, problemSpec{http.StatusBadRequest, "invalid_cursor"}},
}

func writeProblem(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/problem+json")
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="pay-rent"`)
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(gen.Problem{
		Type:   "about:blank",
		Title:  http.StatusText(status),
		Status: status,
		Code:   code,
	})
}

// responseErrorHandler turns handler errors into RFC 9457 problems. Unknown
// errors are logged and reported; their text never reaches the client.
func responseErrorHandler(log *slog.Logger) func(http.ResponseWriter, *http.Request, error) {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		for _, p := range problems {
			if errors.Is(err, p.err) {
				writeProblem(w, p.spec.status, p.spec.code)
				return
			}
		}
		if hub := sentry.GetHubFromContext(r.Context()); hub != nil {
			hub.CaptureException(err)
		} else {
			sentry.CaptureException(err)
		}
		log.ErrorContext(r.Context(), "request failed", "error", err, "path", r.URL.Path)
		writeProblem(w, http.StatusInternalServerError, "internal")
	}
}

// requestErrorHandler answers malformed requests (bad JSON, bad parameters,
// a body over the limit).
func requestErrorHandler(w http.ResponseWriter, _ *http.Request, err error) {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		writeProblem(w, http.StatusRequestEntityTooLarge, "payload_too_large")
		return
	}
	writeProblem(w, http.StatusBadRequest, "invalid_request")
}
