package unit

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/models"
)

// newSignal builds a signal with the given type and payload for matching tests.
func newSignal(t *testing.T, source, eventType, data string) *models.Signal {
	t.Helper()
	signal := &models.Signal{ID: "sig-1", Source: source, Type: eventType}
	if data != "" {
		signal.Data = json.RawMessage(data)
	}
	return signal
}

// ruleWith wraps one condition in an enabled rule so the condition can be
// evaluated through the exported matching seam. Enabled must be set: a disabled
// rule never matches, which would make every condition probe silently false.
func ruleWith(condition models.Condition) *models.SignalRule {
	return &models.SignalRule{Name: "probe", Enabled: true, Conditions: []models.Condition{condition}}
}

// TestSignalValidateRequiresAttributes proves every required attribute is
// reported by name, so a producer learns which field is missing.
func TestSignalValidateRequiresAttributes(t *testing.T) {
	cases := []struct {
		name    string
		signal  models.Signal
		wantErr string
	}{
		{"missing id", models.Signal{Source: "s", Type: "t"}, "id is required"},
		{"blank id", models.Signal{ID: "   ", Source: "s", Type: "t"}, "id is required"},
		{"missing source", models.Signal{ID: "i", Type: "t"}, "source is required"},
		{"missing type", models.Signal{ID: "i", Source: "s"}, "type is required"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := testCase.signal.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), testCase.wantErr)
		})
	}
}

// TestSignalValidateAcceptsCompleteSignal proves a complete signal passes.
func TestSignalValidateAcceptsCompleteSignal(t *testing.T) {
	signal := newSignal(t, "app-logs", "log.error", `{"service":"payment"}`)
	assert.NoError(t, signal.Validate())
}

// TestConditionValidateRejectsUnusableCondition proves a stored rule is always
// executable: an unknown operator, a missing value, and a value on "exists" are
// all refused.
func TestConditionValidateRejectsUnusableCondition(t *testing.T) {
	cases := []struct {
		name      string
		condition models.Condition
		wantErr   string
	}{
		{"missing field", models.Condition{Operator: "eq", Value: "x"}, "field is required"},
		{"unknown operator", models.Condition{Field: "type", Operator: "regex", Value: "x"}, "operator must be one of"},
		{"missing value", models.Condition{Field: "type", Operator: "eq"}, "value is required"},
		{"exists with value", models.Condition{Field: "type", Operator: "exists", Value: "x"}, "value must be empty"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := testCase.condition.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), testCase.wantErr)
		})
	}
}

// TestConditionValidateAcceptsUsableCondition proves the supported operators
// pass validation with the value shape each one requires.
func TestConditionValidateAcceptsUsableCondition(t *testing.T) {
	cases := []models.Condition{
		{Field: "type", Operator: "eq", Value: "log.error"},
		{Field: "type", Operator: "ne", Value: "log.info"},
		{Field: "data.msg", Operator: "contains", Value: "failed"},
		{Field: "data.path", Operator: "prefix", Value: "/api"},
		{Field: "data.trace", Operator: "exists"},
	}

	for _, condition := range cases {
		t.Run(condition.Operator, func(t *testing.T) {
			assert.NoError(t, condition.Validate())
		})
	}
}

// TestConditionMatchesOperators proves each operator has the documented
// semantics against a real payload.
func TestConditionMatchesOperators(t *testing.T) {
	signal := newSignal(t, "app-logs", "log.error", `{"service":"payment","msg":"charge failed","path":"/api/pay"}`)

	cases := []struct {
		name      string
		condition models.Condition
		want      bool
	}{
		{"eq on type", models.Condition{Field: "type", Operator: "eq", Value: "log.error"}, true},
		{"eq mismatch", models.Condition{Field: "type", Operator: "eq", Value: "log.info"}, false},
		{"eq on source", models.Condition{Field: "source", Operator: "eq", Value: "app-logs"}, true},
		{"eq on data field", models.Condition{Field: "data.service", Operator: "eq", Value: "payment"}, true},
		{"ne different", models.Condition{Field: "type", Operator: "ne", Value: "log.info"}, true},
		{"ne same", models.Condition{Field: "type", Operator: "ne", Value: "log.error"}, false},
		{"contains hit", models.Condition{Field: "data.msg", Operator: "contains", Value: "failed"}, true},
		{"contains miss", models.Condition{Field: "data.msg", Operator: "contains", Value: "succeeded"}, false},
		{"prefix hit", models.Condition{Field: "data.path", Operator: "prefix", Value: "/api"}, true},
		{"prefix miss", models.Condition{Field: "data.path", Operator: "prefix", Value: "/admin"}, false},
		{"exists present", models.Condition{Field: "data.service", Operator: "exists"}, true},
		{"exists absent", models.Condition{Field: "data.missing", Operator: "exists"}, false},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.want, ruleWith(testCase.condition).Matches(signal))
		})
	}
}

// TestConditionNeOnMissingFieldIsFalse proves "ne" does not match a field the
// signal does not carry. Treating a missing field as an empty string would make
// "ne" match every signal that lacks the field, which is the opposite of what an
// operator writing "service != payment" expects.
func TestConditionNeOnMissingFieldIsFalse(t *testing.T) {
	signal := newSignal(t, "app-logs", "log.error", `{"service":"payment"}`)
	rule := ruleWith(models.Condition{Field: "data.region", Operator: "ne", Value: "eu"})

	assert.False(t, rule.Matches(signal))
}

