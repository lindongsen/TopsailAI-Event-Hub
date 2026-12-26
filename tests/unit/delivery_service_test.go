package unit

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/models"
	"event_hub/src/services"
)

// fakeDeliveryStore is a controllable DeliveryStore that records status changes.
type fakeDeliveryStore struct {
	claimed     []models.Delivery
	claimErr    error
	claimLimit  int
	claimMax    int
	claimNow    int64
	delivered   []string
	retried     []string
	dead        []string
	lastError   string
	result      string
	retryNextAt int64
	markErr     error
	getDelivery *models.Delivery
	getErr      error
	listItems   []models.Delivery
	listTotal   int64
	listErr     error
}

// ClaimPending returns the configured batch and records the bounds it received.
func (f *fakeDeliveryStore) ClaimPending(_ context.Context, limit, maxAttempts int, nowMs int64) ([]models.Delivery, error) {
	f.claimLimit = limit
	f.claimMax = maxAttempts
	f.claimNow = nowMs
	if f.claimErr != nil {
		return nil, f.claimErr
	}
	return f.claimed, nil
}

// MarkDelivered records a successful delivery.
func (f *fakeDeliveryStore) MarkDelivered(_ context.Context, id, result string, _ int64) error {
	if f.markErr != nil {
		return f.markErr
	}
	f.delivered = append(f.delivered, id)
	f.result = result
	return nil
}

// MarkRetry records a retryable failure and the moment it becomes claimable again.
func (f *fakeDeliveryStore) MarkRetry(_ context.Context, id, lastError, result string, _ int64, nextAttemptAtMs int64) error {
	if f.markErr != nil {
		return f.markErr
	}
	f.retried = append(f.retried, id)
	f.lastError = lastError
	f.result = result
	f.retryNextAt = nextAttemptAtMs
	return nil
}

// MarkDead records an abandoned delivery.
func (f *fakeDeliveryStore) MarkDead(_ context.Context, id, lastError, result string, _ int64) error {
	if f.markErr != nil {
		return f.markErr
	}
	f.dead = append(f.dead, id)
	f.lastError = lastError
	f.result = result
	return nil
}

// GetByID returns the configured delivery or error.
func (f *fakeDeliveryStore) GetByID(_ context.Context, _ string) (*models.Delivery, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.getDelivery, nil
}

// List returns the configured page.
func (f *fakeDeliveryStore) List(_ context.Context, _ models.DeliveryFilter) ([]models.Delivery, int64, error) {
	if f.listErr != nil {
		return nil, 0, f.listErr
	}
	return f.listItems, f.listTotal, nil
}

// fakeSender is a controllable DeliverySender.
type fakeSender struct {
	outcome  models.DeliveryOutcome
	calls    int
	lastChan *models.Channel
	lastBody *models.DeliveryPayload
}

// Send records the attempt and returns the configured outcome.
func (f *fakeSender) Send(_ context.Context, channel *models.Channel, payload *models.DeliveryPayload) models.DeliveryOutcome {
	f.calls++
	f.lastChan = channel
	f.lastBody = payload
	return f.outcome
}

// pendingDelivery builds a pending delivery row.
func pendingDelivery(id string, attempts int) models.Delivery {
	return models.Delivery{
		ID:           id,
		EventID:      "evt_1",
		ActionRuleID: "arule_1",
		ChannelID:    "chan_1",
		Status:       models.DeliveryStatusPending,
		Attempts:     attempts,
	}
}

// deliveryEventStore is an EventStore returning one event.
type deliveryEventStore struct {
	event *models.Event
	err   error
}

// Insert is unused by the delivery service.
func (d *deliveryEventStore) Insert(_ context.Context, _ *models.Event) (bool, error) {
	return true, nil
}

// GetByID returns the configured event or error.
func (d *deliveryEventStore) GetByID(_ context.Context, _ string) (*models.Event, error) {
	if d.err != nil {
		return nil, d.err
	}
	return d.event, nil
}

// List is unused by the delivery service.
func (d *deliveryEventStore) List(_ context.Context, _ models.ListFilter) ([]models.Event, int64, error) {
	return nil, 0, nil
}

// Facets is unused by the delivery service.
func (d *deliveryEventStore) Facets(_ context.Context) (*models.EventFacets, error) {
	return &models.EventFacets{Sources: []string{}, Types: []string{}, Labels: []models.Label{}}, nil
}

// deliveryService builds a service over the given fakes.
func deliveryService(store *fakeDeliveryStore, sender *fakeSender, maxAttempts int) *services.DeliveryService {
	return services.NewDeliveryService(
		store,
		&fakeChannelReader{channels: map[string]*models.Channel{"chan_1": enabledChannel("chan_1")}},
		&deliveryEventStore{event: &models.Event{ID: "evt_1", Source: "app-a", Type: "risk.op", IntakePath: "direct"}},
		sender,
		maxAttempts,
		time.Millisecond,
	)
}

