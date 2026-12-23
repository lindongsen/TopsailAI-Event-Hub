package unit

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/metrics"
	"event_hub/src/models"
	"event_hub/src/repositories"
	"event_hub/src/services"
	"event_hub/src/worker"
)

// agedEvent builds a stored event whose create_at_ms is the given age in hours
// before now, so a retention cutoff can be exercised without waiting.
func agedEvent(id string, ageHours int) *models.Event {
	created := time.Now().UTC().Add(-time.Duration(ageHours) * time.Hour).UnixMilli()
	return &models.Event{
		ID:           id,
		CloudEventID: "cloud-" + id,
		Source:       "app-retention-test",
		Type:         "risk.delete",
		IntakePath:   models.IntakePathDirect,
		Data:         `{"action":"delete"}`,
		CreateAtMs:   created,
		UpdateAtMs:   created,
	}
}

// insertAgedEvent stores an event with one label and returns its identifier.
func insertAgedEvent(t *testing.T, repo *repositories.EventRepository, id string, ageHours int, deliveries ...models.Delivery) {
	t.Helper()
	event := agedEvent(id, ageHours)
	event.Labels = []models.Label{{Key: "risk", Value: "high"}}
	event.Deliveries = deliveries
	_, err := repo.Insert(context.Background(), event)
	require.NoError(t, err)
}

// countRows returns the row count of a table filtered by an event identifier.
func countRows(t *testing.T, conn *sql.DB, query string, args ...any) int {
	t.Helper()
	var count int
	require.NoError(t, conn.QueryRowContext(context.Background(), query, args...).Scan(&count))
	return count
}

// TestDeleteOlderThanRemovesExpiredEventWithLabelsAndDeliveries proves the sweep
// removes the event together with its dependent rows, so no orphan label or
// delivery survives the delete.
func TestDeleteOlderThanRemovesExpiredEventWithLabelsAndDeliveries(t *testing.T) {
	repo, conn := newEventRepository(t)
	id := uniqueEventID(t)
	insertAgedEvent(t, repo, id, 48, models.Delivery{
		ID:           "dlv_" + id,
		ActionRuleID: "arule_test",
		ChannelID:    "chan_test",
		Status:       models.DeliveryStatusDelivered,
		CreateAtMs:   time.Now().UTC().UnixMilli(),
		UpdateAtMs:   time.Now().UTC().UnixMilli(),
	})

	cutoff := time.Now().UTC().Add(-24 * time.Hour).UnixMilli()
	removed, err := repo.DeleteOlderThan(context.Background(), cutoff, 100)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, removed, 1)

	assert.Equal(t, 0, countRows(t, conn, "SELECT count(*) FROM events WHERE id = $1", id))
	assert.Equal(t, 0, countRows(t, conn, "SELECT count(*) FROM event_labels WHERE event_id = $1", id))
	assert.Equal(t, 0, countRows(t, conn, "SELECT count(*) FROM deliveries WHERE event_id = $1", id))
}

// TestDeleteOlderThanKeepsRecentEvent proves the cutoff is respected: an event
// newer than the window is never removed.
func TestDeleteOlderThanKeepsRecentEvent(t *testing.T) {
	repo, conn := newEventRepository(t)
	id := uniqueEventID(t)
	insertAgedEvent(t, repo, id, 1)
	removeEvents(t, conn, id)

	cutoff := time.Now().UTC().Add(-24 * time.Hour).UnixMilli()
	_, err := repo.DeleteOlderThan(context.Background(), cutoff, 100)
	require.NoError(t, err)

	assert.Equal(t, 1, countRows(t, conn, "SELECT count(*) FROM events WHERE id = $1", id))
}

