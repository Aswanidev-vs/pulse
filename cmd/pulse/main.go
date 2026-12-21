// Command pulse runs the Pulse HTTP uptime monitoring server.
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

	"pulse/internal/api"
	"pulse/internal/config"
	"pulse/internal/metrics"
	"pulse/internal/monitor"
	"pulse/internal/storage"
)

// version is set at build time with -ldflags "-X main.version=<value>".
var version = "dev"

func main() {
	bootstrap := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := run(); err != nil {
		bootstrap.Error("pulse exited with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)

	logger.Info("starting pulse",
		"version", version,
		"addr", cfg.Addr,
		"db_path", cfg.DBPath,
		"log_level", cfg.LogLevel.String(),
		"check_timeout", cfg.CheckTimeout.String(),
		"default_interval_seconds", cfg.DefaultIntervalSeconds,
		"min_interval_seconds", cfg.MinIntervalSeconds,
		"max_interval_seconds", cfg.MaxIntervalSeconds,
		"seed_demo", cfg.SeedDemo,
		"shutdown_timeout", cfg.ShutdownTimeout.String(),
	)

	// Cancelled on SIGINT/SIGTERM; used for startup work and to trigger shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, err := storage.Open(ctx, cfg.DBPath)
	if err != nil {
		return fmt.Errorf("open storage: %w", err)
	}
	logger.Info("storage ready", "db_path", store.Path())

	if cfg.SeedDemo {
		if err := store.SeedDemo(ctx); err != nil {
			_ = store.Close()
			return fmt.Errorf("seed demo monitors: %w", err)
		}
		logger.Info("demo monitors checked")
	}

	m := metrics.New()

	engine, err := monitor.New(monitor.EngineConfig{
		Store:   store,
		Metrics: m,
		Logger:  logger,
		Timeout: cfg.CheckTimeout,
		// AllowPrivateTargets is deliberately left false. Production Pulse can
		// never be configured to probe private or loopback destinations.
	})
	if err != nil {
		_ = store.Close()
		return fmt.Errorf("create monitoring engine: %w", err)
	}
	if err := engine.Start(ctx); err != nil {
		_ = store.Close()
		return fmt.Errorf("start monitoring engine: %w", err)
	}

	handler := api.New(api.Deps{
		Store:     store,
		Scheduler: engine,
		Metrics:   m,
		Logger:    logger,
		Version:   version,
		Config:    cfg,
	})

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", cfg.Addr)
		serveErr <- srv.ListenAndServe()
	}()

	var serveFailure error
	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveFailure = fmt.Errorf("http server: %w", err)
			logger.Error("http server failed", "error", err)
		}
	case <-ctx.Done():
		logger.Info("shutdown signal received, draining")
	}
	// Restore default signal handling so a second signal terminates immediately.
	stop()

	// Shutdown order: HTTP server first (stop accepting, drain requests), then
	// the monitoring engine (waits for in-flight checks to record), then storage.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Warn("http server shutdown did not complete cleanly", "error", err)
		_ = srv.Close()
	} else {
		logger.Info("http server stopped")
	}

	if err := engine.Stop(shutdownCtx); err != nil {
		logger.Warn("monitoring engine stop did not complete cleanly", "error", err)
	} else {
		logger.Info("monitoring engine stopped")
	}

	if err := store.Close(); err != nil {
		logger.Warn("storage close failed", "error", err)
	} else {
		logger.Info("storage closed")
	}

	if serveFailure != nil {
		return serveFailure
	}
	logger.Info("pulse stopped")
	return nil
}
