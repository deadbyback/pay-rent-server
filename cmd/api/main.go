// Command api is the Apparens server: one binary with subcommands.
//
//	api serve          run the HTTP API
//	api migrate up     apply pending migrations
//	api migrate status list migrations and their state
//	api version        print the build version
//	api keygen         print a new PAYRENT_JWT_SIGNING_KEY
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/deadbyback/pay-rent-server/internal/auth"
	"github.com/deadbyback/pay-rent-server/internal/config"
	"github.com/deadbyback/pay-rent-server/internal/db"
	"github.com/deadbyback/pay-rent-server/internal/httpapi"
	"github.com/deadbyback/pay-rent-server/internal/observability"
	syncsvc "github.com/deadbyback/pay-rent-server/internal/sync"
)

// version is set at build time: -ldflags "-X main.version=..."
var version = "dev"

const usage = "usage: api serve | api migrate up|status | api version | api keygen"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "version":
		fmt.Println(version)
		return nil
	case "keygen":
		key, err := auth.GenerateSigningKey()
		if err != nil {
			return err
		}
		fmt.Println(key)
		return nil
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.Release == "dev" {
		cfg.Release = version
	}
	log := observability.NewLogger(os.Stdout)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch args[0] {
	case "serve":
		return serve(ctx, cfg, log)
	case "migrate":
		if len(args) < 2 {
			return errors.New(usage)
		}
		return migrate(ctx, cfg, log, args[1])
	default:
		return errors.New(usage)
	}
}

func serve(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	flush, err := observability.InitSentry(cfg.SentryDSN, string(cfg.Env), cfg.Release)
	if err != nil {
		return fmt.Errorf("sentry: %w", err)
	}
	defer flush()

	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	authSvc, err := newAuthService(cfg, pool, log)
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: httpapi.NewRouter(httpapi.Deps{
			Log:               log,
			DB:                pool,
			Auth:              authSvc,
			Sync:              syncsvc.NewService(pool, log, time.Now),
			Release:           cfg.Release,
			TrustProxyHeaders: cfg.TrustProxyHeaders,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.HTTPAddr, "release", cfg.Release, "env", cfg.Env)
		errc <- srv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func newAuthService(cfg config.Config, pool *pgxpool.Pool, log *slog.Logger) (*auth.Service, error) {
	key := cfg.JWTSigningKey
	if key == nil {
		log.Warn("PAYRENT_JWT_SIGNING_KEY is not set: using a temporary key, tokens stop working on restart")
		raw, err := auth.GenerateSigningKey()
		if err != nil {
			return nil, err
		}
		key, _ = base64.StdEncoding.DecodeString(raw)
	}
	tokens, err := auth.NewTokenIssuer(key, time.Now)
	if err != nil {
		return nil, err
	}

	httpClient := &http.Client{Timeout: 15 * time.Second}
	var mailer auth.Mailer = auth.LogMailer{Log: log}
	if cfg.Mailer == "brevo" {
		mailer = auth.BrevoMailer{APIKey: cfg.BrevoAPIKey, FromEmail: cfg.MailFrom, FromName: cfg.MailFromName, Client: httpClient}
	}

	var google auth.GoogleTokenVerifier
	if len(cfg.GoogleClientIDs) > 0 {
		google = auth.NewGoogleVerifier(cfg.GoogleClientIDs, auth.GoogleJWKSURL, httpClient, time.Now)
	} else {
		log.Info("PAYRENT_GOOGLE_CLIENT_IDS is not set: Google sign-in is off")
	}

	return auth.NewService(auth.Config{
		Pool:       pool,
		Tokens:     tokens,
		Google:     google,
		Mailer:     mailer,
		CodeSecret: cfg.CodeSecret,
		Log:        log,

		MailDailyLimit: cfg.MailDailyLimit,
	}), nil
}

func migrate(ctx context.Context, cfg config.Config, log *slog.Logger, cmd string) error {
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	provider, closeDB, err := db.Migrator(pool)
	if err != nil {
		return err
	}
	defer func() { _ = closeDB() }()

	switch cmd {
	case "up":
		results, err := provider.Up(ctx)
		for _, r := range results {
			log.Info("migration applied", "version", r.Source.Version, "file", r.Source.Path, "duration_ms", r.Duration.Milliseconds())
		}
		if err != nil {
			return fmt.Errorf("migrate up: %w", err)
		}
		if len(results) == 0 {
			log.Info("database is up to date")
		}
		return nil
	case "status":
		statuses, err := provider.Status(ctx)
		if err != nil {
			return fmt.Errorf("migrate status: %w", err)
		}
		for _, s := range statuses {
			fmt.Printf("%05d  %-8s  %s\n", s.Source.Version, s.State, s.Source.Path)
		}
		return nil
	default:
		return errors.New(usage)
	}
}
