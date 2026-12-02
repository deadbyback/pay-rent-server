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
		"missing database":  {},
		"unknown env":       {"PAYRENT_DATABASE_URL": "postgres://x", "PAYRENT_ENV": "staging"},
		"bad shutdown time": {"PAYRENT_DATABASE_URL": "postgres://x", "PAYRENT_SHUTDOWN_TIMEOUT": "soon"},
	}
	for name, values := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := load(env(values)); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}
