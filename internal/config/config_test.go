package config

import (
	"testing"
	"time"
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := load(env(map[string]string{"PAYRENT_DATABASE_URL": "postgres://x"}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Env != EnvLocal || cfg.HTTPAddr != ":8080" || cfg.Release != "dev" {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
	if cfg.ShutdownTimeout != 15*time.Second {
		t.Errorf("shutdown timeout = %v", cfg.ShutdownTimeout)
	}
}

func TestLoadErrors(t *testing.T) {
	tests := map[string]map[string]string{
		"missing database":        {},
		"unknown env":             {"PAYRENT_DATABASE_URL": "postgres://x", "PAYRENT_ENV": "staging"},
		"bad shutdown time":       {"PAYRENT_DATABASE_URL": "postgres://x", "PAYRENT_SHUTDOWN_TIMEOUT": "soon"},
		"bad signing key":         {"PAYRENT_DATABASE_URL": "postgres://x", "PAYRENT_JWT_SIGNING_KEY": "c2hvcnQ="},
		"mail limit not a number": {"PAYRENT_DATABASE_URL": "postgres://x", "PAYRENT_MAIL_DAILY_LIMIT": "many"},
		"mail limit zero":         {"PAYRENT_DATABASE_URL": "postgres://x", "PAYRENT_MAIL_DAILY_LIMIT": "0"},
		"brevo without key":       {"PAYRENT_DATABASE_URL": "postgres://x", "PAYRENT_MAILER": "brevo"},
		"prod without secrets": {
			"PAYRENT_DATABASE_URL": "postgres://x", "PAYRENT_ENV": "prod",
		},
		"prod with log mailer": {
			"PAYRENT_DATABASE_URL": "postgres://x", "PAYRENT_ENV": "prod",
			"PAYRENT_JWT_SIGNING_KEY": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
			"PAYRENT_CODE_SECRET":     "0123456789abcdef0123456789abcdef",
		},
	}
	for name, values := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := load(env(values)); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestLoadProd(t *testing.T) {
	cfg, err := load(env(map[string]string{
		"PAYRENT_DATABASE_URL":      "postgres://x",
		"PAYRENT_ENV":               "prod",
		"PAYRENT_JWT_SIGNING_KEY":   "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		"PAYRENT_CODE_SECRET":       "0123456789abcdef0123456789abcdef",
		"PAYRENT_MAILER":            "brevo",
		"PAYRENT_BREVO_API_KEY":     "key",
		"PAYRENT_MAIL_FROM":         "no-reply@example.com",
		"PAYRENT_GOOGLE_CLIENT_IDS": " a.apps.googleusercontent.com , ,b ",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(cfg.JWTSigningKey) != 32 || len(cfg.GoogleClientIDs) != 2 || cfg.GoogleClientIDs[0] != "a.apps.googleusercontent.com" {
		t.Errorf("unexpected config: %+v", cfg)
	}
}

func TestMailDailyLimit(t *testing.T) {
	cfg, err := load(env(map[string]string{"PAYRENT_DATABASE_URL": "postgres://x"}))
	if err != nil || cfg.MailDailyLimit != 0 {
		t.Fatalf("default: limit = %d, err = %v (0 means the built-in default)", cfg.MailDailyLimit, err)
	}
	cfg, err = load(env(map[string]string{"PAYRENT_DATABASE_URL": "postgres://x", "PAYRENT_MAIL_DAILY_LIMIT": " 120 "}))
	if err != nil || cfg.MailDailyLimit != 120 {
		t.Fatalf("limit = %d, err = %v", cfg.MailDailyLimit, err)
	}
}
