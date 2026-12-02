// Command api is the Pay Rent server: one binary with subcommands.
//
//	api serve          run the HTTP API
//	api migrate up     apply pending migrations
//	api migrate status list migrations and their state
//	api version        print the build version
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/deadbyback/pay-rent-server/internal/config"
	"github.com/deadbyback/pay-rent-server/internal/db"
	"github.com/deadbyback/pay-rent-server/internal/httpapi"
	"github.com/deadbyback/pay-rent-server/internal/observability"
)

// version is set at build time: -ldflags "-X main.version=..."
var version = "dev"

const usage = "usage: api serve | api migrate up|status | api version"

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
	if args[0] == "version" {
		fmt.Println(version)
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

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           httpapi.NewRouter(httpapi.Deps{Log: log, DB: pool, Release: cfg.Release}),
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
