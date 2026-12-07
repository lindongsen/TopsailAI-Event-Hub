package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"event_hub/src/models"
	"event_hub/src/utils"
)

// ErrInvalidSignal reports a signal payload that cannot be accepted.
var ErrInvalidSignal = errors.New("invalid signal")

// ErrInvalidRule reports a rule definition that cannot be stored.
var ErrInvalidRule = errors.New("invalid rule")

// SignalRuleStore is the persistence seam for signal rules.
type SignalRuleStore interface {
	Insert(ctx context.Context, rule *models.SignalRule) error
	Update(ctx context.Context, rule *models.SignalRule) error
	Delete(ctx context.Context, id string) error
	GetByID(ctx context.Context, id string) (*models.SignalRule, error)
	List(ctx context.Context) ([]models.SignalRule, error)
	ListEnabled(ctx context.Context) ([]models.SignalRule, error)
}

// SignalService owns signal intake and signal rule management.
//
// It is the only place where a raw signal becomes an event. A signal that matches
// no enabled rule produces nothing at all, so no label rule and no action rule
// ever sees it.
type SignalService struct {
	rules SignalRuleStore
	store EventStore
	now   func() int64

	// labels resolves the labels a promoted event must carry. It is the same
	// seam the direct intake path uses, so a signal-derived event and a directly
	// submitted event are classified by one implementation.
	labels LabelResolver

	// deliveries plans the delivery intent of a promoted event. It is the same
	// seam the direct intake path uses, so both paths route through one
	// implementation and cannot disagree about which channels are notified.
	deliveries DeliveryPlanner

	// failClosed selects the behaviour when the promoted event cannot be stored.
	// It mirrors the direct intake policy so one configuration governs every
	// path that writes an audit record.
	failClosed bool

	// recorder receives the stored-event count. It is optional: a service built
	// without metrics keeps working, and a nil recorder counts nothing.
	recorder MetricsRecorder
}

// NewSignalService builds the service over the rule store, the event store, a
// label resolver and a delivery planner.
//
// A nil resolver means no label rules are configured; the promoted event is then
// stored unlabelled rather than rejected. A nil planner means no action rules are
// configured; the promoted event is then stored without delivery intent.
func NewSignalService(rules SignalRuleStore, store EventStore, labels LabelResolver, deliveries DeliveryPlanner, failClosed bool) *SignalService {
	return &SignalService{
		rules:      rules,
		store:      store,
		labels:     labels,
		deliveries: deliveries,
		now:        func() int64 { return time.Now().UTC().UnixMilli() },
		failClosed: failClosed,
	}
}

// WithMetrics attaches a recorder so promoted events are counted.
//
// It is a setter rather than a constructor argument because the recorder is
// optional and every existing caller would otherwise have to pass nil.
func (s *SignalService) WithMetrics(recorder MetricsRecorder) *SignalService {
	s.recorder = recorder
	return s
}

// SignalResult reports the outcome of one signal submission.
type SignalResult struct {
	SignalID string `json:"signal_id"`
	Matched  bool   `json:"matched"`
	EventID  string `json:"event_id,omitempty"`
	RuleID   string `json:"rule_id,omitempty"`
	Created  bool   `json:"created"`
}

// Submit evaluates a raw signal against the enabled rules and stores an event
// when one matches.
//
// The first matching rule in priority order wins. Only one event is produced per
// signal, because a signal is one occurrence: promoting it twice would duplicate
// the same fact and make the event count meaningless.
func (s *SignalService) Submit(ctx context.Context, raw []byte) (*SignalResult, error) {
	signal, err := parseSignal(raw)
	if err != nil {
		return nil, err
	}

	rules, err := s.rules.ListEnabled(ctx)
	if err != nil {
		return nil, err
	}

	matched := matchFirst(rules, signal)
	if matched == nil {
		utils.Info("signal matched no enabled rule", map[string]any{
			"signal_id": signal.ID,
			"source":    signal.Source,
			"type":      signal.Type,
		})
		return &SignalResult{SignalID: models.DeriveSignalID(signal.Source, signal.ID)}, nil
	}

	event := s.buildEvent(signal, matched)

	// Labels are attached before the write so the repository commits the event
	// row and its label rows in one transaction. This is the same seam the
	// direct intake path uses, so both paths classify identically.
	if err := attachLabels(ctx, s.labels, event, s.failClosed); err != nil {
		return nil, err
	}

	// Delivery intent is planned after labelling because an action rule may route
	// on a label, and before the write so the delivery rows commit with the
	// event. This is the same seam the direct intake path uses, so both paths
	// notify the same channels for the same event.
	if err := attachDeliveries(ctx, s.deliveries, event, s.failClosed); err != nil {
		return nil, err
	}

	created, err := s.store.Insert(ctx, event)
	if err != nil {
		if s.failClosed {
			utils.Error("signal event write failed, refusing submission", map[string]any{
				"signal_id": signal.ID,
				"rule_id":   matched.ID,
				"error":     err.Error(),
			})
			return nil, fmt.Errorf("store event from signal: %w", err)
		}

		// The permissive policy accepts the signal without a stored record. The
		// result reports created=false so the caller is never told the event was
		// persisted when it was not.
		utils.Warn("signal event write failed, submission allowed by permissive policy", map[string]any{
			"signal_id": signal.ID,
			"rule_id":   matched.ID,
			"error":     err.Error(),
		})
		return &SignalResult{
			SignalID: models.DeriveSignalID(signal.Source, signal.ID),
			Matched:  true,
			EventID:  event.ID,
			RuleID:   matched.ID,
			Created:  false,
		}, nil
	}

	// The count is recorded only when a row was actually stored, for the same
	// reason as the direct path: a duplicate stores nothing, and the table is the
	// audit record.
	if created {
		recordEventCount(s.recorder, event.IntakePath)
	}

	utils.Info("signal promoted to event", map[string]any{
		"signal_id":   signal.ID,
		"rule_id":     matched.ID,
		"event_id":    event.ID,
		"intake_path": event.IntakePath,
		"created":     created,
	})
	return &SignalResult{
		SignalID: models.DeriveSignalID(signal.Source, signal.ID),
		Matched:  true,
		EventID:  event.ID,
		RuleID:   matched.ID,
		Created:  created,
	}, nil
}

