// Package observability sets up structured logging and error reporting.
package observability

import (
	"io"
	"log/slog"
	"time"

	"github.com/getsentry/sentry-go"
)

// NewLogger returns a JSON logger. Logs never carry request bodies or
// email addresses; identify users by id only.
func NewLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

// InitSentry enables error reporting when dsn is set and returns a flush
// function to call on shutdown.
func InitSentry(dsn, env, release string) (func(), error) {
	if dsn == "" {
		return func() {}, nil
	}
	err := sentry.Init(sentry.ClientOptions{
		Dsn:         dsn,
		Environment: "server-" + env,
		Release:     release,
		// No user data, cookies, query strings or bodies; headers go through
		// the SDK's built-in deny list (Authorization is scrubbed).
		DataCollection: &sentry.DataCollection{
			UserInfo:    sentry.Set(false),
			Cookies:     &sentry.KeyValueCollectionBehavior{Mode: sentry.CollectionOff},
			QueryParams: &sentry.KeyValueCollectionBehavior{Mode: sentry.CollectionOff},
			HTTPBodies:  []sentry.BodyType{},
		},
	})
	if err != nil {
		return nil, err
	}
	return func() { sentry.Flush(2 * time.Second) }, nil
}