// TestRunOnceMarksDeliveredOnSuccess proves a successful attempt records the
// delivered status, which is the only outcome that ends the retry series.
func TestRunOnceMarksDeliveredOnSuccess(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: models.DeliveryOutcome{Delivered: true}}

	attempted, err := deliveryService(store, sender, 5).RunOnce(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 1, attempted)
	assert.Equal(t, []string{"dlv_1"}, store.delivered)
	assert.Empty(t, store.retried)
	assert.Empty(t, store.dead)
}

// TestRunOnceMarksRetryOnRetryableFailure proves a retryable failure leaves the
// row pending, so the next run tries again.
func TestRunOnceMarksRetryOnRetryableFailure(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: models.DeliveryOutcome{Retryable: true, Reason: "status 500"}}

	attempted, err := deliveryService(store, sender, 5).RunOnce(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 1, attempted)
	assert.Equal(t, []string{"dlv_1"}, store.retried)
	assert.Empty(t, store.dead)
	assert.Contains(t, store.lastError, "500")
}

// TestRunOnceSchedulesRetryInTheFuture proves a retryable failure records a future
// next attempt instead of leaving the row immediately claimable.
//
// Without a future timestamp the claim query would pick the row up on the very next
// poll tick, so the whole attempt budget would burn out in seconds and a brief
// destination outage would become a permanently lost action.
func TestRunOnceSchedulesRetryInTheFuture(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: models.DeliveryOutcome{Retryable: true, Reason: "status 500"}}

	_, err := deliveryService(store, sender, 5).RunOnce(context.Background())

	require.NoError(t, err)
	require.Equal(t, []string{"dlv_1"}, store.retried)
	assert.Greater(t, store.retryNextAt, store.claimNow,
		"a retried delivery must not be claimable before its backoff elapses")
}

// TestRunOnceGrowsRetryDelayWithAttempts proves the scheduled wait grows with the
// attempt count, so a destination that stays down is not hammered at a fixed rate.
func TestRunOnceGrowsRetryDelayWithAttempts(t *testing.T) {
	first := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	_, err := deliveryService(first, &fakeSender{outcome: models.DeliveryOutcome{Retryable: true, Reason: "status 500"}}, 5).
		RunOnce(context.Background())
	require.NoError(t, err)

	third := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 3)}}
	_, err = deliveryService(third, &fakeSender{outcome: models.DeliveryOutcome{Retryable: true, Reason: "status 500"}}, 5).
		RunOnce(context.Background())
	require.NoError(t, err)

	firstWait := first.retryNextAt - first.claimNow
	thirdWait := third.retryNextAt - third.claimNow
	assert.Greater(t, thirdWait, firstWait,
		"the third attempt must wait longer than the first")
}

// TestRunOnceMarksDeadOnPermanentFailure proves a permanent failure is abandoned
// immediately instead of burning the remaining budget, because retrying a rejected
// payload only delays the moment an operator learns the action was lost.
func TestRunOnceMarksDeadOnPermanentFailure(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: models.DeliveryOutcome{Retryable: false, Reason: "status 400"}}

	attempted, err := deliveryService(store, sender, 5).RunOnce(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 1, attempted)
	assert.Equal(t, []string{"dlv_1"}, store.dead)
	assert.Empty(t, store.retried)
}

// TestRunOnceMarksDeadWhenBudgetExhausted proves a retryable failure on the last
// allowed attempt is abandoned, so a permanently broken destination cannot stay in
// the backlog forever.
func TestRunOnceMarksDeadWhenBudgetExhausted(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 5)}}
	sender := &fakeSender{outcome: models.DeliveryOutcome{Retryable: true, Reason: "status 503"}}

	attempted, err := deliveryService(store, sender, 5).RunOnce(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 1, attempted)
	assert.Equal(t, []string{"dlv_1"}, store.dead)
	assert.Empty(t, store.retried)
}

// TestRunOnceMarksDeadWhenEventIsMissing proves a delivery whose event no longer
// exists is abandoned, because no number of attempts can send a record that is
// gone.
func TestRunOnceMarksDeadWhenEventIsMissing(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: models.DeliveryOutcome{Delivered: true}}
	service := services.NewDeliveryService(
		store,
		&fakeChannelReader{channels: map[string]*models.Channel{"chan_1": enabledChannel("chan_1")}},
		&deliveryEventStore{err: errors.New("event not found")},
		sender,
		5,
		time.Millisecond,
	)

	attempted, err := service.RunOnce(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 1, attempted)
	assert.Equal(t, []string{"dlv_1"}, store.dead)
	assert.Equal(t, 0, sender.calls, "no attempt must be made without an event")
}

// TestRunOnceMarksDeadWhenChannelIsMissing proves a delivery whose channel no
// longer exists is abandoned for the same reason.
func TestRunOnceMarksDeadWhenChannelIsMissing(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: models.DeliveryOutcome{Delivered: true}}
	service := services.NewDeliveryService(
		store,
		&fakeChannelReader{channels: map[string]*models.Channel{}},
		&deliveryEventStore{event: &models.Event{ID: "evt_1"}},
		sender,
		5,
		time.Millisecond,
	)

	attempted, err := service.RunOnce(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 1, attempted)
	assert.Equal(t, []string{"dlv_1"}, store.dead)
	assert.Equal(t, 0, sender.calls)
}

