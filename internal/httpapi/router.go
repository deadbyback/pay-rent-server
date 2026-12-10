// Package httpapi wires the HTTP routes and middleware of the public API.
// Routes and request/response types are generated from api/openapi.yaml.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/deadbyback/pay-rent-server/internal/auth"
	"github.com/deadbyback/pay-rent-server/internal/httpapi/gen"
	syncsvc "github.com/deadbyback/pay-rent-server/internal/sync"
)

// Pinger reports whether a dependency is reachable; *pgxpool.Pool fits.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Deps are what the routes need.
type Deps struct {
	Log     *slog.Logger
	DB      Pinger
	Auth    *auth.Service
	Sync    *syncsvc.Service
	Release string
	// TrustProxyHeaders takes the client IP from X-Forwarded-For. Enable only
	// behind exactly one proxy that sets it (Caddy in production).
	TrustProxyHeaders bool
}

// Request body limits.
const (
	maxBodyBytes     = 2 << 20 // ordinary requests
	maxSyncBodyBytes = 1 << 20 // /v1/sync/push (BACKEND.md §7.4)
)

// NewRouter builds the API handler.
func NewRouter(d Deps) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	if d.TrustProxyHeaders {
		// Caddy is the single proxy: the last X-Forwarded-For entry is the
		// client it saw.
		r.Use(middleware.ClientIPFromXFFTrustedProxies(1))
	} else {
		r.Use(middleware.ClientIPFromRemoteAddr)
	}
	r.Use(recoverer(d.Log))
	r.Use(requestLogger(d.Log))
	r.Use(middleware.Timeout(30 * time.Second))
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			limit := int64(maxBodyBytes)
			if req.URL.Path == "/v1/sync/push" {
				limit = maxSyncBodyBytes
			}
			req.Body = http.MaxBytesReader(w, req.Body, limit)
			next.ServeHTTP(w, req)
		})
	})
	r.Use(withClient)

	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusNotFound, "not_found")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusMethodNotAllowed, "method_not_allowed")
	})

	strict := gen.NewStrictHandlerWithOptions(
		&server{db: d.DB, auth: d.Auth, sync: d.Sync, release: d.Release},
		[]gen.StrictMiddlewareFunc{requireAuth(d.Auth)},
		gen.StrictHTTPServerOptions{
			RequestErrorHandlerFunc:  requestErrorHandler,
			ResponseErrorHandlerFunc: responseErrorHandler(d.Log),
		},
	)
	return gen.HandlerWithOptions(strict, gen.ChiServerOptions{
		BaseRouter:       r,
		ErrorHandlerFunc: requestErrorHandler,
	})
}

func requestLogger(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)
			// Path only: no query strings, bodies or headers in logs.
			log.InfoContext(r.Context(), "request",
				"method", r.Method,
				"path", r.URL.Path,
				"status", ww.Status(),
				"bytes", ww.BytesWritten(),
				"duration_ms", time.Since(start).Milliseconds(),
				"request_id", middleware.GetReqID(r.Context()),
			)
		})
	}
}

func recoverer(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				rec := recover()
				if rec == nil {
					return
				}
				if rec == http.ErrAbortHandler { //nolint:errorlint // sentinel compared by identity, as net/http does
					panic(rec)
				}
				sentry.CurrentHub().Clone().RecoverWithContext(r.Context(), rec)
				log.ErrorContext(r.Context(), "panic", "panic", rec, "path", r.URL.Path)
				writeProblem(w, http.StatusInternalServerError, "internal")
			}()
			next.ServeHTTP(w, r)
		})
	}
}