// TestDeleteOlderThanSkipsEventWithPendingDelivery proves an event whose action
// has not been attempted yet is kept, so retention never discards a planned
// notification.
func TestDeleteOlderThanSkipsEventWithPendingDelivery(t *testing.T) {
	repo, conn := newEventRepository(t)
	id := uniqueEventID(t)
	insertAgedEvent(t, repo, id, 48, models.Delivery{
		ID:           "dlv_" + id,
		ActionRuleID: "arule_test",
		ChannelID:    "chan_test",
		Status:       models.DeliveryStatusPending,
		CreateAtMs:   time.Now().UTC().UnixMilli(),
		UpdateAtMs:   time.Now().UTC().UnixMilli(),
	})
	removeEvents(t, conn, id)

	cutoff := time.Now().UTC().Add(-24 * time.Hour).UnixMilli()
	_, err := repo.DeleteOlderThan(context.Background(), cutoff, 100)
	require.NoError(t, err)

	assert.Equal(t, 1, countRows(t, conn, "SELECT count(*) FROM events WHERE id = $1", id))
	assert.Equal(t, 1, countRows(t, conn, "SELECT count(*) FROM deliveries WHERE event_id = $1", id))
}

// TestDeleteOlderThanRespectsBatchSize proves one call removes at most batchSize
// events, so a large backlog is drained in bounded steps.
func TestDeleteOlderThanRespectsBatchSize(t *testing.T) {
	repo, conn := newEventRepository(t)
	ids := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		id := uniqueEventID(t)
		ids = append(ids, id)
		insertAgedEvent(t, repo, id, 48)
	}
	removeEvents(t, conn, ids...)

	cutoff := time.Now().UTC().Add(-24 * time.Hour).UnixMilli()
	removed, err := repo.DeleteOlderThan(context.Background(), cutoff, 1)
	require.NoError(t, err)
	assert.Equal(t, 1, removed)
}

// TestDeleteOlderThanRejectsNilConnection proves a repository without a pool
// reports the problem instead of panicking.
func TestDeleteOlderThanRejectsNilConnection(t *testing.T) {
	repo := repositories.NewEventRepository(nil)

	_, err := repo.DeleteOlderThan(context.Background(), 0, 10)
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))
}

// fakeRetentionStore records the cutoffs it was asked to delete and returns a
// scripted sequence of batch sizes.
type fakeRetentionStore struct {
	batches []int
	cutoffs []int64
	err     error
}

// DeleteOlderThan records the call and returns the next scripted batch size.
func (f *fakeRetentionStore) DeleteOlderThan(_ context.Context, cutoffMs int64, _ int) (int, error) {
	f.cutoffs = append(f.cutoffs, cutoffMs)
	if f.err != nil {
		return 0, f.err
	}
	if len(f.batches) == 0 {
		return 0, nil
	}
	next := f.batches[0]
	f.batches = f.batches[1:]
	return next, nil
}

// fakeRetentionRecorder records the removed-event counts it was given.
type fakeRetentionRecorder struct {
	counts []int64
}

// IncEventsDeleted records one removed-event count.
func (f *fakeRetentionRecorder) IncEventsDeleted(count int64) {
	f.counts = append(f.counts, count)
}

// TestRetentionSweepLoopsUntilAShortBatch proves the sweep drains a backlog in
// batches and stops when a batch is smaller than the configured size.
func TestRetentionSweepLoopsUntilAShortBatch(t *testing.T) {
	store := &fakeRetentionStore{batches: []int{2, 2, 1}}
	recorder := &fakeRetentionRecorder{}
	service := services.NewRetentionService(store, 24*time.Hour, 2).WithRecorder(recorder)

	removed, err := service.Sweep(context.Background())
	require.NoError(t, err)

	assert.Equal(t, 5, removed)
	assert.Len(t, store.cutoffs, 3)
	assert.Equal(t, []int64{5}, recorder.counts)
}

// TestRetentionSweepReportsRepositoryFailure proves a delete failure is returned
// rather than swallowed, so the worker can log it and retry on the next tick.
func TestRetentionSweepReportsRepositoryFailure(t *testing.T) {
	store := &fakeRetentionStore{err: errors.New("database is locked")}
	service := services.NewRetentionService(store, 24*time.Hour, 10)

	_, err := service.Sweep(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "database is locked")
}