// CreateRule validates and stores a new signal rule.
func (s *SignalService) CreateRule(ctx context.Context, raw []byte) (*models.SignalRule, error) {
	rule, err := parseRule(raw)
	if err != nil {
		return nil, err
	}

	now := s.now()
	rule.ID = models.NewRuleID()
	if rule.ID == "" {
		return nil, fmt.Errorf("generate rule identifier")
	}
	rule.CreateAtMs = now
	rule.UpdateAtMs = now

	if err := s.rules.Insert(ctx, rule); err != nil {
		return nil, err
	}
	return rule, nil
}

// UpdateRule replaces the mutable fields of a stored rule.
func (s *SignalService) UpdateRule(ctx context.Context, id string, raw []byte) (*models.SignalRule, error) {
	existing, err := s.rules.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	rule, err := parseRule(raw)
	if err != nil {
		return nil, err
	}

	rule.ID = existing.ID
	rule.CreateAtMs = existing.CreateAtMs
	rule.UpdateAtMs = s.now()

	if err := s.rules.Update(ctx, rule); err != nil {
		return nil, err
	}
	return rule, nil
}

// DeleteRule removes a stored rule.
func (s *SignalService) DeleteRule(ctx context.Context, id string) error {
	return s.rules.Delete(ctx, id)
}

// GetRule returns one stored rule.
func (s *SignalService) GetRule(ctx context.Context, id string) (*models.SignalRule, error) {
	return s.rules.GetByID(ctx, id)
}

// ListRules returns every stored rule.
func (s *SignalService) ListRules(ctx context.Context) ([]models.SignalRule, error) {
	return s.rules.List(ctx)
}

// buildEvent derives the stored event from a matched signal.
//
// intake_path=signal and signal_rule_id are recorded so the record stays
// distinguishable from a directly submitted event with the same source.
func (s *SignalService) buildEvent(signal *models.Signal, rule *models.SignalRule) *models.Event {
	now := s.now()
	return &models.Event{
		ID:           models.DeriveSignalEventID(signal.Source, signal.ID),
		CloudEventID: signal.ID,
		Source:       signal.Source,
		Type:         signal.Type,
		IntakePath:   models.IntakePathSignal,
		SignalRuleID: rule.ID,
		Subject:      "",
		Data:         normalizeData(signal.Data),
		CreateAtMs:   now,
		UpdateAtMs:   now,
	}
}

// matchFirst returns the highest-priority enabled rule that matches the signal.
func matchFirst(rules []models.SignalRule, signal *models.Signal) *models.SignalRule {
	for index := range rules {
		if rules[index].Matches(signal) {
			return &rules[index]
		}
	}
	return nil
}

// parseSignal decodes and validates a raw signal payload.
func parseSignal(raw []byte) (*models.Signal, error) {
	var signal models.Signal
	if err := json.Unmarshal(raw, &signal); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidSignal, utils.DescribeJSONDecodeError(err))
	}
	if err := signal.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidSignal, err.Error())
	}
	return &signal, nil
}

// ruleRequest is the inbound rule shape. Enabled is a pointer so an omitted
// field is distinguishable from an explicit false: a rule created without the
// field must be enabled, while a rule created with "enabled": false must stay
// disabled.
type ruleRequest struct {
	Name       string             `json:"name"`
	Enabled    *bool              `json:"enabled"`
	Priority   int                `json:"priority"`
	Conditions []models.Condition `json:"conditions"`
}

// parseRule decodes and validates a rule definition.
func parseRule(raw []byte) (*models.SignalRule, error) {
	var request ruleRequest
	if err := json.Unmarshal(raw, &request); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidRule, utils.DescribeJSONDecodeError(err))
	}

	rule := &models.SignalRule{
		Name:       request.Name,
		Enabled:    true,
		Priority:   request.Priority,
		Conditions: request.Conditions,
	}
	if request.Enabled != nil {
		rule.Enabled = *request.Enabled
	}

	if err := rule.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidRule, err.Error())
	}
	return rule, nil
}
