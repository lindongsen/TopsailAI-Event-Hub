package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"event_hub/src/models"
	"event_hub/src/repositories"
	"event_hub/src/utils"
)

// ErrInvalidChannel reports a channel definition that cannot be stored.
var ErrInvalidChannel = errors.New("invalid channel")

// ErrMalformedChannelBody reports a request body that cannot be decoded into a
// channel. The message names the offending field, because a body that is not an
// object and a body whose field has the wrong type are different failures.
var ErrMalformedChannelBody = errors.New("malformed channel body")

// ErrInvalidActionRule reports an action rule definition that cannot be stored.
var ErrInvalidActionRule = errors.New("invalid action rule")

// ErrMalformedActionRuleBody reports a request body that cannot be decoded into
// an action rule. The message names the offending field, because a body that is
// not an object and a body whose field has the wrong type are different failures.
var ErrMalformedActionRuleBody = errors.New("malformed action rule body")

// ErrChannelMissing reports an action rule that names a channel which does not
// exist.
//
// The action_rules table has no foreign key on channel_id, so the database will
// happily store a rule pointing at nothing. Such a rule matches an event and then
// has nowhere to deliver it, which is a silent loss of the action. The check is
// therefore enforced in the service, where it can name the missing channel.
var ErrChannelMissing = errors.New("action rule references a missing channel")

// ChannelStore is the persistence seam for channels.
type ChannelStore interface {
	Insert(ctx context.Context, channel *models.Channel) error
	Update(ctx context.Context, channel *models.Channel) error
	Delete(ctx context.Context, id string) error
	GetByID(ctx context.Context, id string) (*models.Channel, error)
	List(ctx context.Context) ([]models.Channel, error)
}

// ActionRuleStore is the persistence seam for action rules.
type ActionRuleStore interface {
	Insert(ctx context.Context, rule *models.ActionRule) error
	Update(ctx context.Context, rule *models.ActionRule) error
	Delete(ctx context.Context, id string) error
	GetByID(ctx context.Context, id string) (*models.ActionRule, error)
	List(ctx context.Context) ([]models.ActionRule, error)
	ListEnabled(ctx context.Context) ([]models.ActionRule, error)
}

// ActionService owns channel and action rule management.
//
// It does not deliver anything. Delivery is a separate concern with its own
// failure modes, so keeping it out of this service means a rule can be managed
// even when the network is unreachable.
type ActionService struct {
	channels ChannelStore
	rules    ActionRuleStore
	now      func() int64
}

// NewActionService builds the service over the channel and rule stores.
func NewActionService(channels ChannelStore, rules ActionRuleStore) *ActionService {
	return &ActionService{
		channels: channels,
		rules:    rules,
		now:      func() int64 { return time.Now().UTC().UnixMilli() },
	}
}

// CreateChannel validates and stores a new channel.
func (s *ActionService) CreateChannel(ctx context.Context, raw []byte) (*models.Channel, error) {
	channel, err := parseChannel(raw)
	if err != nil {
		return nil, err
	}

	now := s.now()
	channel.ID = models.NewChannelID()
	if channel.ID == "" {
		return nil, fmt.Errorf("generate channel identifier")
	}
	channel.CreateAtMs = now
	channel.UpdateAtMs = now

	if err := s.channels.Insert(ctx, channel); err != nil {
		return nil, err
	}
	return channel, nil
}

// UpdateChannel replaces the mutable fields of a stored channel.
func (s *ActionService) UpdateChannel(ctx context.Context, id string, raw []byte) (*models.Channel, error) {
	existing, err := s.channels.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	channel, err := parseChannel(raw)
	if err != nil {
		return nil, err
	}

	channel.ID = existing.ID
	channel.CreateAtMs = existing.CreateAtMs
	channel.UpdateAtMs = s.now()

	if err := s.channels.Update(ctx, channel); err != nil {
		return nil, err
	}
	return channel, nil
}

// DeleteChannel removes a stored channel.
func (s *ActionService) DeleteChannel(ctx context.Context, id string) error {
	return s.channels.Delete(ctx, id)
}

// GetChannel returns one stored channel.
func (s *ActionService) GetChannel(ctx context.Context, id string) (*models.Channel, error) {
	return s.channels.GetByID(ctx, id)
}

// ListChannels returns every stored channel.
func (s *ActionService) ListChannels(ctx context.Context) ([]models.Channel, error) {
	return s.channels.List(ctx)
}

