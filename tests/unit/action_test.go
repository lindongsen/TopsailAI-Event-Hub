package unit

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/models"
)

// actionEvent builds a stored event carrying the given labels, so action rule
// matching can be exercised without a database.
func actionEvent(labels map[string]string) *models.Event {
	ordered := make([]models.Label, 0, len(labels))
	for key, value := range labels {
		ordered = append(ordered, models.Label{Key: key, Value: value})
	}
	return &models.Event{
		ID:         "evt_action_test",
		Source:     "app-payments",
		Type:       "risk.delete",
		IntakePath: models.IntakePathDirect,
		Data:       `{"actor":"svc","amount":500}`,
		Labels:     ordered,
	}
}

// TestChannelValidateChecksShapeOnly proves the model rejects only what every
// kind has in common: a name and a kind.
//
// The kind-specific rules belong to the adaptor that owns the kind, so a channel
// of a kind the service has never heard of is still shaped like a channel. That
// is what lets a deployment add a kind without a code change.
func TestChannelValidateChecksShapeOnly(t *testing.T) {
	cases := []struct {
		name    string
		channel models.Channel
		wantErr string
	}{
		{
			name:    "missing name",
			channel: models.Channel{Kind: models.ChannelKindWebhook, Config: map[string]string{"url": "https://example.test/hook"}},
			wantErr: "name is required",
		},
		{
			name:    "missing kind",
			channel: models.Channel{Name: "hook", Config: map[string]string{"url": "https://example.test/hook"}},
			wantErr: "kind is required",
		},
		{
			name:    "blank kind",
			channel: models.Channel{Name: "hook", Kind: "   "},
			wantErr: "kind is required",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := testCase.channel.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), testCase.wantErr)
		})
	}
}

// TestChannelValidateAcceptsAnyKind proves a kind the service does not know is
// still a valid channel shape.
//
// Whether an adaptor exists for the kind is a deployment question, answered by
// the router at channel create and update, not a model question.
func TestChannelValidateAcceptsAnyKind(t *testing.T) {
	cases := []models.Channel{
		{
			Name:   "risk hook",
			Kind:   models.ChannelKindWebhook,
			Config: map[string]string{"url": "https://example.test/hook"},
		},
		{
			Name:   "operator desk",
			Kind:   models.ChannelKindLocalNotify,
			Config: map[string]string{"notifier": "desktop"},
		},
		{
			Name:   "future kind",
			Kind:   "pagerduty",
			Config: map[string]string{"routing_key": "abc"},
		},
	}

	for _, channel := range cases {
		t.Run(channel.Kind, func(t *testing.T) {
			require.NoError(t, channel.Validate())
		})
	}
}

// TestActionRuleValidateRejectsUnusableRule proves a rule that could not be
// evaluated or that names no destination is refused.
func TestActionRuleValidateRejectsUnusableRule(t *testing.T) {
	valid := func() *models.ActionRule {
		return &models.ActionRule{
			Name:      "high risk",
			Enabled:   true,
			ChannelID: "chan_1",
			Conditions: []models.Condition{
				{Field: models.LabelPrefix + "risk", Operator: models.OperatorEquals, Value: "high"},
			},
		}
	}

	t.Run("missing name", func(t *testing.T) {
		rule := valid()
		rule.Name = "  "
		err := rule.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "name is required")
	})

	t.Run("no conditions", func(t *testing.T) {
		rule := valid()
		rule.Conditions = nil
		err := rule.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "at least one condition is required")
	})

	t.Run("missing channel", func(t *testing.T) {
		rule := valid()
		rule.ChannelID = ""
		err := rule.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "channel_id is required")
	})

	t.Run("label scope accepted", func(t *testing.T) {
		require.NoError(t, valid().Validate())
	})
}

// TestActionRuleValidateRejectsLabelScopeInOtherRules proves the label scope is
// available only to an action rule, so a signal rule and a label rule cannot store
// a condition that could never be true.
func TestActionRuleValidateRejectsLabelScopeInOtherRules(t *testing.T) {
	condition := models.Condition{
		Field:    models.LabelPrefix + "risk",
		Operator: models.OperatorEquals,
		Value:    "high",
	}

	signalRule := &models.SignalRule{
		Name:       "promote",
		Enabled:    true,
		Conditions: []models.Condition{condition},
	}
	err := signalRule.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not available to this rule type")

	labelRule := &models.LabelRule{
		Name:       "classify",
		Enabled:    true,
		Conditions: []models.Condition{condition},
		Labels:     map[string]string{"risk": "high"},
	}
	err = labelRule.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not available to this rule type")
}

// TestActionRuleMatchesOnLabels proves an action rule routes on classification, so
// a high-risk event and a low-risk event reach different rules.
func TestActionRuleMatchesOnLabels(t *testing.T) {
	highRule := &models.ActionRule{
		Name:      "high risk",
		Enabled:   true,
		ChannelID: "chan_high",
		Conditions: []models.Condition{
			{Field: models.LabelPrefix + "risk", Operator: models.OperatorEquals, Value: "high"},
		},
	}
	lowRule := &models.ActionRule{
		Name:      "low risk",
		Enabled:   true,
		ChannelID: "chan_low",
		Conditions: []models.Condition{
			{Field: models.LabelPrefix + "risk", Operator: models.OperatorEquals, Value: "low"},
		},
	}

	high := actionEvent(map[string]string{"risk": "high"})
	low := actionEvent(map[string]string{"risk": "low"})

	assert.True(t, highRule.Matches(high))
	assert.False(t, highRule.Matches(low))
	assert.True(t, lowRule.Matches(low))
	assert.False(t, lowRule.Matches(high))
}