// TestConditionMatchesNumericPayload proves a numeric payload value compares by
// its rendered form, so a rule can match a status code without a type cast.
func TestConditionMatchesNumericPayload(t *testing.T) {
	signal := newSignal(t, "app-logs", "log.error", `{"status":500,"ratio":0.5,"zero":0}`)

	assert.True(t, ruleWith(models.Condition{Field: "data.status", Operator: "eq", Value: "500"}).Matches(signal))
	assert.True(t, ruleWith(models.Condition{Field: "data.ratio", Operator: "eq", Value: "0.5"}).Matches(signal))
	assert.True(t, ruleWith(models.Condition{Field: "data.zero", Operator: "eq", Value: "0"}).Matches(signal))
}

// TestConditionMatchesBooleanPayload proves a boolean payload value compares by
// its rendered form.
func TestConditionMatchesBooleanPayload(t *testing.T) {
	signal := newSignal(t, "app-logs", "log.error", `{"retryable":true}`)

	assert.True(t, ruleWith(models.Condition{Field: "data.retryable", Operator: "eq", Value: "true"}).Matches(signal))
	assert.False(t, ruleWith(models.Condition{Field: "data.retryable", Operator: "eq", Value: "false"}).Matches(signal))
}

// TestConditionMatchesInvalidPayloadIsFalse proves a payload that is not a JSON
// object cannot satisfy a data condition instead of panicking.
func TestConditionMatchesInvalidPayloadIsFalse(t *testing.T) {
	signal := newSignal(t, "app-logs", "log.error", `"not-an-object"`)
	rule := ruleWith(models.Condition{Field: "data.service", Operator: "eq", Value: "payment"})

	assert.False(t, rule.Matches(signal))
}

// TestSignalRuleValidateRequiresConditions proves a rule that would promote
// every signal is refused.
func TestSignalRuleValidateRequiresConditions(t *testing.T) {
	rule := &models.SignalRule{Name: "everything", Conditions: nil}

	err := rule.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one condition is required")
}

// TestSignalRuleValidateRequiresName proves a rule without a name is refused.
func TestSignalRuleValidateRequiresName(t *testing.T) {
	rule := &models.SignalRule{
		Name:       "  ",
		Conditions: []models.Condition{{Field: "type", Operator: "eq", Value: "log.error"}},
	}

	err := rule.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "name is required")
}

// TestSignalRuleValidateRejectsBadCondition proves an invalid condition is
// reported with its index so the operator can find it.
func TestSignalRuleValidateRejectsBadCondition(t *testing.T) {
	rule := &models.SignalRule{
		Name: "bad",
		Conditions: []models.Condition{
			{Field: "type", Operator: "eq", Value: "log.error"},
			{Field: "data.x", Operator: "regex", Value: "y"},
		},
	}

	err := rule.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "condition 1")
}

// TestSignalRuleMatchesRequiresEveryCondition proves conditions combine with
// AND: one satisfied condition is not enough.
func TestSignalRuleMatchesRequiresEveryCondition(t *testing.T) {
	rule := &models.SignalRule{
		Name:    "payment errors",
		Enabled: true,
		Conditions: []models.Condition{
			{Field: "type", Operator: "eq", Value: "log.error"},
			{Field: "data.service", Operator: "eq", Value: "payment"},
		},
	}

	both := newSignal(t, "app-logs", "log.error", `{"service":"payment"}`)
	onlyType := newSignal(t, "app-logs", "log.error", `{"service":"search"}`)
	onlyService := newSignal(t, "app-logs", "log.info", `{"service":"payment"}`)

	assert.True(t, rule.Matches(both))
	assert.False(t, rule.Matches(onlyType))
	assert.False(t, rule.Matches(onlyService))
}

// TestDeriveSignalIDIsStable proves the same signal yields the same identifier,
// so a retried submission is recognisable.
func TestDeriveSignalIDIsStable(t *testing.T) {
	first := models.DeriveSignalID("app-logs", "sig-1")
	second := models.DeriveSignalID("app-logs", "sig-1")

	assert.Equal(t, first, second)
	assert.NotEqual(t, first, models.DeriveSignalID("app-logs", "sig-2"))
	assert.NotEqual(t, first, models.DeriveSignalID("app-risk", "sig-1"))
}

// TestDeriveSignalEventIDDiffersFromDirectEventID proves a signal and a direct
// submission carrying the same source and cloud event id produce different
// events. Without the intake path in the hash the two would collapse into one
// row and one of the two intake paths would be silently lost.
func TestDeriveSignalEventIDDiffersFromDirectEventID(t *testing.T) {
	fromSignal := models.DeriveSignalEventID("app-logs", "sig-1")
	fromDirect := models.DeriveEventID("app-logs", "sig-1")

	assert.NotEqual(t, fromSignal, fromDirect)
	assert.Equal(t, fromSignal, models.DeriveSignalEventID("app-logs", "sig-1"))
}

// TestNewRuleIDIsUnique proves two rules created in sequence get distinct ids.
func TestNewRuleIDIsUnique(t *testing.T) {
	first := models.NewRuleID()
	second := models.NewRuleID()

	assert.NotEmpty(t, first)
	assert.NotEqual(t, first, second)
}
