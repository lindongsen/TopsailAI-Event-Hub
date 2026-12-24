package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"event_hub/src/models"
	"event_hub/src/utils"
)

// ErrInvalidEvent reports a payload that cannot be accepted. It wraps the
// specific field problem so the handler can name it in the response.
var ErrInvalidEvent = errors.New("invalid event")

// EventStore is the persistence seam the service depends on. It is an interface
// so the intake logic can be verified without a live database, and so the
// concrete repository stays the only component that knows the SQL.
type EventStore interface {
	Insert(ctx context.Context, event *models.Event) (bool, error)
	GetByID(ctx context.Context, id string) (*models.Event, error)
	List(ctx context.Context, filter models.ListFilter) ([]models.Event, int64, error)
	Facets(ctx context.Context) (*models.EventFacets, error)
}

// EventService owns event intake and storage. It is the single place where a
// submission becomes a stored record.
type EventService struct {
	repo EventStore

	// labels resolves the labels an event must carry. It is the same seam the
	// signal path uses, so both intake paths classify through one implementation.
	labels LabelResolver

	// deliveries plans the delivery intent of an event. It is the same seam the
	// signal path uses, so both intake paths route through one implementation.
	deliveries DeliveryPlanner

	// failClosed selects the behaviour when a durable write fails. The default
	// refuses the submission instead of discarding the audit record.
	failClosed bool

	// recorder receives the stored-event count. It is optional: a service built
	// without metrics keeps working, and a nil recorder counts nothing.
	recorder MetricsRecorder

	// now supplies the current time so tests can produce deterministic records.
	now func() int64
}

// NewEventService builds the service over a repository, a label resolver and a
// delivery planner.
//
// A nil resolver means no label rules are configured; the event is then stored
// unlabelled rather than rejected. A nil planner means no action rules are
// configured; the event is then stored without delivery intent.
func NewEventService(repo EventStore, labels LabelResolver, deliveries DeliveryPlanner, failClosed bool) *EventService {
	return &EventService{
		repo:       repo,
		labels:     labels,
		deliveries: deliveries,
		failClosed: failClosed,
		now:        func() int64 { return time.Now().UTC().UnixMilli() },
	}
}

// WithMetrics attaches a recorder so stored events are counted.
//
// It is a setter rather than a constructor argument because the recorder is
// optional and every existing caller would otherwise have to pass nil. It
// returns the service so the wiring reads as one expression.
func (s *EventService) WithMetrics(recorder MetricsRecorder) *EventService {
	s.recorder = recorder
	return s
}

// SubmitResult reports the outcome of one submission.
type SubmitResult struct {
	EventID string `json:"event_id"`
	Created bool   `json:"created"`
}

// Submit validates and stores one directly submitted event.
//
// A directly submitted event skips signal rules because it is already an event,
// but it still records intake_path=direct so the entry point survives storage.
func (s *EventService) Submit(ctx context.Context, raw []byte) (*SubmitResult, error) {
	event, err := s.buildDirectEvent(raw)
	if err != nil {
		return nil, err
	}

	// Labels are attached before the write so the repository commits the event
	// row and its label rows in one transaction.
	if err := attachLabels(ctx, s.labels, event, s.failClosed); err != nil {
		return nil, err
	}

	// Delivery intent is planned after labelling because an action rule may route
	// on a label, and before the write so the delivery rows commit with the
	// event. Planning after the write would leave a window where a stored event
	// has no delivery row, which is a silently lost action.
	if err := attachDeliveries(ctx, s.deliveries, event, s.failClosed); err != nil {
		return nil, err
	}

	created, err := s.repo.Insert(ctx, event)
	if err != nil {
		if policyErr := s.handleWriteFailure(ctx, event, err); policyErr != nil {
			return nil, policyErr
		}
		// The permissive policy allows the submission, but the record was not
		// stored. Returning a nil result here would crash the caller and, worse,
		// look like success; the identifier is returned with created=false so the
		// outcome stays honest.
		return &SubmitResult{EventID: event.ID, Created: false}, nil
	}

	// The count is recorded only when a row was actually stored. A duplicate
	// submission returns success without writing, so counting it would make the
	// metric disagree with the table, and the table is the audit record.
	if created {
		recordEventCount(s.recorder, event.IntakePath)
	}

	utils.Info("event stored", map[string]any{
		"event_id":    event.ID,
		"source":      event.Source,
		"type":        event.Type,
		"intake_path": event.IntakePath,
		"created":     created,
	})
	return &SubmitResult{EventID: event.ID, Created: created}, nil
}