// CreateRule validates and stores a new action rule.
func (s *ActionService) CreateRule(ctx context.Context, raw []byte) (*models.ActionRule, error) {
	rule, err := parseActionRule(raw)
	if err != nil {
		return nil, err
	}
	if err := s.requireChannel(ctx, rule.ChannelID); err != nil {
		return nil, err
	}

	now := s.now()
	rule.ID = models.NewActionRuleID()
	if rule.ID == "" {
		return nil, fmt.Errorf("generate action rule identifier")
	}
	rule.CreateAtMs = now
	rule.UpdateAtMs = now

	if err := s.rules.Insert(ctx, rule); err != nil {
		return nil, err
	}
	return rule, nil
}

// UpdateRule replaces the mutable fields of a stored rule.
func (s *ActionService) UpdateRule(ctx context.Context, id string, raw []byte) (*models.ActionRule, error) {
	existing, err := s.rules.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	rule, err := parseActionRule(raw)
	if err != nil {
		return nil, err
	}
	if err := s.requireChannel(ctx, rule.ChannelID); err != nil {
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
func (s *ActionService) DeleteRule(ctx context.Context, id string) error {
	return s.rules.Delete(ctx, id)
}

// GetRule returns one stored rule.
func (s *ActionService) GetRule(ctx context.Context, id string) (*models.ActionRule, error) {
	return s.rules.GetByID(ctx, id)
}

// ListRules returns every stored rule.
func (s *ActionService) ListRules(ctx context.Context) ([]models.ActionRule, error) {
	return s.rules.List(ctx)
}

// requireChannel rejects a rule that names a channel which does not exist.
//
// A store failure is propagated rather than treated as "missing": reporting a
// database outage as a bad channel identifier would send the operator looking for
// a configuration mistake that does not exist.
func (s *ActionService) requireChannel(ctx context.Context, channelID string) error {
	if _, err := s.channels.GetByID(ctx, channelID); err != nil {
		if errors.Is(err, repositories.ErrChannelNotFound) {
			return fmt.Errorf("%w: %s", ErrChannelMissing, channelID)
		}
		return err
	}
	return nil
}

// channelRequest is the inbound channel shape. Enabled is a pointer so an omitted
// field is distinguishable from an explicit false.
type channelRequest struct {
	Name    string            `json:"name"`
	Kind    string            `json:"kind"`
	Config  map[string]string `json:"config"`
	Enabled *bool             `json:"enabled"`
}

// parseChannel decodes and validates a channel definition.
func parseChannel(raw []byte) (*models.Channel, error) {
	var request channelRequest
	if err := json.Unmarshal(raw, &request); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrMalformedChannelBody, utils.DescribeJSONDecodeError(err))
	}

	channel := &models.Channel{
		Name:    request.Name,
		Kind:    request.Kind,
		Config:  request.Config,
		Enabled: true,
	}
	if request.Enabled != nil {
		channel.Enabled = *request.Enabled
	}

	if strings.TrimSpace(request.Name) == "" {
		return nil, fmt.Errorf("%w: name is required", ErrMalformedChannelBody)
	}
	if request.Kind != models.ChannelKindWebhook {
		return nil, fmt.Errorf("%w: kind must be %q", ErrMalformedChannelBody, models.ChannelKindWebhook)
	}

	if err := channel.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidChannel, err.Error())
	}
	return channel, nil
}

// actionRuleRequest is the inbound action rule shape.
type actionRuleRequest struct {
	Name       string             `json:"name"`
	Enabled    *bool              `json:"enabled"`
	Priority   int                `json:"priority"`
	Conditions []models.Condition `json:"conditions"`
	ChannelID  string             `json:"channel_id"`
}

// parseActionRule decodes and validates an action rule definition.
func parseActionRule(raw []byte) (*models.ActionRule, error) {
	var request actionRuleRequest
	if err := json.Unmarshal(raw, &request); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrMalformedActionRuleBody, utils.DescribeJSONDecodeError(err))
	}

	rule := &models.ActionRule{
		Name:       request.Name,
		Enabled:    true,
		Priority:   request.Priority,
		Conditions: request.Conditions,
		ChannelID:  request.ChannelID,
	}
	if request.Enabled != nil {
		rule.Enabled = *request.Enabled
	}

	// A missing name is a request that cannot be understood, not a rule that
	// cannot be evaluated, so it reports the invalid-request code. The rule code
	// is reserved for a definition that parsed but describes something unusable.
	if strings.TrimSpace(request.Name) == "" {
		return nil, fmt.Errorf("%w: name is required", ErrMalformedActionRuleBody)
	}

	if err := rule.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidActionRule, err.Error())
	}
	return rule, nil
}
