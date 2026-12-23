package worker

import (
	"context"
	"sync"
	"time"

	"event_hub/src/services"
	"event_hub/src/utils"
)

// RetentionWorker runs the retention sweep in the background.
//
// The sweep is periodic rather than request-driven: retention is maintenance, not
// part of intake, and running it on a request path would make a caller wait for
// a delete it did not ask for.
type RetentionWorker struct {
	service  *services.RetentionService
	interval time.Duration

	// cancel stops the loop. It is created in Start so a worker that was never
	// started has nothing to cancel.
	cancel context.CancelFunc

	// done is closed when the loop has returned, so Stop can wait for the
	// goroutine instead of leaving it running after the process is told to exit.
	done chan struct{}

	// mu guards started so a second Start cannot launch a second loop over the
	// same rows.
	mu      sync.Mutex
	started bool
}

// NewRetentionWorker builds a worker over the retention service.
func NewRetentionWorker(service *services.RetentionService, interval time.Duration) *RetentionWorker {
	return &RetentionWorker{
		service:  service,
		interval: interval,
	}
}

// Start launches the retention loop.
//
// Starting twice is a no-op so a caller cannot accidentally run two loops that
// compete for the same rows.
func (w *RetentionWorker) Start(parent context.Context) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.started {
		return
	}
	w.started = true
	ctx, cancel := context.WithCancel(parent)
	w.cancel = cancel
	done := make(chan struct{})
	w.done = done

	go w.loop(ctx, done)
	utils.Info("retention worker started", map[string]any{
		"interval_ms": w.interval.Milliseconds(),
	})
}

// Stop cancels the loop and waits for it to return.
func (w *RetentionWorker) Stop(ctx context.Context) {
	w.mu.Lock()
	cancel := w.cancel
	done := w.done
	started := w.started
	w.started = false
	w.cancel = nil
	w.done = nil
	w.mu.Unlock()

	if !started || cancel == nil {
		return
	}

	cancel()

	select {
	case <-done:
		utils.Info("retention worker stopped", nil)
	case <-ctx.Done():
		utils.Warn("retention worker did not stop before the shutdown deadline", map[string]any{
			"error": ctx.Err().Error(),
		})
	}
}

// loop sweeps on every tick until the context is cancelled.
func (w *RetentionWorker) loop(ctx context.Context, done chan struct{}) {
	defer close(done)

	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		w.sweep(ctx)

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// sweep runs one retention pass and logs a failure without stopping the loop.
//
// A transient database failure must not kill the worker: the expired rows stay
// and the next tick retries them. Stopping the loop would turn a recoverable
// outage into unbounded growth.
func (w *RetentionWorker) sweep(ctx context.Context) {
	if _, err := w.service.Sweep(ctx); err != nil {
		if ctx.Err() != nil {
			return
		}
		utils.Error("retention worker sweep failed", map[string]any{"error": err.Error()})
	}
}