// BatchItemResult reports the outcome of one item in a batch submission.
type BatchItemResult struct {
	Index   int    `json:"index"`
	EventID string `json:"event_id,omitempty"`
	Created bool   `json:"created"`
	Error   string `json:"error,omitempty"`
}

// BatchResult reports every item outcome plus the counts.
type BatchResult struct {
	Results []BatchItemResult `json:"results"`
	Success int               `json:"success"`
	Failed  int               `json:"failed"`
}

// SubmitBatch stores each item independently.
//
// A batch is not a transaction: one invalid item must not discard the valid ones,
// because a producer that retries the whole batch would otherwise never make
// progress past a single bad record.
func (s *EventService) SubmitBatch(ctx context.Context, raw []byte) (*BatchResult, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("%w: body must be a JSON array of events", ErrInvalidEvent)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("%w: batch must contain at least one event", ErrInvalidEvent)
	}

	result := &BatchResult{Results: make([]BatchItemResult, 0, len(items))}
	for index, item := range items {
		itemResult := BatchItemResult{Index: index}

		submitted, err := s.Submit(ctx, item)
		if err != nil {
			itemResult.Error = err.Error()
			result.Failed++
		} else {
			itemResult.EventID = submitted.EventID
			itemResult.Created = submitted.Created
			result.Success++
		}
		result.Results = append(result.Results, itemResult)
	}
	return result, nil
}

// Get returns one stored event.
func (s *EventService) Get(ctx context.Context, id string) (*models.Event, error) {
	return s.repo.GetByID(ctx, id)
}

// List returns stored events matching the filter plus the total match count.
func (s *EventService) List(ctx context.Context, filter models.ListFilter) ([]models.Event, int64, error) {
	return s.repo.List(ctx, filter)
}

// Facets returns the distinct filter values present in stored events.
func (s *EventService) Facets(ctx context.Context) (*models.EventFacets, error) {
	return s.repo.Facets(ctx)
}

// buildDirectEvent validates the envelope and derives the stored record.
func (s *EventService) buildDirectEvent(raw []byte) (*models.Event, error) {
	var envelope models.CloudEvent
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidEvent, utils.DescribeJSONDecodeError(err))
	}
	if err := envelope.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidEvent, err.Error())
	}

	now := s.now()
	return &models.Event{
		ID:           models.DeriveEventID(envelope.Source, envelope.ID),
		CloudEventID: envelope.ID,
		Source:       envelope.Source,
		Type:         envelope.Type,
		IntakePath:   models.IntakePathDirect,
		SignalRuleID: "",
		Subject:      envelope.Subject,
		Data:         normalizeData(envelope.Data),
		CreateAtMs:   now,
		UpdateAtMs:   now,
	}, nil
}

// handleWriteFailure applies the configured audit-write policy.
//
// Fail-closed refuses the submission, because a caller that receives success must
// be able to trust that the record exists. The permissive mode returns the
// identifier but logs the degradation, so the loss is never silent.
func (s *EventService) handleWriteFailure(ctx context.Context, event *models.Event, cause error) error {
	if s.failClosed {
		utils.Error("event write failed, refusing submission", map[string]any{
			"event_id": event.ID,
			"source":   event.Source,
			"error":    cause.Error(),
		})
		return fmt.Errorf("store event: %w", cause)
	}

	utils.Warn("event write failed, submission allowed by permissive policy", map[string]any{
		"event_id": event.ID,
		"source":   event.Source,
		"error":    cause.Error(),
	})
	return nil
}

// normalizeData renders the payload as a string for storage. An absent payload
// becomes an empty string rather than the literal "null", so a reader never has
// to distinguish two spellings of "no data".
func normalizeData(data json.RawMessage) string {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	return trimmed
}
