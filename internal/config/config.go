// Package config reads the server configuration from environment variables.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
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
	// TrustProxyHeaders takes the client IP from X-Forwarded-For; only
	// behind Caddy.
	TrustProxyHeaders bool

	// JWTSigningKey is the 32-byte Ed25519 seed for access tokens. Empty in
	// local mode means an ephemeral key (tokens die with the process).
	JWTSigningKey []byte
	// CodeSecret keys the HMAC of emailed sign-in codes.
	CodeSecret []byte
	// GoogleClientIDs are the accepted audiences of Google ID tokens; empty
	// disables Google sign-in.
	GoogleClientIDs []string

	// Mailer is "log" (local only, prints codes) or "brevo".
	Mailer       string
	BrevoAPIKey  string
	MailFrom     string
	MailFromName string
	// MailDailyLimit caps the sign-in code e-mails the server sends per 24
	// hours (the mail provider's quota is shared by everybody). Zero means
	// the built-in default.
	MailDailyLimit int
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

	cfg.TrustProxyHeaders = getenv("PAYRENT_TRUST_PROXY_HEADERS") == "true"

	var errs []error
	if raw := getenv("PAYRENT_JWT_SIGNING_KEY"); raw != "" {
		key, err := base64.StdEncoding.DecodeString(raw)
		if err != nil || len(key) != 32 {
			errs = append(errs, errors.New("PAYRENT_JWT_SIGNING_KEY must be 32 bytes, base64 (api keygen prints one)"))
		}
		cfg.JWTSigningKey = key
	}
	cfg.CodeSecret = []byte(getenv("PAYRENT_CODE_SECRET"))
	for _, id := range strings.Split(getenv("PAYRENT_GOOGLE_CLIENT_IDS"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			cfg.GoogleClientIDs = append(cfg.GoogleClientIDs, id)
		}
	}
	cfg.Mailer = withDefault(getenv("PAYRENT_MAILER"), "log")
	cfg.BrevoAPIKey = getenv("PAYRENT_BREVO_API_KEY")
	cfg.MailFrom = getenv("PAYRENT_MAIL_FROM")
	cfg.MailFromName = withDefault(getenv("PAYRENT_MAIL_FROM_NAME"), "Apparens")

	if raw := strings.TrimSpace(getenv("PAYRENT_MAIL_DAILY_LIMIT")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			errs = append(errs, errors.New("PAYRENT_MAIL_DAILY_LIMIT must be a positive whole number"))
		}
		cfg.MailDailyLimit = n
	}

	switch cfg.Mailer {
	case "log":
	case "brevo":
		if cfg.BrevoAPIKey == "" || cfg.MailFrom == "" {
			errs = append(errs, errors.New("PAYRENT_MAILER=brevo needs PAYRENT_BREVO_API_KEY and PAYRENT_MAIL_FROM"))
		}
	default:
		errs = append(errs, fmt.Errorf("PAYRENT_MAILER: unknown mailer %q", cfg.Mailer))
	}

	switch cfg.Env {
	case EnvLocal, EnvProd:
	default:
		errs = append(errs, fmt.Errorf("PAYRENT_ENV: unknown environment %q", cfg.Env))
	}
	if cfg.Env == EnvProd {
		if cfg.JWTSigningKey == nil {
			errs = append(errs, errors.New("PAYRENT_JWT_SIGNING_KEY is required in prod"))
		}
		if len(cfg.CodeSecret) < 32 {
			errs = append(errs, errors.New("PAYRENT_CODE_SECRET of at least 32 characters is required in prod"))
		}
		if cfg.Mailer == "log" {
			errs = append(errs, errors.New("PAYRENT_MAILER=log is not allowed in prod: it writes sign-in codes to the log"))
		}
	} else if len(cfg.CodeSecret) == 0 {
		cfg.CodeSecret = []byte("local-development-code-secret")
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
