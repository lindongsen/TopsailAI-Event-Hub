package services

import (
	"context"
	"errors"
	"fmt"
	"time"

	"event_hub/src/models"
	"event_hub/src/utils"
)

// ErrDeliveryNotFound reports that no stored delivery matches the identifier.
var ErrDeliveryNotFound = errors.New("delivery not found")

// DeliveryStore is the persistence seam the delivery service depends on.
type DeliveryStore interface {
	ClaimPending(ctx context.Context, limit, maxAttempts int, nowMs int64) ([]models.Delivery, error)
	MarkDelivered(ctx context.Context, id, result string, nowMs int64) error
	MarkRetry(ctx context.Context, id, lastError, result string, nowMs, nextAttemptAtMs int64) error
	MarkDead(ctx context.Context, id, lastError, result string, nowMs int64) error
	GetByID(ctx context.Context, id string) (*models.Delivery, error)
	List(ctx context.Context, filter models.DeliveryFilter) ([]models.Delivery, int64, error)
}

// DeliveryService executes pending deliveries and answers delivery queries.
//
// It owns the retry policy: how many attempts a delivery gets, how long to wait
// between them, and when to give up. The policy is configuration, not a constant,
// because the right budget depends on the destination and the incident.
type DeliveryService struct {
	store       DeliveryStore
	channels    ChannelReader
	events      EventStore
	sender      DeliverySender
	maxAttempts int
	backoffBase time.Duration
	now         func() int64

	// recorder receives the attempt and terminal-status counts. It is optional:
	// a service built without metrics keeps working, and a nil recorder counts
	// nothing.
	recorder MetricsRecorder
}

// NewDeliveryService builds the delivery service.
func NewDeliveryService(
	store DeliveryStore,
	channels ChannelReader,
	events EventStore,
	sender DeliverySender,
	maxAttempts int,
	backoffBase time.Duration,
) *DeliveryService {
	return &DeliveryService{
		store:       store,
		channels:    channels,
		events:      events,
		sender:      sender,
		maxAttempts: maxAttempts,
		backoffBase: backoffBase,
		now:         func() int64 { return time.Now().UTC().UnixMilli() },
	}
}

// WithMetrics attaches a recorder so attempts and terminal outcomes are counted.
//
// It is a setter rather than a constructor argument because the recorder is
// optional and every existing caller would otherwise have to pass nil.
func (s *DeliveryService) WithMetrics(recorder MetricsRecorder) *DeliveryService {
	s.recorder = recorder
	return s
}

// RunOnce claims and attempts one batch of pending deliveries.
//
// It returns the number of deliveries it attempted, so the worker can decide
// whether to poll again immediately or wait for the next tick.
//
// A delivery whose event or channel has disappeared is marked dead rather than
// retried: the record it would send no longer exists, so no number of attempts can
// succeed, and leaving it pending would keep it in the backlog forever.
func (s *DeliveryService) RunOnce(ctx context.Context) (int, error) {
	claimed, err := s.store.ClaimPending(ctx, s.batchSize(), s.maxAttempts, s.now())
	if err != nil {
		return 0, fmt.Errorf("claim pending deliveries: %w", err)
	}

	for index := range claimed {
		if err := ctx.Err(); err != nil {
			// A shutdown in the middle of a batch leaves the remaining rows
			// pending and already counted, so the next run retries them.
			return index, nil
		}
		s.attempt(ctx, &claimed[index])
	}
	return len(claimed), nil
}

