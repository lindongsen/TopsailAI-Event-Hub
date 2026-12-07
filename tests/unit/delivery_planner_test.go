package unit

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/models"
	"event_hub/src/repositories"
	"event_hub/src/services"
)

// fakeActionRuleLister is a controllable ActionRuleLister.
type fakeActionRuleLister struct {
	rules []models.ActionRule
	err   error
}

// ListEnabled returns the configured rules or error.
func (f *fakeActionRuleLister) ListEnabled(_ context.Context) ([]models.ActionRule, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rules, nil
}

// fakeChannelReader is a controllable ChannelReader.
type fakeChannelReader struct {
	channels map[string]*models.Channel
	err      error
}

// GetByID returns the configured channel or error.
func (f *fakeChannelReader) GetByID(_ context.Context, id string) (*models.Channel, error) {
	if f.err != nil {
		return nil, f.err
	}
	channel, ok := f.channels[id]
	if !ok {
		return nil, repositories.ErrChannelNotFound
	}
	return channel, nil
}

// actionRule builds an enabled rule routing to a channel.
func actionRule(id, channelID string, conditions ...models.Condition) models.ActionRule {
	return models.ActionRule{
		ID:         id,
		Name:       id,
		Enabled:    true,
		Priority:   10,
		Conditions: conditions,
		ChannelID:  channelID,
	}
}

// enabledChannel builds an enabled webhook channel.
func enabledChannel(id string) *models.Channel {
	return &models.Channel{
		ID:      id,
		Name:    id,
		Kind:    models.ChannelKindWebhook,
		Config:  map[string]string{models.ChannelConfigURL: "https://example.com/hook"},
		Enabled: true,
	}
}

// plannedEvent is an event with a label, used to prove label routing works.
func plannedEvent() *models.Event {
	return &models.Event{
		ID:         "evt_plan",
		Source:     "app-a",
		Type:       "risk.op",
		IntakePath: "direct",
		Labels:     []models.Label{{Key: "risk", Value: "high"}},
	}
}

// TestPlanCreatesOneRowPerMatchingRule proves two matching rules produce two
// delivery rows, so two destinations both get notified.
func TestPlanCreatesOneRowPerMatchingRule(t *testing.T) {
	planner := services.NewDeliveryPlannerService(
		&fakeActionRuleLister{rules: []models.ActionRule{
			actionRule("arule_1", "chan_1", models.Condition{Field: "source", Operator: "eq", Value: "app-a"}),
			actionRule("arule_2", "chan_2", models.Condition{Field: "type", Operator: "eq", Value: "risk.op"}),
		}},
		&fakeChannelReader{channels: map[string]*models.Channel{
			"chan_1": enabledChannel("chan_1"),
			"chan_2": enabledChannel("chan_2"),
		}},
	)

	planned, err := planner.Plan(context.Background(), plannedEvent())

	require.NoError(t, err)
	require.Len(t, planned, 2)
	assert.Equal(t, "chan_1", planned[0].ChannelID)
	assert.Equal(t, "chan_2", planned[1].ChannelID)
	for _, delivery := range planned {
		assert.Equal(t, models.DeliveryStatusPending, delivery.Status)
		assert.Equal(t, 0, delivery.Attempts)
		assert.Equal(t, "evt_plan", delivery.EventID)
	}
}

// TestPlanSkipsNonMatchingRule proves a rule whose conditions do not match
// produces no row, so an unrelated event does not notify a destination.
func TestPlanSkipsNonMatchingRule(t *testing.T) {
	planner := services.NewDeliveryPlannerService(
		&fakeActionRuleLister{rules: []models.ActionRule{
			actionRule("arule_1", "chan_1", models.Condition{Field: "source", Operator: "eq", Value: "app-b"}),
		}},
		&fakeChannelReader{channels: map[string]*models.Channel{"chan_1": enabledChannel("chan_1")}},
	)

	planned, err := planner.Plan(context.Background(), plannedEvent())

	require.NoError(t, err)
	assert.Empty(t, planned)
}

