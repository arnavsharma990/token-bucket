// Command ratelimitd runs the rate limiting service: JSON API, metrics and
// the dashboard.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	tokenbucket "github.com/arnavsharma990/token-bucket"
	"github.com/arnavsharma990/token-bucket/pkg/api"
	"github.com/arnavsharma990/token-bucket/pkg/metrics"
	"github.com/arnavsharma990/token-bucket/pkg/service"
)

// Injected at build time with -ldflags "-X main.version=... -X main.commit=...".
var (
	version = "dev"
	commit  = "none"
)

func main() {
	if err := run(); err != nil {
		slog.Error("ratelimitd exited", slog.Any("error", err))
		os.Exit(1)
	}
}

func run() error {
	var (
		addr      = flag.String("addr", ":8080", "HTTP listen address")
		algorithm = flag.String("algorithm", "token-bucket", "default limiter algorithm")
		capacity  = flag.Float64("capacity", 100, "default limiter capacity")
		refill    = flag.Float64("refill", 10, "default limiter refill per second")
		window    = flag.Duration("window", time.Minute, "default window for windowed algorithms")
		ttl       = flag.Duration("ttl", 10*time.Minute, "idle bucket TTL")
		logLevel  = flag.String("log-level", "info", "log level: debug, info, warn or error")
		showVer   = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()

	if *showVer {
		fmt.Printf("ratelimitd %s (%s)\n", version, commit)
		return nil
	}

	level := slog.LevelInfo
	switch strings.ToLower(*logLevel) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(logger)

	store := tokenbucket.NewMemoryStore(tokenbucket.WithMemoryTTL(*ttl))
	defer store.Close()

	registry := metrics.NewRegistry()
	manager := service.NewManager(store, registry)

	_, err := manager.Upsert(service.LimiterConfig{
		Name:       "default",
		Algorithm:  *algorithm,
		Capacity:   *capacity,
		RefillRate: *refill,
		WindowMS:   window.Milliseconds(),
		TTLMS:      ttl.Milliseconds(),
	})
	if err != nil {
		return fmt.Errorf("seed limiter: %w", err)
	}

	handler := api.New(api.Config{
		Manager:  manager,
		Registry: registry,
		Logger:   logger,
		Version:  version,
		Commit:   commit,
	})

	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("ratelimitd listening",
			slog.String("addr", *addr),
			slog.String("version", version),
			slog.String("algorithm", *algorithm),
			slog.Float64("capacity", *capacity),
			slog.Float64("refill_per_sec", *refill),
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutting down")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