// attempt performs one delivery attempt and records its outcome.
func (s *DeliveryService) attempt(ctx context.Context, delivery *models.Delivery) {
	event, err := s.events.GetByID(ctx, delivery.EventID)
	if err != nil {
		s.fail(ctx, delivery, fmt.Sprintf("load event: %v", err), "", false)
		return
	}

	channel, err := s.channels.GetByID(ctx, delivery.ChannelID)
	if err != nil {
		s.fail(ctx, delivery, fmt.Sprintf("load channel: %v", err), "", false)
		return
	}

	payload := &models.DeliveryPayload{
		DeliveryID:   delivery.ID,
		EventID:      event.ID,
		ActionRuleID: delivery.ActionRuleID,
		ChannelID:    delivery.ChannelID,
		Attempt:      delivery.Attempts,
		Source:       event.Source,
		Type:         event.Type,
		IntakePath:   event.IntakePath,
		Subject:      event.Subject,
		Data:         event.Data,
		Labels:       event.Labels,
		CreateAtMs:   event.CreateAtMs,
	}

	outcome := s.sender.Send(ctx, channel, payload)

	// The attempt is counted here, after the HTTP call, because this is the only
	// place an attempt actually happens. A failure to load the event or the
	// channel never reaches a destination, so counting it as an attempt would
	// overstate how hard the service tried.
	recordDeliveryAttempt(s.recorder)

	if outcome.Delivered {
		if err := s.store.MarkDelivered(ctx, delivery.ID, outcome.Result, s.now()); err != nil {
			utils.Error("recording delivered status failed", map[string]any{
				"delivery_id": delivery.ID,
				"error":       err.Error(),
			})
			return
		}
		// The terminal count is recorded only after the status is stored, so the
		// metric never claims an outcome the table does not hold.
		recordDeliveryCount(s.recorder, models.DeliveryStatusDelivered)
		utils.Info("delivery succeeded", map[string]any{
			"delivery_id": delivery.ID,
			"event_id":    delivery.EventID,
			"channel_id":  delivery.ChannelID,
			"attempt":     delivery.Attempts,
		})
		return
	}

	s.fail(ctx, delivery, outcome.Reason, outcome.Result, outcome.Retryable)
}

// fail records a failed attempt, marking the delivery dead when no attempt can
// succeed.
//
// A permanent failure is marked dead immediately instead of burning the remaining
// budget: retrying a payload the destination rejected only delays the moment an
// operator learns that the action was never delivered.
func (s *DeliveryService) fail(ctx context.Context, delivery *models.Delivery, reason, result string, retryable bool) {
	exhausted := delivery.Attempts >= s.maxAttempts
	dead := !retryable || exhausted

	if dead {
		if err := s.store.MarkDead(ctx, delivery.ID, reason, result, s.now()); err != nil {
			utils.Error("recording dead delivery failed", map[string]any{
				"delivery_id": delivery.ID,
				"error":       err.Error(),
			})
			return
		}
		// The terminal count is recorded only after the status is stored, so the
		// metric never claims an outcome the table does not hold.
		recordDeliveryCount(s.recorder, models.DeliveryStatusDead)
		utils.Error("delivery abandoned", map[string]any{
			"delivery_id": delivery.ID,
			"event_id":    delivery.EventID,
			"channel_id":  delivery.ChannelID,
			"attempts":    delivery.Attempts,
			"retryable":   retryable,
			"reason":      reason,
		})
		return
	}

	nowMs := s.now()
	if err := s.store.MarkRetry(ctx, delivery.ID, reason, result, nowMs, nowMs+s.Backoff(delivery.Attempts).Milliseconds()); err != nil {
		utils.Error("recording retryable delivery failure failed", map[string]any{
			"delivery_id": delivery.ID,
			"error":       err.Error(),
		})
		return
	}
	utils.Warn("delivery failed, will retry", map[string]any{
		"delivery_id": delivery.ID,
		"event_id":    delivery.EventID,
		"channel_id":  delivery.ChannelID,
		"attempt":     delivery.Attempts,
		"max":         s.maxAttempts,
		"retry_in_ms": s.Backoff(delivery.Attempts).Milliseconds(),
		"reason":      reason,
	})
}

// Backoff returns the wait before the next attempt of a delivery.
//
// The delay grows with the attempt count so a destination that is down is not
// hammered by every poll tick. It is capped at 30 seconds so a long outage cannot
// push the next attempt so far out that the action arrives after anyone still cares.
//
// The wait is persisted as next_attempt_at_ms and enforced by the claim query, not
// by sleeping inside the worker: a sleeping worker would stop claiming every other
// delivery behind the one that is backing off.
func (s *DeliveryService) Backoff(attempts int) time.Duration {
	if attempts <= 1 {
		return s.backoffBase
	}

	delay := s.backoffBase
	for index := 1; index < attempts; index++ {
		delay *= 2
		if delay > 30*time.Second {
			return 30 * time.Second
		}
	}
	return delay
}

// batchSize returns how many deliveries one run claims.
//
// The batch is bounded so a large backlog cannot hold a single run for an
// unbounded time and so a shutdown is never delayed by a huge claim.
func (s *DeliveryService) batchSize() int {
	return 20
}

// Get returns one stored delivery.
func (s *DeliveryService) Get(ctx context.Context, id string) (*models.Delivery, error) {
	return s.store.GetByID(ctx, id)
}

// List returns stored deliveries matching the filter plus the total match count.
func (s *DeliveryService) List(ctx context.Context, filter models.DeliveryFilter) ([]models.Delivery, int64, error) {
	return s.store.List(ctx, filter)
}