// TestPlanRoutesOnLabel proves an action rule can route on a label, which is what
// makes "high risk goes to channel A" a configuration change.
func TestPlanRoutesOnLabel(t *testing.T) {
	planner := services.NewDeliveryPlannerService(
		&fakeActionRuleLister{rules: []models.ActionRule{
			actionRule("arule_high", "chan_high", models.Condition{Field: "label.risk", Operator: "eq", Value: "high"}),
			actionRule("arule_low", "chan_low", models.Condition{Field: "label.risk", Operator: "eq", Value: "low"}),
		}},
		&fakeChannelReader{channels: map[string]*models.Channel{
			"chan_high": enabledChannel("chan_high"),
			"chan_low":  enabledChannel("chan_low"),
		}},
	)

	planned, err := planner.Plan(context.Background(), plannedEvent())

	require.NoError(t, err)
	require.Len(t, planned, 1)
	assert.Equal(t, "chan_high", planned[0].ChannelID)
}

// TestPlanSkipsRuleWithMissingChannel proves a rule pointing at a channel that no
// longer exists produces no row instead of a delivery that can never succeed.
func TestPlanSkipsRuleWithMissingChannel(t *testing.T) {
	planner := services.NewDeliveryPlannerService(
		&fakeActionRuleLister{rules: []models.ActionRule{
			actionRule("arule_1", "chan_gone", models.Condition{Field: "source", Operator: "eq", Value: "app-a"}),
		}},
		&fakeChannelReader{channels: map[string]*models.Channel{}},
	)

	planned, err := planner.Plan(context.Background(), plannedEvent())

	require.NoError(t, err)
	assert.Empty(t, planned)
}

// TestPlanSkipsDisabledChannel proves a disabled channel produces no row, because
// an operator who switched a destination off does not want a dead row per event.
func TestPlanSkipsDisabledChannel(t *testing.T) {
	disabled := enabledChannel("chan_off")
	disabled.Enabled = false

	planner := services.NewDeliveryPlannerService(
		&fakeActionRuleLister{rules: []models.ActionRule{
			actionRule("arule_1", "chan_off", models.Condition{Field: "source", Operator: "eq", Value: "app-a"}),
		}},
		&fakeChannelReader{channels: map[string]*models.Channel{"chan_off": disabled}},
	)

	planned, err := planner.Plan(context.Background(), plannedEvent())

	require.NoError(t, err)
	assert.Empty(t, planned)
}

// TestPlanReturnsRuleReadFailure proves a rule read failure is returned rather
// than swallowed, because planning against a partial rule set would route an event
// to fewer channels than configured.
func TestPlanReturnsRuleReadFailure(t *testing.T) {
	planner := services.NewDeliveryPlannerService(
		&fakeActionRuleLister{err: errors.New("database down")},
		&fakeChannelReader{channels: map[string]*models.Channel{}},
	)

	planned, err := planner.Plan(context.Background(), plannedEvent())

	require.Error(t, err)
	assert.Nil(t, planned)
	assert.Contains(t, err.Error(), "database down")
}

// TestPlanHandlesNilEvent proves a nil event produces no rows instead of panicking.
func TestPlanHandlesNilEvent(t *testing.T) {
	planner := services.NewDeliveryPlannerService(
		&fakeActionRuleLister{rules: []models.ActionRule{}},
		&fakeChannelReader{channels: map[string]*models.Channel{}},
	)

	planned, err := planner.Plan(context.Background(), nil)

	require.NoError(t, err)
	assert.Empty(t, planned)
}

// TestPlanProducesNoRowsWithoutRules proves an event with no matching rule yields
// no delivery row, which is the A23 condition: absence of rows, not a status.
func TestPlanProducesNoRowsWithoutRules(t *testing.T) {
	planner := services.NewDeliveryPlannerService(
		&fakeActionRuleLister{rules: []models.ActionRule{}},
		&fakeChannelReader{channels: map[string]*models.Channel{}},
	)

	planned, err := planner.Plan(context.Background(), plannedEvent())

	require.NoError(t, err)
	assert.Empty(t, planned)
}
