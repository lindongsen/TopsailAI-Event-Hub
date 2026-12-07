package unit

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/models"
)

// newLabelRule builds an enabled rule with the given priority and labels.
func newLabelRule(priority int, labels map[string]string) *models.LabelRule {
	return &models.LabelRule{
		ID:       "lrule_test",
		Name:     "test rule",
		Enabled:  true,
		Priority: priority,
		Conditions: []models.Condition{
			{Field: models.FieldType, Operator: models.OperatorEquals, Value: "auth.login"},
		},
		Labels: labels,
	}
}

// newEvent builds a stored event with the given type and payload.
func newEvent(eventType, data string) *models.Event {
	return &models.Event{
		ID:         "evt_test",
		Source:     "app-auth",
		Type:       eventType,
		IntakePath: models.IntakePathDirect,
		Data:       data,
	}
}

func TestLabelRuleValidateAcceptsCompleteRule(t *testing.T) {
	rule := newLabelRule(10, map[string]string{"risk": "high"})
	assert.NoError(t, rule.Validate())
}

func TestLabelRuleValidateRejectsMissingName(t *testing.T) {
	rule := newLabelRule(10, map[string]string{"risk": "high"})
	rule.Name = "   "
	err := rule.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "name is required")
}

func TestLabelRuleValidateRejectsNoConditions(t *testing.T) {
	rule := newLabelRule(10, map[string]string{"risk": "high"})
	rule.Conditions = nil
	err := rule.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one condition is required")
}

func TestLabelRuleValidateRejectsNoLabels(t *testing.T) {
	rule := newLabelRule(10, nil)
	err := rule.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one label is required")
}

func TestLabelRuleValidateRejectsEmptyLabelKey(t *testing.T) {
	rule := newLabelRule(10, map[string]string{"  ": "high"})
	err := rule.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "label key must not be empty")
}

func TestLabelRuleValidateAcceptsEmptyLabelValue(t *testing.T) {
	// An empty value is a legitimate way to record that a label is present
	// without carrying a payload, so it must not be rejected.
	rule := newLabelRule(10, map[string]string{"reviewed": ""})
	assert.NoError(t, rule.Validate())
}

func TestLabelRuleValidateRejectsInvalidCondition(t *testing.T) {
	rule := newLabelRule(10, map[string]string{"risk": "high"})
	rule.Conditions = []models.Condition{
		{Field: "unknown", Operator: models.OperatorEquals, Value: "x"},
	}
	err := rule.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "condition 0")
}

func TestLabelRuleMatchesRequiresEveryCondition(t *testing.T) {
	rule := newLabelRule(10, map[string]string{"risk": "high"})
	rule.Conditions = append(rule.Conditions,
		models.Condition{Field: "data.result", Operator: models.OperatorEquals, Value: "fail"})

	assert.True(t, rule.Matches(newEvent("auth.login", `{"result":"fail"}`)))
	assert.False(t, rule.Matches(newEvent("auth.login", `{"result":"ok"}`)))
	assert.False(t, rule.Matches(newEvent("auth.logout", `{"result":"fail"}`)))
}

func TestLabelRuleMatchesIgnoresDisabledRule(t *testing.T) {
	rule := newLabelRule(10, map[string]string{"risk": "high"})
	rule.Enabled = false
	assert.False(t, rule.Matches(newEvent("auth.login", `{}`)))
}

func TestLabelRuleMatchesHandlesNilEvent(t *testing.T) {
	rule := newLabelRule(10, map[string]string{"risk": "high"})
	assert.False(t, rule.Matches(nil))
}

func TestLabelRuleMatchesReadsOriginFields(t *testing.T) {
	rule := newLabelRule(10, map[string]string{"origin": "payments"})
	rule.Conditions = []models.Condition{
		{Field: models.FieldSource, Operator: models.OperatorEquals, Value: "app-payments"},
	}
	event := newEvent("risk.delete", `{}`)
	event.Source = "app-payments"
	assert.True(t, rule.Matches(event))

	event.Source = "app-other"
	assert.False(t, rule.Matches(event))
}