// TestActionRuleMatchesRequiresEveryCondition proves conditions combine with AND.
func TestActionRuleMatchesRequiresEveryCondition(t *testing.T) {
	rule := &models.ActionRule{
		Name:      "high risk deletion",
		Enabled:   true,
		ChannelID: "chan_high",
		Conditions: []models.Condition{
			{Field: models.LabelPrefix + "risk", Operator: models.OperatorEquals, Value: "high"},
			{Field: models.FieldType, Operator: models.OperatorEquals, Value: "risk.delete"},
		},
	}

	assert.True(t, rule.Matches(actionEvent(map[string]string{"risk": "high"})))

	otherType := actionEvent(map[string]string{"risk": "high"})
	otherType.Type = "risk.read"
	assert.False(t, rule.Matches(otherType))
}

// TestActionRuleMatchesDisabledNeverMatches proves a disabled rule is inert.
func TestActionRuleMatchesDisabledNeverMatches(t *testing.T) {
	rule := &models.ActionRule{
		Name:      "high risk",
		Enabled:   false,
		ChannelID: "chan_high",
		Conditions: []models.Condition{
			{Field: models.LabelPrefix + "risk", Operator: models.OperatorEquals, Value: "high"},
		},
	}
	assert.False(t, rule.Matches(actionEvent(map[string]string{"risk": "high"})))
}

// TestActionRuleMatchesMissingLabel proves a rule on an absent label does not
// match, so an unclassified event is not routed by accident.
func TestActionRuleMatchesMissingLabel(t *testing.T) {
	rule := &models.ActionRule{
		Name:      "high risk",
		Enabled:   true,
		ChannelID: "chan_high",
		Conditions: []models.Condition{
			{Field: models.LabelPrefix + "risk", Operator: models.OperatorEquals, Value: "high"},
		},
	}
	assert.False(t, rule.Matches(actionEvent(map[string]string{"team": "core"})))
	assert.False(t, rule.Matches(nil))
}

// TestActionRuleMatchesLabelExists proves the exists operator reports label
// presence, including a label whose value is empty.
func TestActionRuleMatchesLabelExists(t *testing.T) {
	rule := &models.ActionRule{
		Name:      "any classification",
		Enabled:   true,
		ChannelID: "chan_any",
		Conditions: []models.Condition{
			{Field: models.LabelPrefix + "risk", Operator: models.OperatorExists},
		},
	}

	assert.True(t, rule.Matches(actionEvent(map[string]string{"risk": ""})))
	assert.False(t, rule.Matches(actionEvent(map[string]string{"team": "core"})))
}

// TestActionRuleMatchesPayloadCondition proves an action rule can still match on
// the payload, so routing is not limited to labels.
func TestActionRuleMatchesPayloadCondition(t *testing.T) {
	rule := &models.ActionRule{
		Name:      "large amount",
		Enabled:   true,
		ChannelID: "chan_high",
		Conditions: []models.Condition{
			{Field: models.DataPrefix + "amount", Operator: models.OperatorEquals, Value: "500"},
		},
	}
	assert.True(t, rule.Matches(actionEvent(map[string]string{"risk": "high"})))
}

// TestActionRuleJSONShape proves the stored rule serialises with the documented
// field names, so the API contract and the model cannot drift.
func TestActionRuleJSONShape(t *testing.T) {
	rule := models.ActionRule{
		ID:        "arule_1",
		Name:      "high risk",
		Enabled:   true,
		Priority:  10,
		ChannelID: "chan_1",
		Conditions: []models.Condition{
			{Field: models.LabelPrefix + "risk", Operator: models.OperatorEquals, Value: "high"},
		},
	}

	encoded, err := json.Marshal(rule)
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	for _, field := range []string{"rule_id", "name", "enabled", "priority", "conditions", "channel_id"} {
		assert.Contains(t, decoded, field)
	}
}

// TestChannelJSONShape proves the stored channel serialises with the documented
// field names.
func TestChannelJSONShape(t *testing.T) {
	channel := models.Channel{
		ID:     "chan_1",
		Name:   "risk hook",
		Kind:   models.ChannelKindWebhook,
		Config: map[string]string{"url": "https://example.test/hook"},
	}

	encoded, err := json.Marshal(channel)
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	for _, field := range []string{"channel_id", "name", "kind", "config", "enabled"} {
		assert.Contains(t, decoded, field)
	}
}

// TestNewActionIdentifiersArePrefixed proves the generated identifiers carry a
// type prefix, so the three rule types stay distinguishable in a log line.
func TestNewActionIdentifiersArePrefixed(t *testing.T) {
	assert.Contains(t, models.NewChannelID(), "chan_")
	assert.Contains(t, models.NewActionRuleID(), "arule_")
	assert.NotEqual(t, models.NewChannelID(), models.NewChannelID())
}
