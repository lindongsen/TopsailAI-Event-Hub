package unit

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/models"
	"event_hub/src/services"
)

// fakeRecorder is a MetricsRecorder that remembers what it was asked to count.
//
// It exists so the wiring can be verified without a registry: the question these
// tests answer is whether the service calls the recorder at the right moment,
// not whether the registry can add one to a number.
type fakeRecorder struct {
	eventsReceived []string
	deliveries     []string
	attempts       int
	eventErr       error
	deliveryErr    error
}

// IncEventsReceived records the intake path and reports the configured error.
func (f *fakeRecorder) IncEventsReceived(intakePath string) error {
	if f.eventErr != nil {
		return f.eventErr
	}
	f.eventsReceived = append(f.eventsReceived, intakePath)
	return nil
}

// IncDeliveries records the terminal status and reports the configured error.
func (f *fakeRecorder) IncDeliveries(status string) error {
	if f.deliveryErr != nil {
		return f.deliveryErr
	}
	f.deliveries = append(f.deliveries, status)
	return nil
}

// IncDeliveryAttempts records one HTTP attempt.
func (f *fakeRecorder) IncDeliveryAttempts() {
	f.attempts++
}

// TestEventSubmitCountsStoredEvent proves a stored direct submission is counted
// once on the direct intake path.
func TestEventSubmitCountsStoredEvent(t *testing.T) {
	store := &fakeStore{}
	recorder := &fakeRecorder{}
	service := services.NewEventService(store, nil, nil, true).WithMetrics(recorder)

	_, err := service.Submit(context.Background(), []byte(validEventJSON))
	require.NoError(t, err)

	assert.Equal(t, []string{models.IntakePathDirect}, recorder.eventsReceived)
}

// TestEventSubmitDoesNotCountDuplicate proves a duplicate submission stores no
// row and is therefore not counted.
//
// Counting the request instead of the row would make the metric disagree with
// the table, and the table is the audit record an operator reconciles against.
func TestEventSubmitDoesNotCountDuplicate(t *testing.T) {
	store := &fakeStore{}
	recorder := &fakeRecorder{}
	service := services.NewEventService(store, nil, nil, true).WithMetrics(recorder)

	first, err := service.Submit(context.Background(), []byte(validEventJSON))
	require.NoError(t, err)
	require.True(t, first.Created)

	second, err := service.Submit(context.Background(), []byte(validEventJSON))
	require.NoError(t, err)
	require.False(t, second.Created)

	assert.Equal(t, []string{models.IntakePathDirect}, recorder.eventsReceived,
		"a duplicate stores nothing, so it must not be counted")
}

// TestSignalSubmitCountsPromotedEvent proves a promoted signal is counted on the
// signal intake path, so the two entry points stay distinguishable.
func TestSignalSubmitCountsPromotedEvent(t *testing.T) {
	rules := &fakeRuleStore{enabledList: []models.SignalRule{matchingRule("rule_a", 10)}}
	store := &fakeStore{}
	recorder := &fakeRecorder{}
	service := services.NewSignalService(rules, store, nil, nil, true).WithMetrics(recorder)

	result, err := service.Submit(context.Background(), []byte(validSignalJSON))
	require.NoError(t, err)
	require.True(t, result.Created)

	assert.Equal(t, []string{models.IntakePathSignal}, recorder.eventsReceived)
}

// TestSignalSubmitDoesNotCountUnmatchedSignal proves a signal that matches no
// rule produces no event and is therefore not counted.
func TestSignalSubmitDoesNotCountUnmatchedSignal(t *testing.T) {
	rules := &fakeRuleStore{}
	store := &fakeStore{}
	recorder := &fakeRecorder{}
	service := services.NewSignalService(rules, store, nil, nil, true).WithMetrics(recorder)

	result, err := service.Submit(context.Background(), []byte(validSignalJSON))
	require.NoError(t, err)
	require.False(t, result.Matched)

	assert.Empty(t, recorder.eventsReceived)
}

// TestRunOnceCountsAttemptAndDelivered proves a successful attempt counts one
// attempt and one delivered outcome.
func TestRunOnceCountsAttemptAndDelivered(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: services.DeliveryOutcome{Delivered: true}}
	recorder := &fakeRecorder{}

	_, err := deliveryService(store, sender, 5).WithMetrics(recorder).RunOnce(context.Background())
	require.NoError(t, err)

	assert.Equal(t, 1, recorder.attempts)
	assert.Equal(t, []string{models.DeliveryStatusDelivered}, recorder.deliveries)
}

