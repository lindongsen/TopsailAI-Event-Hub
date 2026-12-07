package services

import (
	"context"
	"fmt"
	"time"

	"event_hub/src/models"
	"event_hub/src/utils"
)

// DeliveryPlanner answers which channels an event must be delivered to.
//
// It is the single seam both intake paths depend on. A direct submission and a
// signal-derived event reach delivery planning through this one interface, so the
// two paths cannot drift into different routing rules. Writing the planning twice
// would let one path notify a channel the other ignores for the same event.
type DeliveryPlanner interface {
	Plan(ctx context.Context, event *models.Event) ([]models.Delivery, error)
}

// ActionRuleLister is the read seam the planner needs from the action rule store.
type ActionRuleLister interface {
	ListEnabled(ctx context.Context) ([]models.ActionRule, error)
}

// ChannelReader is the read seam the planner needs from the channel store.
type ChannelReader interface {
	GetByID(ctx context.Context, id string) (*models.Channel, error)
}

// DeliveryPlannerService derives delivery intent from the enabled action rules.
//
// It only decides; it never sends. Sending is the worker's job, so intake stays
// fast and a slow or unreachable destination cannot delay a submission.
type DeliveryPlannerService struct {
	rules    ActionRuleLister
	channels ChannelReader
	now      func() int64
}

// NewDeliveryPlannerService builds the planner over the rule and channel stores.
func NewDeliveryPlannerService(rules ActionRuleLister, channels ChannelReader) *DeliveryPlannerService {
	return &DeliveryPlannerService{
		rules:    rules,
		channels: channels,
		now:      func() int64 { return time.Now().UTC().UnixMilli() },
	}
}

// Plan returns one delivery row per enabled action rule that matches the event.
//
// Every matching rule produces its own row, so two rules pointing at two
// destinations both get notified. A rule whose channel is missing or disabled
// produces no row and logs the reason: an operator who switched a destination off
// does not want a dead row for every event, but the skip must never be silent.
//
// A rule read failure is returned rather than swallowed. Planning against a
// partial rule set would route an event to fewer channels than configured, and a
// missing notification is exactly the failure this service exists to prevent.
func (s *DeliveryPlannerService) Plan(ctx context.Context, event *models.Event) ([]models.Delivery, error) {
	if event == nil {
		return nil, nil
	}

	rules, err := s.rules.ListEnabled(ctx)
	if err != nil {
		return nil, fmt.Errorf("list enabled action rules: %w", err)
	}

	now := s.now()
	planned := make([]models.Delivery, 0, len(rules))
	for index := range rules {
		rule := &rules[index]
		if !rule.Matches(event) {
			continue
		}

		channel, err := s.channels.GetByID(ctx, rule.ChannelID)
		if err != nil {
			utils.Warn("action rule matched but its channel is unavailable, skipping delivery", map[string]any{
				"event_id":    event.ID,
				"rule_id":     rule.ID,
				"channel_id":  rule.ChannelID,
				"intake_path": event.IntakePath,
				"error":       err.Error(),
			})
			continue
		}
		if !channel.Enabled {
			utils.Warn("action rule matched but its channel is disabled, skipping delivery", map[string]any{
				"event_id":    event.ID,
				"rule_id":     rule.ID,
				"channel_id":  rule.ChannelID,
				"intake_path": event.IntakePath,
			})
			continue
		}

		planned = append(planned, models.Delivery{
			ID:           models.NewDeliveryID(),
			EventID:      event.ID,
			ActionRuleID: rule.ID,
			ChannelID:    rule.ChannelID,
			Status:       models.DeliveryStatusPending,
			Attempts:     0,
			LastError:    "",
			CreateAtMs:   now,
			UpdateAtMs:   now,
		})
	}
	return planned, nil
}

// attachDeliveries plans the delivery intent of an event and stores it on the
// record.
//
// The rows are attached before the event is written, so the repository commits the
// event, its labels, and its delivery intent in one transaction. Planning after
// the write would leave a window where a stored event has no delivery row, and
// that window is a silently lost action.
//
// A planner failure follows the same policy as a failed write: fail-closed refuses
// the submission, because an event that should have notified someone and did not
// is worse than a failure the caller can retry. The permissive mode stores the
// event without delivery rows and logs the degradation.
//
// A nil planner means no action rules are configured; the event is stored without
// delivery intent. Production always supplies one.
func attachDeliveries(ctx context.Context, planner DeliveryPlanner, event *models.Event, failClosed bool) error {
	if planner == nil {
		return nil
	}

	planned, err := planner.Plan(ctx, event)
	if err != nil {
		if failClosed {
			utils.Error("delivery planning failed, refusing submission", map[string]any{
				"event_id":    event.ID,
				"source":      event.Source,
				"intake_path": event.IntakePath,
				"error":       err.Error(),
			})
			return fmt.Errorf("plan event deliveries: %w", err)
		}

		utils.Warn("delivery planning failed, storing event without delivery intent", map[string]any{
			"event_id":    event.ID,
			"source":      event.Source,
			"intake_path": event.IntakePath,
			"error":       err.Error(),
		})
		return nil
	}

	event.Deliveries = planned
	return nil
}
