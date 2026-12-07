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

// ErrInvalidLabelRule reports a label rule definition that cannot be stored.
var ErrInvalidLabelRule = errors.New("invalid label rule")

// ErrMalformedLabelRuleBody reports a request body that cannot be decoded into a
// label rule. The message names the offending field, because a body that is not
// an object and a body whose field has the wrong type are different failures and
// a caller must be told which one happened.
//
// It is separate from ErrInvalidLabelRule because the two failures answer
// different questions: a malformed body is a request-format problem, while an
// unusable definition is a rule problem. Collapsing them would report the same
// business code for a client bug and a bad rule, and the caller could not tell
// which one to fix.
var ErrMalformedLabelRuleBody = errors.New("malformed label rule body")

// LabelRuleStore is the persistence seam for label rules.
type LabelRuleStore interface {
	Insert(ctx context.Context, rule *models.LabelRule) error
	Update(ctx context.Context, rule *models.LabelRule) error
	Delete(ctx context.Context, id string) error
	GetByID(ctx context.Context, id string) (*models.LabelRule, error)
	List(ctx context.Context) ([]models.LabelRule, error)
	ListEnabled(ctx context.Context) ([]models.LabelRule, error)
}

// LabelService owns label rule management and label resolution.
//
// It never suppresses an event and never decides whether an event exists. Its only
// job is to answer which labels an event must carry, so an event that matches no
// rule is stored unlabelled rather than rejected.
type LabelService struct {
	rules LabelRuleStore
	now   func() int64
}

// NewLabelService builds the service over the rule store.
func NewLabelService(rules LabelRuleStore) *LabelService {
	return &LabelService{
		rules: rules,
		now:   func() int64 { return time.Now().UTC().UnixMilli() },
	}
}

// Resolve returns the labels an event must carry.
//
// A rule read failure is returned rather than swallowed: labelling an event with a
// partial rule set would silently misclassify it, and a misclassified audit record
// is worse than a failed submission the caller can retry.
func (s *LabelService) Resolve(ctx context.Context, event *models.Event) (map[string]string, error) {
	rules, err := s.rules.ListEnabled(ctx)
	if err != nil {
		return nil, fmt.Errorf("list enabled label rules: %w", err)
	}
	return models.ResolveLabels(rules, event), nil
}

// CreateRule validates and stores a new label rule.
func (s *LabelService) CreateRule(ctx context.Context, raw []byte) (*models.LabelRule, error) {
	rule, err := parseLabelRule(raw)
	if err != nil {
		return nil, err
	}

	now := s.now()
	rule.ID = models.NewLabelRuleID()
	if rule.ID == "" {
		return nil, fmt.Errorf("generate label rule identifier")
	}
	rule.CreateAtMs = now
	rule.UpdateAtMs = now

	if err := s.rules.Insert(ctx, rule); err != nil {
		return nil, err
	}
	return rule, nil
}

// UpdateRule replaces the mutable fields of a stored rule.
func (s *LabelService) UpdateRule(ctx context.Context, id string, raw []byte) (*models.LabelRule, error) {
	existing, err := s.rules.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	rule, err := parseLabelRule(raw)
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
func (s *LabelService) DeleteRule(ctx context.Context, id string) error {
	return s.rules.Delete(ctx, id)
}

// GetRule returns one stored rule.
func (s *LabelService) GetRule(ctx context.Context, id string) (*models.LabelRule, error) {
	return s.rules.GetByID(ctx, id)
}

// ListRules returns every stored rule.
func (s *LabelService) ListRules(ctx context.Context) ([]models.LabelRule, error) {
	return s.rules.List(ctx)
}

// labelRuleRequest is the inbound rule shape. Enabled is a pointer so an omitted
// field is distinguishable from an explicit false: a rule created without the
// field must be enabled, while a rule created with "enabled": false must stay
// disabled.
type labelRuleRequest struct {
	Name       string             `json:"name"`
	Enabled    *bool              `json:"enabled"`
	Priority   int                `json:"priority"`
	Conditions []models.Condition `json:"conditions"`
	Labels     map[string]string  `json:"labels"`
}

// parseLabelRule decodes and validates a rule definition.
func parseLabelRule(raw []byte) (*models.LabelRule, error) {
	var request labelRuleRequest
	if err := json.Unmarshal(raw, &request); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrMalformedLabelRuleBody, utils.DescribeJSONDecodeError(err))
	}

	rule := &models.LabelRule{
		Name:       request.Name,
		Enabled:    true,
		Priority:   request.Priority,
		Conditions: request.Conditions,
		Labels:     request.Labels,
	}
	if request.Enabled != nil {
		rule.Enabled = *request.Enabled
	}

	if err := rule.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidLabelRule, err.Error())
	}
	return rule, nil
}