// TestRunOnceReturnsClaimFailure proves a claim failure is reported so the worker
// can log it, because a silent claim failure would look like an empty backlog.
func TestRunOnceReturnsClaimFailure(t *testing.T) {
	store := &fakeDeliveryStore{claimErr: errors.New("database down")}
	sender := &fakeSender{}

	attempted, err := deliveryService(store, sender, 5).RunOnce(context.Background())

	require.Error(t, err)
	assert.Equal(t, 0, attempted)
	assert.Contains(t, err.Error(), "database down")
}

// TestRunOncePassesAttemptBudgetToClaim proves the configured budget reaches the
// store, because the claim query is what enforces it.
func TestRunOncePassesAttemptBudgetToClaim(t *testing.T) {
	store := &fakeDeliveryStore{}
	sender := &fakeSender{}

	_, err := deliveryService(store, sender, 7).RunOnce(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 7, store.claimMax)
	assert.Greater(t, store.claimLimit, 0)
}

// TestRunOnceStopsOnCancelledContext proves a shutdown mid-batch leaves the
// remaining rows untouched, so they stay pending for the next run.
func TestRunOnceStopsOnCancelledContext(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{
		pendingDelivery("dlv_1", 1),
		pendingDelivery("dlv_2", 1),
	}}
	sender := &fakeSender{outcome: models.DeliveryOutcome{Delivered: true}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	attempted, err := deliveryService(store, sender, 5).RunOnce(ctx)

	require.NoError(t, err)
	assert.Equal(t, 0, attempted)
	assert.Empty(t, store.delivered)
}

// TestRunOnceBuildsPayloadWithOriginFields proves the payload carries the origin
// fields of the event, so a receiver can correlate the notification.
func TestRunOnceBuildsPayloadWithOriginFields(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: models.DeliveryOutcome{Delivered: true}}

	_, err := deliveryService(store, sender, 5).RunOnce(context.Background())

	require.NoError(t, err)
	require.NotNil(t, sender.lastBody)
	assert.Equal(t, "app-a", sender.lastBody.Source)
	assert.Equal(t, "risk.op", sender.lastBody.Type)
	assert.Equal(t, "direct", sender.lastBody.IntakePath)
	assert.Equal(t, "dlv_1", sender.lastBody.DeliveryID)
}

// TestBackoffGrowsAndIsCapped proves the wait grows with the attempt count and
// stops growing, so a destination that is down is not hammered and a long backoff
// cannot stall the worker indefinitely.
func TestBackoffGrowsAndIsCapped(t *testing.T) {
	service := services.NewDeliveryService(&fakeDeliveryStore{}, nil, nil, &fakeSender{}, 10, time.Second)

	assert.Equal(t, time.Second, service.Backoff(1))
	assert.Equal(t, 2*time.Second, service.Backoff(2))
	assert.Equal(t, 4*time.Second, service.Backoff(3))
	assert.Equal(t, 30*time.Second, service.Backoff(20))
}

// TestGetReturnsStoreResult proves the query path delegates to the store.
func TestGetReturnsStoreResult(t *testing.T) {
	store := &fakeDeliveryStore{getDelivery: &models.Delivery{ID: "dlv_1"}}
	service := services.NewDeliveryService(store, nil, nil, &fakeSender{}, 5, time.Millisecond)

	delivery, err := service.Get(context.Background(), "dlv_1")

	require.NoError(t, err)
	require.NotNil(t, delivery)
	assert.Equal(t, "dlv_1", delivery.ID)
}

// TestListReturnsStoreResult proves the listing path delegates to the store.
func TestListReturnsStoreResult(t *testing.T) {
	store := &fakeDeliveryStore{listItems: []models.Delivery{{ID: "dlv_1"}}, listTotal: 1}
	service := services.NewDeliveryService(store, nil, nil, &fakeSender{}, 5, time.Millisecond)

	items, total, err := service.List(context.Background(), models.DeliveryFilter{})

	require.NoError(t, err)
	assert.Len(t, items, 1)
	assert.Equal(t, int64(1), total)
}

// TestRunOncePassesTheResultOnSuccess proves the result an adaptor reported is
// handed to the store, because the outcome is only recorded if the service
// forwards it.
func TestRunOncePassesTheResultOnSuccess(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: models.DeliveryOutcome{Delivered: true, Result: "ticket-4711"}}

	_, err := deliveryService(store, sender, 5).RunOnce(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []string{"dlv_1"}, store.delivered)
	assert.Equal(t, "ticket-4711", store.result)
}

// TestRunOncePassesTheResultOnFailure proves the result is handed to the store on
// a failed attempt too, because what the action produced before failing is the
// evidence an operator needs.
func TestRunOncePassesTheResultOnFailure(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: models.DeliveryOutcome{
		Retryable: false, Reason: "exit status 4", Result: "partial work",
	}}

	_, err := deliveryService(store, sender, 5).RunOnce(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []string{"dlv_1"}, store.dead)
	assert.Equal(t, "partial work", store.result)
}
