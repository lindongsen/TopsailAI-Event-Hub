package unit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/db"
	"event_hub/src/models"
	"event_hub/src/repositories"
)

// deliveryIDSequence makes every generated identifier unique within a process, so
// a leftover row from an interrupted run can never collide with a new one.
var deliveryIDSequence atomic.Int64

// newDeliveryRepository opens a repository over the test database and returns the
// raw pool so a test can create the parent event row and clean up afterwards.
//
// The pool is closed through t.Cleanup rather than a returned function: cleanup
// callbacks run last-in-first-out, so a row deletion registered after this call
// runs before the pool closes. Closing the pool with defer would run first and
// leave the rows behind.
func newDeliveryRepository(t *testing.T) (*repositories.DeliveryRepository, *sql.DB) {
	t.Helper()
	dialect, dsn := requireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := db.Open(ctx, dialect, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })

	return repositories.NewDeliveryRepository(conn.Conn(), dialect), conn.Conn()
}

// uniqueDeliveryID returns an identifier that cannot collide with another test or
// another run of the same test.
func uniqueDeliveryID(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("dlv_test_%s_%d_%d", t.Name(), time.Now().UnixNano(), deliveryIDSequence.Add(1))
}

// sampleDelivery builds a pending delivery row for the given event.
func sampleDelivery(id, eventID string) *models.Delivery {
	now := time.Now().UTC().UnixMilli()
	return &models.Delivery{
		ID:           id,
		EventID:      eventID,
		ActionRuleID: "arule_test_rule",
		ChannelID:    "chan_test_destination",
		Status:       models.DeliveryStatusPending,
		Attempts:     0,
		LastError:    "",
		CreateAtMs:   now,
		UpdateAtMs:   now,
	}
}

// seedEventWithDeliveries stores one event and returns its identifier.
//
// A delivery row references an event through a foreign key, so every delivery
// test needs a real parent row. The event is removed by the caller's cleanup, and
// its delivery rows disappear with it through ON DELETE CASCADE.
func seedEventWithDeliveries(t *testing.T, conn *sql.DB, deliveries ...*models.Delivery) string {
	t.Helper()

	eventID := uniqueEventID(t)
	event := sampleEvent(eventID)
	for _, delivery := range deliveries {
		event.Deliveries = append(event.Deliveries, *delivery)
	}

	repo := repositories.NewEventRepository(conn)
	created, err := repo.Insert(context.Background(), event)
	require.NoError(t, err)
	require.True(t, created)

	removeEvents(t, conn, eventID)
	return eventID
}

// TestDeliveryRepositoryRejectsNilConnection proves a repository built without a
// pool reports the problem instead of panicking.
func TestDeliveryRepositoryRejectsNilConnection(t *testing.T) {
	repo := repositories.NewDeliveryRepository(nil, db.DialectPostgres)

	_, err := repo.ClaimPending(context.Background(), 10, 5, time.Now().UTC().UnixMilli())
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))

	_, err = repo.GetByID(context.Background(), "dlv_nil")
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))

	_, _, err = repo.List(context.Background(), models.DeliveryFilter{Limit: 10})
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))
}

