package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"event_hub/src/config"
	"event_hub/src/db"
	"event_hub/src/routes"
	"event_hub/src/utils"
	"event_hub/src/worker"
)

func main() {
	if err := run(); err != nil {
		// The logger may not be initialized yet, so report to stderr as well.
		fmt.Fprintf(os.Stderr, "event_hub failed to start: %v\n", err)
		os.Exit(1)
	}
}

// run owns the whole service lifecycle so every failure path returns an error
// instead of calling os.Exit deep inside a helper.
func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}

	if err := utils.InitGlobalLogger(utils.LogConfig{
		Level:      cfg.LogLevel,
		Output:     cfg.LogOutput,
		FilePath:   cfg.LogFilePath,
		MaxSizeMB:  cfg.LogMaxSizeMB,
		MaxBackups: cfg.LogMaxBackups,
		MaxAgeDays: cfg.LogMaxAgeDays,
	}); err != nil {
		return fmt.Errorf("initialize logger: %w", err)
	}
	defer func() { _ = utils.Sync() }()

	utils.Info("starting event_hub", map[string]any{
		"addr":         cfg.Addr(),
		"dotenv_files": cfg.DotEnvFiles(),
		"fail_closed":  cfg.AuditWriteFailClosed,
		"log_output":   cfg.LogOutput,
		"log_level":    cfg.LogLevel,
	})

	// The dialect is resolved once and passed down, so bootstrap, open, and the
	// repositories cannot disagree about which engine they are talking to.
	dialect, err := cfg.Dialect()
	if err != nil {
		return fmt.Errorf("resolve database driver: %w", err)
	}

	// Bootstrap prepares the database, opens the pool, and applies embedded
	// migrations on that same pool. It runs before the HTTP server so the service
	// never serves a request against a schema that does not exist yet.
	//
	// The returned pool is the one the service keeps. Opening a second pool after
	// migrating would discard an in-memory SQLite database, because such a database
	// exists only while a connection to it is open.
	bootstrapCtx, cancelBootstrap := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancelBootstrap()
	conn, err := db.Bootstrap(bootstrapCtx, dialect, cfg.DatabaseDSN)
	if err != nil {
		return fmt.Errorf("bootstrap database: %w", err)
	}
	defer func() {
		if cerr := conn.Close(); cerr != nil {
			utils.Warn("closing database failed", map[string]any{"error": cerr.Error()})
		}
	}()

	deps, err := routes.BuildDependencies(cfg, conn)
	if err != nil {
		return fmt.Errorf("build dependencies: %w", err)
	}

	// The worker runs in the background so intake never waits for a destination.
	// It is started before the HTTP server so a backlog left by a previous run
	// begins draining immediately.
	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()

	deliveryWorker := worker.NewDeliveryWorker(
		deps.DeliveryService,
		time.Duration(cfg.DeliveryPollIntervalMs)*time.Millisecond,
	)
	deliveryWorker.Start(workerCtx)

	// Retention runs in the background as maintenance. It is started with the
	// delivery worker so a store left by a previous run is swept immediately
	// rather than waiting for the first interval.
	retentionWorker := worker.NewRetentionWorker(
		deps.RetentionService,
		time.Duration(cfg.RetentionIntervalMs)*time.Millisecond,
	)
	retentionWorker.Start(workerCtx)

	server := &http.Server{
		Addr:              cfg.Addr(),
		Handler:           routes.NewRouter(deps),
		ReadHeaderTimeout: 10 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		utils.Info("http server listening", map[string]any{"addr": cfg.Addr()})
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
			return
		}
		serveErr <- nil
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-serveErr:
		if err != nil {
			return fmt.Errorf("serve http: %w", err)
		}
		return nil
	case sig := <-stop:
		utils.Info("shutdown signal received", map[string]any{"signal": sig.String()})
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(
		context.Background(), time.Duration(cfg.ShutdownTimeoutSeconds)*time.Second)
	defer cancelShutdown()

	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}

	// Stop the workers after the server so in-flight intake still gets its
	// delivery rows, and wait for each loop to exit so no goroutine outlives
	// the process.
	deliveryWorker.Stop(shutdownCtx)
	retentionWorker.Stop(shutdownCtx)

	utils.Info("event_hub stopped", nil)
	return nil
}