// TestRunOnceCountsAttemptWithoutTerminalStatus proves a retryable failure counts
// the attempt but no terminal status, because the delivery is still pending.
func TestRunOnceCountsAttemptWithoutTerminalStatus(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: services.DeliveryOutcome{Retryable: true, Reason: "status 500"}}
	recorder := &fakeRecorder{}

	_, err := deliveryService(store, sender, 5).WithMetrics(recorder).RunOnce(context.Background())
	require.NoError(t, err)

	assert.Equal(t, 1, recorder.attempts)
	assert.Empty(t, recorder.deliveries,
		"a pending delivery has no terminal status to count")
}

// TestRunOnceCountsDeadDelivery proves an abandoned delivery counts one attempt
// and one dead outcome.
func TestRunOnceCountsDeadDelivery(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: services.DeliveryOutcome{Retryable: false, Reason: "status 400"}}
	recorder := &fakeRecorder{}

	_, err := deliveryService(store, sender, 5).WithMetrics(recorder).RunOnce(context.Background())
	require.NoError(t, err)

	assert.Equal(t, 1, recorder.attempts)
	assert.Equal(t, []string{models.DeliveryStatusDead}, recorder.deliveries)
}

// TestRunOnceDoesNotCountAttemptWhenEventIsMissing proves a delivery that never
// reaches a destination is not counted as an attempt.
//
// Counting it would overstate how hard the service tried, and an operator reading
// the attempt rate would chase a destination that was never contacted.
func TestRunOnceDoesNotCountAttemptWhenEventIsMissing(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: services.DeliveryOutcome{Delivered: true}}
	recorder := &fakeRecorder{}

	service := services.NewDeliveryService(
		store,
		&fakeChannelReader{channels: map[string]*models.Channel{"chan_1": enabledChannel("chan_1")}},
		&deliveryEventStore{err: errors.New("event not found")},
		sender,
		5,
		0,
	).WithMetrics(recorder)

	_, err := service.RunOnce(context.Background())
	require.NoError(t, err)

	assert.Equal(t, 0, recorder.attempts)
	assert.Equal(t, 0, sender.calls)
	assert.Equal(t, []string{models.DeliveryStatusDead}, recorder.deliveries)
}

// TestRecorderErrorDoesNotFailSubmission proves a rejected count never turns a
// committed audit record into a reported failure.
//
// The event is already stored, so failing the submission would tell the producer
// their record was lost when it was not.
func TestRecorderErrorDoesNotFailSubmission(t *testing.T) {
	store := &fakeStore{}
	recorder := &fakeRecorder{eventErr: errors.New("unknown intake path")}
	service := services.NewEventService(store, nil, nil, true).WithMetrics(recorder)

	result, err := service.Submit(context.Background(), []byte(validEventJSON))

	require.NoError(t, err)
	assert.True(t, result.Created)
	require.Len(t, store.inserted, 1)
}

// TestRecorderErrorDoesNotFailDelivery proves a rejected terminal count never
// turns a recorded delivery status into a reported failure.
func TestRecorderErrorDoesNotFailDelivery(t *testing.T) {
	store := &fakeDeliveryStore{claimed: []models.Delivery{pendingDelivery("dlv_1", 1)}}
	sender := &fakeSender{outcome: services.DeliveryOutcome{Delivered: true}}
	recorder := &fakeRecorder{deliveryErr: errors.New("unknown status")}

	attempted, err := deliveryService(store, sender, 5).WithMetrics(recorder).RunOnce(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 1, attempted)
	assert.Equal(t, []string{"dlv_1"}, store.delivered)
}

// TestServiceWithoutRecorderCountsNothing proves the recorder is genuinely
// optional: a service built without one keeps working.
func TestServiceWithoutRecorderCountsNothing(t *testing.T) {
	store := &fakeStore{}
	service := services.NewEventService(store, nil, nil, true)

	result, err := service.Submit(context.Background(), []byte(validEventJSON))

	require.NoError(t, err)
	assert.True(t, result.Created)
}
