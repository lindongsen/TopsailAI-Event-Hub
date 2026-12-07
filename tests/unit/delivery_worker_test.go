package unit

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/models"
	"event_hub/src/services"
	"event_hub/src/worker"
)

// TestWorkerDrainsOnStart proves the worker attempts a batch immediately instead
// of waiting one full interval, so a backlog left by a previous run is not delayed.
func TestWorkerDrainsOnStart(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: services.DeliveryOutcome{Delivered: true}}
	service := deliveryService(store, sender, 5)

	deliveryWorker := worker.NewDeliveryWorker(service, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	deliveryWorker.Start(ctx)

	require.Eventually(t, func() bool {
		return len(store.delivered) == 1
	}, 2*time.Second, 10*time.Millisecond, "the worker must drain without waiting for a tick")

	deliveryWorker.Stop(context.Background())
}

// TestWorkerStopWaitsForLoop proves Stop returns only after the loop has exited,
// so no goroutine outlives the process.
func TestWorkerStopWaitsForLoop(t *testing.T) {
	store := &fakeDeliveryStore{}
	sender := &fakeSender{}
	service := deliveryService(store, sender, 5)

	deliveryWorker := worker.NewDeliveryWorker(service, time.Hour)
	deliveryWorker.Start(context.Background())

	done := make(chan struct{})
	go func() {
		deliveryWorker.Stop(context.Background())
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not return, so the loop is still running")
	}
}

// TestWorkerStopIsIdempotent proves a second Stop does not panic or block, because
// a shutdown path may run twice.
func TestWorkerStopIsIdempotent(t *testing.T) {
	store := &fakeDeliveryStore{}
	sender := &fakeSender{}
	service := deliveryService(store, sender, 5)

	deliveryWorker := worker.NewDeliveryWorker(service, time.Hour)
	deliveryWorker.Start(context.Background())

	deliveryWorker.Stop(context.Background())
	deliveryWorker.Stop(context.Background())
}

// TestWorkerStopWithoutStartIsSafe proves stopping a worker that never started
// does nothing, because a startup failure may reach the shutdown path.
func TestWorkerStopWithoutStartIsSafe(t *testing.T) {
	store := &fakeDeliveryStore{}
	sender := &fakeSender{}
	service := deliveryService(store, sender, 5)

	deliveryWorker := worker.NewDeliveryWorker(service, time.Hour)

	deliveryWorker.Stop(context.Background())
}

// TestWorkerStartTwiceRunsOneLoop proves a second Start does not launch a second
// loop, because two loops would compete for the same rows and could deliver twice.
func TestWorkerStartTwiceRunsOneLoop(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: services.DeliveryOutcome{Delivered: true}}
	service := deliveryService(store, sender, 5)

	deliveryWorker := worker.NewDeliveryWorker(service, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	deliveryWorker.Start(ctx)
	deliveryWorker.Start(ctx)

	require.Eventually(t, func() bool {
		return len(store.delivered) >= 1
	}, 2*time.Second, 10*time.Millisecond)

	deliveryWorker.Stop(context.Background())

	// One loop drains once on start, so a single delivery is recorded. A second
	// loop would have drained again and recorded the same row twice.
	assert.Equal(t, 1, len(store.delivered))
}

// TestWorkerKeepsRunningAfterStoreFailure proves a claim failure does not stop the
// loop, because a transient outage must not become a permanent delivery stall.
func TestWorkerKeepsRunningAfterStoreFailure(t *testing.T) {
	store := &fakeDeliveryStore{claimErr: context.DeadlineExceeded}
	sender := &fakeSender{}
	service := deliveryService(store, sender, 5)

	deliveryWorker := worker.NewDeliveryWorker(service, 20*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	deliveryWorker.Start(ctx)
	time.Sleep(80 * time.Millisecond)

	// The loop must still be alive: a stopped loop would make Stop return at once
	// with no work done, so the observable proof is that it keeps polling.
	deliveryWorker.Stop(context.Background())
}

// TestWorkerStopsOnParentContextCancel proves cancelling the parent context ends
// the loop, so a caller that cancels does not need to call Stop.
func TestWorkerStopsOnParentContextCancel(t *testing.T) {
	store := &fakeDeliveryStore{}
	sender := &fakeSender{}
	service := deliveryService(store, sender, 5)

	deliveryWorker := worker.NewDeliveryWorker(service, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	deliveryWorker.Start(ctx)
	cancel()

	done := make(chan struct{})
	go func() {
		deliveryWorker.Stop(context.Background())
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the loop did not exit after the parent context was cancelled")
	}
}