// TestDeliveryRepositoryInsertTxRequiresTransaction proves a delivery cannot be
// written outside a transaction.
//
// The delivery intent must commit with the event that produced it. Allowing a
// standalone insert would reopen the window where a stored event has no delivery
// row, which is a silently lost action.
func TestDeliveryRepositoryInsertTxRequiresTransaction(t *testing.T) {
	err := repositories.InsertTx(context.Background(), nil, sampleDelivery("dlv_no_tx", "evt_no_tx"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no transaction")
}

// TestDeliveryRepositoryInsertedWithEventIsClaimable proves a delivery written in
// the event transaction is visible to the worker.
func TestDeliveryRepositoryInsertedWithEventIsClaimable(t *testing.T) {
	repo, conn := newDeliveryRepository(t)
	deliveryID := uniqueDeliveryID(t)

	eventID := seedEventWithDeliveries(t, conn, sampleDelivery(deliveryID, ""))

	claimed, err := repo.ClaimPending(context.Background(), 100, 5, time.Now().UTC().UnixMilli())
	require.NoError(t, err)

	var found *models.Delivery
	for index := range claimed {
		if claimed[index].ID == deliveryID {
			found = &claimed[index]
		}
	}
	require.NotNil(t, found, "the delivery written with the event must be claimable")
	assert.Equal(t, eventID, found.EventID)
	assert.Equal(t, models.DeliveryStatusPending, found.Status)
	assert.Equal(t, 1, found.Attempts, "claiming must consume one attempt")
}

// TestDeliveryRepositoryClaimIncrementsAttempts proves the attempt counter is
// incremented at claim time, not after the HTTP call.
//
// A worker that crashes mid-call therefore leaves a row that is still pending and
// already counted, so the attempt budget still bounds the total number of tries.
func TestDeliveryRepositoryClaimIncrementsAttempts(t *testing.T) {
	repo, conn := newDeliveryRepository(t)
	deliveryID := uniqueDeliveryID(t)

	seedEventWithDeliveries(t, conn, sampleDelivery(deliveryID, ""))

	for expected := 1; expected <= 2; expected++ {
		claimed, err := repo.ClaimPending(context.Background(), 100, 5, time.Now().UTC().UnixMilli())
		require.NoError(t, err)

		var attempts int
		for index := range claimed {
			if claimed[index].ID == deliveryID {
				attempts = claimed[index].Attempts
			}
		}
		assert.Equal(t, expected, attempts, "each claim must consume exactly one attempt")
	}
}

// TestDeliveryRepositoryClaimRespectsAttemptBudget proves a row that reached the
// budget is no longer claimed.
func TestDeliveryRepositoryClaimRespectsAttemptBudget(t *testing.T) {
	repo, conn := newDeliveryRepository(t)
	deliveryID := uniqueDeliveryID(t)

	seedEventWithDeliveries(t, conn, sampleDelivery(deliveryID, ""))

	claimed, err := repo.ClaimPending(context.Background(), 100, 1, time.Now().UTC().UnixMilli())
	require.NoError(t, err)
	found := false
	for index := range claimed {
		if claimed[index].ID == deliveryID {
			found = true
		}
	}
	require.True(t, found)

	again, err := repo.ClaimPending(context.Background(), 100, 1, time.Now().UTC().UnixMilli())
	require.NoError(t, err)
	for index := range again {
		assert.NotEqual(t, deliveryID, again[index].ID,
			"a delivery at its attempt budget must not be claimed again")
	}
}

// TestDeliveryRepositoryClaimSkipsNonPending proves a delivered row is not
// claimed again.
func TestDeliveryRepositoryClaimSkipsNonPending(t *testing.T) {
	repo, conn := newDeliveryRepository(t)
	deliveryID := uniqueDeliveryID(t)

	seedEventWithDeliveries(t, conn, sampleDelivery(deliveryID, ""))

	claimed, err := repo.ClaimPending(context.Background(), 100, 5, time.Now().UTC().UnixMilli())
	require.NoError(t, err)
	require.NotEmpty(t, claimed)

	require.NoError(t, repo.MarkDelivered(context.Background(), deliveryID, "", time.Now().UTC().UnixMilli()))

	again, err := repo.ClaimPending(context.Background(), 100, 5, time.Now().UTC().UnixMilli())
	require.NoError(t, err)
	for index := range again {
		assert.NotEqual(t, deliveryID, again[index].ID,
			"a delivered row must not be claimed again")
	}
}

// TestDeliveryRepositoryClaimZeroLimitReturnsNothing proves a zero limit claims
// nothing instead of falling through to an unbounded query.
func TestDeliveryRepositoryClaimZeroLimitReturnsNothing(t *testing.T) {
	repo, _ := newDeliveryRepository(t)

	claimed, err := repo.ClaimPending(context.Background(), 0, 5, time.Now().UTC().UnixMilli())
	require.NoError(t, err)
	assert.Empty(t, claimed)
}

// TestDeliveryRepositoryMarkDelivered proves a successful attempt is recorded.
func TestDeliveryRepositoryMarkDelivered(t *testing.T) {
	repo, conn := newDeliveryRepository(t)
	deliveryID := uniqueDeliveryID(t)

	seedEventWithDeliveries(t, conn, sampleDelivery(deliveryID, ""))
	_, err := repo.ClaimPending(context.Background(), 100, 5, time.Now().UTC().UnixMilli())
	require.NoError(t, err)

	require.NoError(t, repo.MarkDelivered(context.Background(), deliveryID, "", time.Now().UTC().UnixMilli()))

	found, err := repo.GetByID(context.Background(), deliveryID)
	require.NoError(t, err)
	assert.Equal(t, models.DeliveryStatusDelivered, found.Status)
	assert.Empty(t, found.LastError)
}

// TestDeliveryRepositoryMarkRetryKeepsPending proves a retryable failure leaves
// the row pending and records the reason.
//
// The row stays pending so the count of pending deliveries is exactly the backlog
// an operator can act on.
func TestDeliveryRepositoryMarkRetryKeepsPending(t *testing.T) {
	repo, conn := newDeliveryRepository(t)
	deliveryID := uniqueDeliveryID(t)

	seedEventWithDeliveries(t, conn, sampleDelivery(deliveryID, ""))
	_, err := repo.ClaimPending(context.Background(), 100, 5, time.Now().UTC().UnixMilli())
	require.NoError(t, err)

	nowMs := time.Now().UTC().UnixMilli()
	require.NoError(t, repo.MarkRetry(context.Background(), deliveryID, "connection refused", "", nowMs, nowMs+1000))

	found, err := repo.GetByID(context.Background(), deliveryID)
	require.NoError(t, err)
	assert.Equal(t, models.DeliveryStatusPending, found.Status)
	assert.Equal(t, "connection refused", found.LastError)
	assert.Equal(t, nowMs+1000, found.NextAttemptAtMs)
}

// TestDeliveryRepositoryClaimPendingHonoursNextAttempt proves a delivery whose
// backoff has not elapsed is not claimed again.
//
// Without this filter a failing destination is retried on every poll tick, so the
// attempt budget burns out in seconds and a brief outage becomes a permanently
// lost action.
func TestDeliveryRepositoryClaimPendingHonoursNextAttempt(t *testing.T) {
	repo, conn := newDeliveryRepository(t)
	deliveryID := uniqueDeliveryID(t)

	seedEventWithDeliveries(t, conn, sampleDelivery(deliveryID, ""))
	nowMs := time.Now().UTC().UnixMilli()
	_, err := repo.ClaimPending(context.Background(), 100, 5, nowMs)
	require.NoError(t, err)

	require.NoError(t, repo.MarkRetry(context.Background(), deliveryID, "connection refused", "", nowMs, nowMs+60000))

	early, err := repo.ClaimPending(context.Background(), 100, 5, nowMs+1000)
	require.NoError(t, err)
	for _, delivery := range early {
		assert.NotEqual(t, deliveryID, delivery.ID, "a delivery inside its backoff window must not be claimed")
	}

	late, err := repo.ClaimPending(context.Background(), 100, 5, nowMs+60001)
	require.NoError(t, err)
	var claimed bool
	for _, delivery := range late {
		if delivery.ID == deliveryID {
			claimed = true
		}
	}
	assert.True(t, claimed, "a delivery past its backoff window must be claimable")
}

// TestDeliveryRepositoryMarkDead proves an exhausted delivery is kept as dead
// rather than deleted.
//
// A dead row is the evidence that an action was never delivered. Deleting it would
// erase the only trace of the loss.
func TestDeliveryRepositoryMarkDead(t *testing.T) {
	repo, conn := newDeliveryRepository(t)
	deliveryID := uniqueDeliveryID(t)

	seedEventWithDeliveries(t, conn, sampleDelivery(deliveryID, ""))
	_, err := repo.ClaimPending(context.Background(), 100, 5, time.Now().UTC().UnixMilli())
	require.NoError(t, err)

	require.NoError(t, repo.MarkDead(context.Background(), deliveryID, "budget exhausted", "", time.Now().UTC().UnixMilli()))

	found, err := repo.GetByID(context.Background(), deliveryID)
	require.NoError(t, err)
	assert.Equal(t, models.DeliveryStatusDead, found.Status)
	assert.Equal(t, "budget exhausted", found.LastError)
}

// TestDeliveryRepositoryMarkMissing proves a status update on an unknown row
// reports not found rather than silently succeeding.
func TestDeliveryRepositoryMarkMissing(t *testing.T) {
	repo, _ := newDeliveryRepository(t)

	err := repo.MarkDelivered(context.Background(), "dlv_absent_identifier", "", time.Now().UTC().UnixMilli())
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrDeliveryNotFound))
}

