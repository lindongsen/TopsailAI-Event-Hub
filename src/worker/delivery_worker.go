package worker

import (
	"context"
	"sync"
	"time"

	"event_hub/src/services"
	"event_hub/src/utils"
)

// DeliveryWorker drains pending deliveries in the background.
//
// Delivery must not block intake: a submission writes the delivery row and
// returns, while this worker performs the HTTP calls. A slow or unreachable
// destination therefore delays notifications, never the audit record.
type DeliveryWorker struct {
	service      *services.DeliveryService
	pollInterval time.Duration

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

// NewDeliveryWorker builds a worker over the delivery service.
func NewDeliveryWorker(service *services.DeliveryService, pollInterval time.Duration) *DeliveryWorker {
	return &DeliveryWorker{
		service:      service,
		pollInterval: pollInterval,
	}
}

// Start launches the delivery loop.
//
// The loop runs until Stop is called or the parent context is cancelled. Starting
// twice is a no-op so a caller cannot accidentally run two loops that compete for
// the same rows.
func (w *DeliveryWorker) Start(parent context.Context) {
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

	// The loop receives the channel instead of reading the field, because Stop
	// clears the field and a deferred close on a cleared field would panic.
	go w.loop(ctx, done)
	utils.Info("delivery worker started", map[string]any{
		"poll_interval_ms": w.pollInterval.Milliseconds(),
	})
}

// Stop cancels the loop and waits for it to return.
//
// Waiting is what keeps the process from exiting while a goroutine still holds a
// database connection or an in-flight HTTP request. The wait is bounded by the
// caller's shutdown context, so a stuck attempt cannot block shutdown forever.
func (w *DeliveryWorker) Stop(ctx context.Context) {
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
		utils.Info("delivery worker stopped", nil)
	case <-ctx.Done():
		utils.Warn("delivery worker did not stop before the shutdown deadline", map[string]any{
			"error": ctx.Err().Error(),
		})
	}
}

// loop polls for pending deliveries until the context is cancelled.
func (w *DeliveryWorker) loop(ctx context.Context, done chan struct{}) {
	defer close(done)

	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for {
		// Drain immediately on start and after every tick, so a backlog left by a
		// previous run is not delayed by one full interval.
		w.drain(ctx)

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// drain attempts one batch and logs a failure without stopping the loop.
//
// A transient database failure must not kill the worker: the rows stay pending and
// the next tick retries them. Stopping the loop would turn a recoverable outage
// into a permanent delivery stall.
func (w *DeliveryWorker) drain(ctx context.Context) {
	attempted, err := w.service.RunOnce(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		utils.Error("delivery worker run failed", map[string]any{"error": err.Error()})
		return
	}
	if attempted > 0 {
		utils.Debug("delivery worker drained a batch", map[string]any{"attempted": attempted})
	}
}