// TestRetentionSweepRejectsNonPositiveWindow proves a zero or negative window is
// refused instead of deleting everything.
func TestRetentionSweepRejectsNonPositiveWindow(t *testing.T) {
	store := &fakeRetentionStore{}
	service := services.NewRetentionService(store, 0, 10)

	_, err := service.Sweep(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "retention window must be positive")
	assert.Empty(t, store.cutoffs)
}

// TestRetentionSweepWithoutStoreDoesNothing proves a service built without a
// store keeps working instead of panicking.
func TestRetentionSweepWithoutStoreDoesNothing(t *testing.T) {
	service := services.NewRetentionService(nil, 24*time.Hour, 10)

	removed, err := service.Sweep(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 0, removed)
}

// TestRetentionWorkerSweepsOnStart proves the worker sweeps immediately instead
// of waiting one full interval, so a backlog left by a previous run is not
// delayed.
func TestRetentionWorkerSweepsOnStart(t *testing.T) {
	store := &fakeRetentionStore{batches: []int{1}}
	service := services.NewRetentionService(store, 24*time.Hour, 10)

	retentionWorker := worker.NewRetentionWorker(service, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	retentionWorker.Start(ctx)

	require.Eventually(t, func() bool {
		return len(store.cutoffs) >= 1
	}, 2*time.Second, 10*time.Millisecond, "the worker must sweep without waiting for a tick")

	retentionWorker.Stop(context.Background())
}

// TestRetentionWorkerStopWaitsForLoop proves Stop returns only after the loop
// has exited, so no goroutine outlives the process.
func TestRetentionWorkerStopWaitsForLoop(t *testing.T) {
	store := &fakeRetentionStore{}
	service := services.NewRetentionService(store, 24*time.Hour, 10)

	retentionWorker := worker.NewRetentionWorker(service, time.Hour)
	retentionWorker.Start(context.Background())

	done := make(chan struct{})
	go func() {
		retentionWorker.Stop(context.Background())
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not return, so the loop is still running")
	}
}

// TestRetentionWorkerStopIsIdempotent proves a second Stop does not panic or
// block, because a shutdown path may run twice.
func TestRetentionWorkerStopIsIdempotent(t *testing.T) {
	store := &fakeRetentionStore{}
	service := services.NewRetentionService(store, 24*time.Hour, 10)

	retentionWorker := worker.NewRetentionWorker(service, time.Hour)
	retentionWorker.Start(context.Background())
	retentionWorker.Stop(context.Background())
	retentionWorker.Stop(context.Background())
}

// TestIncEventsDeletedRendersCounter proves the removed-event count reaches the
// scrape, so an operator can see retention working.
func TestIncEventsDeletedRendersCounter(t *testing.T) {
	registry := metrics.NewRegistry()
	registry.IncEventsDeleted(3)
	registry.IncEventsDeleted(2)

	output := registry.Render()
	assert.Contains(t, output, metrics.NameEventsDeleted+" 5")
	assert.Contains(t, output, "# HELP "+metrics.NameEventsDeleted+" ")
	assert.Contains(t, output, "# TYPE "+metrics.NameEventsDeleted+" counter")
}

// TestIncEventsDeletedIgnoresNonPositiveCount proves a zero or negative count
// cannot move the counter backwards.
func TestIncEventsDeletedIgnoresNonPositiveCount(t *testing.T) {
	registry := metrics.NewRegistry()
	registry.IncEventsDeleted(0)
	registry.IncEventsDeleted(-4)

	assert.True(t, strings.Contains(registry.Render(), metrics.NameEventsDeleted+" 0"))
}

// TestNilRegistryIncEventsDeletedIsSafe proves a service built without metrics
// keeps working.
func TestNilRegistryIncEventsDeletedIsSafe(t *testing.T) {
	var registry *metrics.Registry
	registry.IncEventsDeleted(5)
	assert.Equal(t, "", registry.Render())
}