// TestDeliveryRepositoryGetMissing proves an unknown identifier reports not found.
func TestDeliveryRepositoryGetMissing(t *testing.T) {
	repo, _ := newDeliveryRepository(t)

	_, err := repo.GetByID(context.Background(), "dlv_absent_identifier")
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrDeliveryNotFound))
}

// TestDeliveryRepositoryListFiltersByEvent proves the event filter narrows the
// result and the total together.
func TestDeliveryRepositoryListFiltersByEvent(t *testing.T) {
	repo, conn := newDeliveryRepository(t)
	deliveryID := uniqueDeliveryID(t)

	eventID := seedEventWithDeliveries(t, conn, sampleDelivery(deliveryID, ""))

	deliveries, total, err := repo.List(context.Background(), models.DeliveryFilter{
		EventID: eventID,
		Limit:   100,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, deliveries, 1)
	assert.Equal(t, deliveryID, deliveries[0].ID)
}

// TestDeliveryRepositoryListFiltersByStatus proves the status filter narrows the
// result.
func TestDeliveryRepositoryListFiltersByStatus(t *testing.T) {
	repo, conn := newDeliveryRepository(t)
	deliveryID := uniqueDeliveryID(t)

	eventID := seedEventWithDeliveries(t, conn, sampleDelivery(deliveryID, ""))
	_, err := repo.ClaimPending(context.Background(), 100, 5, time.Now().UTC().UnixMilli())
	require.NoError(t, err)
	require.NoError(t, repo.MarkDead(context.Background(), deliveryID, "budget exhausted", "", time.Now().UTC().UnixMilli()))

	dead, total, err := repo.List(context.Background(), models.DeliveryFilter{
		EventID: eventID,
		Status:  models.DeliveryStatusDead,
		Limit:   100,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, dead, 1)

	pending, pendingTotal, err := repo.List(context.Background(), models.DeliveryFilter{
		EventID: eventID,
		Status:  models.DeliveryStatusPending,
		Limit:   100,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), pendingTotal)
	assert.Empty(t, pending)
}

// TestDeliveryRepositoryMarkDeliveredRecordsTheOutcome proves a successful
// attempt stores the success outcome together with the result content, because
// the outcome is only useful if it is durable and readable afterwards.
func TestDeliveryRepositoryMarkDeliveredRecordsTheOutcome(t *testing.T) {
	repo, conn := newDeliveryRepository(t)
	deliveryID := uniqueDeliveryID(t)

	seedEventWithDeliveries(t, conn, sampleDelivery(deliveryID, ""))
	_, err := repo.ClaimPending(context.Background(), 100, 5, time.Now().UTC().UnixMilli())
	require.NoError(t, err)

	require.NoError(t, repo.MarkDelivered(context.Background(), deliveryID, "ticket-4711",
		time.Now().UTC().UnixMilli()))

	found, err := repo.GetByID(context.Background(), deliveryID)
	require.NoError(t, err)
	assert.Equal(t, models.DeliveryResultSuccess, found.ResultStatus)
	assert.Equal(t, "ticket-4711", found.Result)
}

// TestDeliveryRepositoryMarkDeadRecordsTheFailureOutcome proves a dead delivery
// stores the failure outcome and the result content, so an operator can see what
// the action produced before it gave up.
func TestDeliveryRepositoryMarkDeadRecordsTheFailureOutcome(t *testing.T) {
	repo, conn := newDeliveryRepository(t)
	deliveryID := uniqueDeliveryID(t)

	seedEventWithDeliveries(t, conn, sampleDelivery(deliveryID, ""))
	_, err := repo.ClaimPending(context.Background(), 100, 5, time.Now().UTC().UnixMilli())
	require.NoError(t, err)

	require.NoError(t, repo.MarkDead(context.Background(), deliveryID, "exit status 4", "partial work",
		time.Now().UTC().UnixMilli()))

	found, err := repo.GetByID(context.Background(), deliveryID)
	require.NoError(t, err)
	assert.Equal(t, models.DeliveryResultFailure, found.ResultStatus)
	assert.Equal(t, "partial work", found.Result)
}

// TestDeliveryRepositoryMarkRetryRecordsTheFailureOutcome proves a retryable
// failure records the failure outcome while the row stays pending, because the
// attempt already failed even though the series is not finished.
func TestDeliveryRepositoryMarkRetryRecordsTheFailureOutcome(t *testing.T) {
	repo, conn := newDeliveryRepository(t)
	deliveryID := uniqueDeliveryID(t)

	seedEventWithDeliveries(t, conn, sampleDelivery(deliveryID, ""))
	_, err := repo.ClaimPending(context.Background(), 100, 5, time.Now().UTC().UnixMilli())
	require.NoError(t, err)

	nowMs := time.Now().UTC().UnixMilli()
	require.NoError(t, repo.MarkRetry(context.Background(), deliveryID, "status 503", "retry later",
		nowMs, nowMs+1000))

	found, err := repo.GetByID(context.Background(), deliveryID)
	require.NoError(t, err)
	assert.Equal(t, models.DeliveryStatusPending, found.Status)
	assert.Equal(t, models.DeliveryResultFailure, found.ResultStatus)
	assert.Equal(t, "retry later", found.Result)
}

// TestDeliveryRepositoryListFiltersByResultStatus proves the outcome filter
// narrows the result, because an operator looking for failures must not have to
// read every row.
func TestDeliveryRepositoryListFiltersByResultStatus(t *testing.T) {
	repo, conn := newDeliveryRepository(t)
	deliveryID := uniqueDeliveryID(t)

	eventID := seedEventWithDeliveries(t, conn, sampleDelivery(deliveryID, ""))
	_, err := repo.ClaimPending(context.Background(), 100, 5, time.Now().UTC().UnixMilli())
	require.NoError(t, err)
	require.NoError(t, repo.MarkDelivered(context.Background(), deliveryID, "ok",
		time.Now().UTC().UnixMilli()))

	success, successTotal, err := repo.List(context.Background(), models.DeliveryFilter{
		EventID:      eventID,
		ResultStatus: models.DeliveryResultSuccess,
		Limit:        100,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), successTotal)
	require.Len(t, success, 1)

	failure, failureTotal, err := repo.List(context.Background(), models.DeliveryFilter{
		EventID:      eventID,
		ResultStatus: models.DeliveryResultFailure,
		Limit:        100,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), failureTotal)
	assert.Empty(t, failure)
}

// TestDeliveryRepositoryListFiltersByActionRule proves the policy filter narrows
// the result, because one policy's deliveries are the unit an operator reviews.
func TestDeliveryRepositoryListFiltersByActionRule(t *testing.T) {
	repo, conn := newDeliveryRepository(t)
	deliveryID := uniqueDeliveryID(t)

	eventID := seedEventWithDeliveries(t, conn, sampleDelivery(deliveryID, ""))

	matched, matchedTotal, err := repo.List(context.Background(), models.DeliveryFilter{
		EventID:      eventID,
		ActionRuleID: "arule_test_rule",
		Limit:        100,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), matchedTotal)
	require.Len(t, matched, 1)

	other, otherTotal, err := repo.List(context.Background(), models.DeliveryFilter{
		EventID:      eventID,
		ActionRuleID: "arule_other_rule",
		Limit:        100,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), otherTotal)
	assert.Empty(t, other)
}
