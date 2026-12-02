// Package config reads the server configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Environment names the deployment the process runs in.
type Environment string

const (
	EnvLocal Environment = "local"
	EnvProd  Environment = "prod"
)

// Config is the whole server configuration. Secrets come only from the
// environment, never from files in the repository.
type Config struct {
	Env Environment
	// HTTPAddr is the address the public API listens on, e.g. ":8080".
	HTTPAddr string
	// DatabaseURL is a PostgreSQL connection string.
	DatabaseURL string
	// SentryDSN enables error reporting when set.
	SentryDSN string
	// Release is the build version reported to Sentry and /healthz.
	Release string
	// ShutdownTimeout bounds graceful shutdown.
	ShutdownTimeout time.Duration
}

// Load reads the configuration from the environment.
func Load() (Config, error) {
	return load(os.Getenv)
}

func load(getenv func(string) string) (Config, error) {
	cfg := Config{
		Env:             Environment(withDefault(getenv("PAYRENT_ENV"), string(EnvLocal))),
		HTTPAddr:        withDefault(getenv("PAYRENT_HTTP_ADDR"), ":8080"),
		DatabaseURL:     getenv("PAYRENT_DATABASE_URL"),
		SentryDSN:       getenv("PAYRENT_SENTRY_DSN"),
		Release:         withDefault(getenv("PAYRENT_RELEASE"), "dev"),
		ShutdownTimeout: 15 * time.Second,
	}
	if raw := getenv("PAYRENT_SHUTDOWN_TIMEOUT"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("PAYRENT_SHUTDOWN_TIMEOUT: %w", err)
		}
		cfg.ShutdownTimeout = d
	}

	var errs []error
	switch cfg.Env {
	case EnvLocal, EnvProd:
	default:
		errs = append(errs, fmt.Errorf("PAYRENT_ENV: unknown environment %q", cfg.Env))
	}
	if cfg.DatabaseURL == "" {
		errs = append(errs, errors.New("PAYRENT_DATABASE_URL is required"))
	}
	return cfg, errors.Join(errs...)
}

func withDefault(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