func TestResolveLabelsAppliesMatchingRule(t *testing.T) {
	rules := []models.LabelRule{*newLabelRule(10, map[string]string{"risk": "high"})}
	resolved := models.ResolveLabels(rules, newEvent("auth.login", `{}`))
	assert.Equal(t, map[string]string{"risk": "high"}, resolved)
}

func TestResolveLabelsReturnsEmptyWhenNothingMatches(t *testing.T) {
	rules := []models.LabelRule{*newLabelRule(10, map[string]string{"risk": "high"})}
	resolved := models.ResolveLabels(rules, newEvent("other.event", `{}`))
	assert.Empty(t, resolved)
}

func TestResolveLabelsHigherPriorityWins(t *testing.T) {
	// Rules arrive ordered by priority descending, so the first assignment of a
	// key must win and a later rule must not overwrite it.
	high := newLabelRule(100, map[string]string{"risk": "critical"})
	low := newLabelRule(10, map[string]string{"risk": "low"})

	resolved := models.ResolveLabels([]models.LabelRule{*high, *low}, newEvent("auth.login", `{}`))
	assert.Equal(t, "critical", resolved["risk"])
}

func TestResolveLabelsIsDeterministic(t *testing.T) {
	high := newLabelRule(100, map[string]string{"risk": "critical", "team": "security"})
	low := newLabelRule(10, map[string]string{"risk": "low", "domain": "auth"})
	rules := []models.LabelRule{*high, *low}

	first := models.ResolveLabels(rules, newEvent("auth.login", `{}`))
	second := models.ResolveLabels(rules, newEvent("auth.login", `{}`))
	assert.Equal(t, first, second)
	assert.Equal(t, "critical", first["risk"])
	assert.Equal(t, "security", first["team"])
	assert.Equal(t, "auth", first["domain"])
}

func TestResolveLabelsSkipsDisabledRule(t *testing.T) {
	disabled := newLabelRule(100, map[string]string{"risk": "critical"})
	disabled.Enabled = false
	enabled := newLabelRule(10, map[string]string{"risk": "low"})

	resolved := models.ResolveLabels([]models.LabelRule{*disabled, *enabled}, newEvent("auth.login", `{}`))
	assert.Equal(t, "low", resolved["risk"])
}

func TestResolveLabelsHandlesNilEvent(t *testing.T) {
	rules := []models.LabelRule{*newLabelRule(10, map[string]string{"risk": "high"})}
	assert.Empty(t, models.ResolveLabels(rules, nil))
}

func TestResolveLabelsSupportsArbitraryKeys(t *testing.T) {
	// The vocabulary belongs to the operator, so a key the service has never
	// seen must work without a code change.
	rule := newLabelRule(10, map[string]string{"biz_domain": "settlement"})
	resolved := models.ResolveLabels([]models.LabelRule{*rule}, newEvent("auth.login", `{}`))
	assert.Equal(t, "settlement", resolved["biz_domain"])
}

func TestSortedLabelsIsStable(t *testing.T) {
	labels := map[string]string{"risk": "high", "biz_domain": "settlement", "team": "security"}
	first := models.SortedLabels(labels)
	second := models.SortedLabels(labels)

	assert.Equal(t, first, second)
	require.Len(t, first, 3)
	assert.Equal(t, "biz_domain", first[0].Key)
	assert.Equal(t, "risk", first[1].Key)
	assert.Equal(t, "team", first[2].Key)
}

func TestSortedLabelsHandlesEmptySet(t *testing.T) {
	assert.Empty(t, models.SortedLabels(map[string]string{}))
}

func TestNewLabelRuleIDIsPrefixedAndUnique(t *testing.T) {
	first := models.NewLabelRuleID()
	second := models.NewLabelRuleID()

	assert.Contains(t, first, "lrule_")
	assert.NotEqual(t, first, second)
}

func TestLabelRuleJSONRoundTrip(t *testing.T) {
	rule := newLabelRule(10, map[string]string{"risk": "high"})
	encoded, err := json.Marshal(rule)
	require.NoError(t, err)

	var decoded models.LabelRule
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	assert.Equal(t, rule.Labels, decoded.Labels)
	assert.Equal(t, rule.Conditions, decoded.Conditions)
}
