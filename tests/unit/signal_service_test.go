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

// fakeRuleStore is a controllable SignalRuleStore. It keeps the rules the
// service asked it to persist so the tests can assert on the stored definition
// rather than on a database.
type fakeRuleStore struct {
	inserted    []models.SignalRule
	updated     []models.SignalRule
	deleted     []string
	insertErr   error
	updateErr   error
	deleteErr   error
	getErr      error
	getRule     *models.SignalRule
	listErr     error
	listRules   []models.SignalRule
	enabledErr  error
	enabledList []models.SignalRule
}

// Insert records the rule and reports the configured error.
func (f *fakeRuleStore) Insert(_ context.Context, rule *models.SignalRule) error {
	if f.insertErr != nil {
		return f.insertErr
	}
	f.inserted = append(f.inserted, *rule)
	return nil
}

// Update records the rule and reports the configured error.
func (f *fakeRuleStore) Update(_ context.Context, rule *models.SignalRule) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	f.updated = append(f.updated, *rule)
	return nil
}

// Delete records the identifier and reports the configured error.
func (f *fakeRuleStore) Delete(_ context.Context, id string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	f.deleted = append(f.deleted, id)
	return nil
}

// GetByID returns the configured rule or error.
func (f *fakeRuleStore) GetByID(_ context.Context, _ string) (*models.SignalRule, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.getRule, nil
}

// List returns the configured rules.
func (f *fakeRuleStore) List(_ context.Context) ([]models.SignalRule, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.listRules, nil
}

// ListEnabled returns the configured enabled rules in priority order.
func (f *fakeRuleStore) ListEnabled(_ context.Context) ([]models.SignalRule, error) {
	if f.enabledErr != nil {
		return nil, f.enabledErr
	}
	return f.enabledList, nil
}

// validSignalJSON is a complete producer signal.
const validSignalJSON = `{"id":"s1","source":"app-logs","type":"log.error","data":{"level":"error"}}`

// matchingRule is an enabled rule that matches validSignalJSON.
func matchingRule(id string, priority int) models.SignalRule {
	return models.SignalRule{
		ID:       id,
		Name:     "errors from app-logs",
		Enabled:  true,
		Priority: priority,
		Conditions: []models.Condition{
			{Field: models.FieldSource, Operator: models.OperatorEquals, Value: "app-logs"},
			{Field: models.FieldType, Operator: models.OperatorEquals, Value: "log.error"},
		},
	}
}

// TestSubmitPromotesMatchingSignal proves a matched signal becomes one stored
// event that records intake_path=signal and the rule that promoted it.
func TestSubmitPromotesMatchingSignal(t *testing.T) {
	rules := &fakeRuleStore{enabledList: []models.SignalRule{matchingRule("rule_a", 10)}}
	store := &fakeStore{}
	service := services.NewSignalService(rules, store, nil, nil, true)

	result, err := service.Submit(context.Background(), []byte(validSignalJSON))
	require.NoError(t, err)

	assert.True(t, result.Matched)
	assert.True(t, result.Created)
	assert.Equal(t, "rule_a", result.RuleID)
	assert.Equal(t, models.DeriveSignalID("app-logs", "s1"), result.SignalID)

	require.Len(t, store.inserted, 1)
	stored := store.inserted[0]
	assert.Equal(t, models.IntakePathSignal, stored.IntakePath)
	assert.Equal(t, "rule_a", stored.SignalRuleID)
	assert.Equal(t, "app-logs", stored.Source)
	assert.Equal(t, "log.error", stored.Type)
	assert.Equal(t, "s1", stored.CloudEventID)
	assert.Equal(t, models.DeriveSignalEventID("app-logs", "s1"), stored.ID)
	assert.Equal(t, result.EventID, stored.ID)
}

// TestSubmitWithoutMatchProducesNothing proves a signal that matches no rule is
// accepted but stores no event, so no later stage ever sees it.
func TestSubmitWithoutMatchProducesNothing(t *testing.T) {
	store := &fakeStore{}
	service := services.NewSignalService(&fakeRuleStore{}, store, nil, nil, true)

	result, err := service.Submit(context.Background(), []byte(validSignalJSON))
	require.NoError(t, err)

	assert.False(t, result.Matched)
	assert.False(t, result.Created)
	assert.Empty(t, result.EventID)
	assert.Empty(t, result.RuleID)
	assert.Equal(t, models.DeriveSignalID("app-logs", "s1"), result.SignalID)
	assert.Empty(t, store.inserted)
}

// TestSubmitSkipsDisabledRule proves a disabled rule never promotes a signal even
// when its conditions would match.
func TestSubmitSkipsDisabledRule(t *testing.T) {
	disabled := matchingRule("rule_off", 10)
	disabled.Enabled = false

	store := &fakeStore{}
	service := services.NewSignalService(&fakeRuleStore{enabledList: []models.SignalRule{disabled}}, store, nil, nil, true)

	result, err := service.Submit(context.Background(), []byte(validSignalJSON))
	require.NoError(t, err)

	assert.False(t, result.Matched)
	assert.Empty(t, store.inserted)
}

// TestSubmitUsesFirstMatchingRule proves the highest-priority rule wins and only
// one event is produced, because a signal is one occurrence.
func TestSubmitUsesFirstMatchingRule(t *testing.T) {
	rules := &fakeRuleStore{enabledList: []models.SignalRule{
		matchingRule("rule_high", 100),
		matchingRule("rule_low", 1),
	}}
	store := &fakeStore{}
	service := services.NewSignalService(rules, store, nil, nil, true)

	result, err := service.Submit(context.Background(), []byte(validSignalJSON))
	require.NoError(t, err)

	assert.Equal(t, "rule_high", result.RuleID)
	require.Len(t, store.inserted, 1)
	assert.Equal(t, "rule_high", store.inserted[0].SignalRuleID)
}

// TestSubmitSignalFailClosedRefusesOnWriteFailure proves the default policy
// reports a failure instead of pretending the promoted event was stored.
func TestSubmitSignalFailClosedRefusesOnWriteFailure(t *testing.T) {
	rules := &fakeRuleStore{enabledList: []models.SignalRule{matchingRule("rule_a", 10)}}
	store := &fakeStore{insertErr: errors.New("disk full")}
	service := services.NewSignalService(rules, store, nil, nil, true)

	_, err := service.Submit(context.Background(), []byte(validSignalJSON))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "disk full")
}

// TestSubmitPermissiveReportsNotCreated proves the non-default policy accepts the
// signal while reporting created=false, so the caller is never told the event was
// persisted when it was not.
func TestSubmitPermissiveReportsNotCreated(t *testing.T) {
	rules := &fakeRuleStore{enabledList: []models.SignalRule{matchingRule("rule_a", 10)}}
	store := &fakeStore{insertErr: errors.New("disk full")}
	service := services.NewSignalService(rules, store, nil, nil, false)

	result, err := service.Submit(context.Background(), []byte(validSignalJSON))
	require.NoError(t, err)

	assert.True(t, result.Matched)
	assert.False(t, result.Created)
	assert.NotEmpty(t, result.EventID)
	assert.Empty(t, store.inserted)
}

// TestSubmitRejectsInvalidSignal proves a missing attribute is named in the error.
func TestSubmitRejectsInvalidSignal(t *testing.T) {
	service := services.NewSignalService(&fakeRuleStore{}, &fakeStore{}, nil, nil, true)

	_, err := service.Submit(context.Background(), []byte(`{"id":"s1","source":"app-logs"}`))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrInvalidSignal))
	assert.Contains(t, err.Error(), "type")
}

// TestSubmitRejectsNonObjectBody proves a non-object body is a client error.
func TestSubmitRejectsNonObjectBody(t *testing.T) {
	service := services.NewSignalService(&fakeRuleStore{}, &fakeStore{}, nil, nil, true)

	_, err := service.Submit(context.Background(), []byte(`[]`))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrInvalidSignal))
	assert.Contains(t, err.Error(), "body must be a JSON object")
}

// TestSubmitSignalNamesTheFieldWithTheWrongType proves a well-formed object with
// one wrong field type is reported as a field problem rather than a body problem.
func TestSubmitSignalNamesTheFieldWithTheWrongType(t *testing.T) {
	service := services.NewSignalService(&fakeRuleStore{}, &fakeStore{}, nil, nil, true)

	_, err := service.Submit(context.Background(),
		[]byte(`{"id":42,"source":"app-logs","type":"t"}`))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrInvalidSignal))
	assert.Contains(t, err.Error(), "id",
		"the message must name the offending field")
	assert.NotContains(t, err.Error(), "body must be a JSON object",
		"the body is an object, so the message must not claim otherwise")
}

// TestSubmitPropagatesRuleListError proves a rule read failure is not swallowed.
func TestSubmitPropagatesRuleListError(t *testing.T) {
	rules := &fakeRuleStore{enabledErr: errors.New("connection reset")}
	service := services.NewSignalService(rules, &fakeStore{}, nil, nil, true)

	_, err := service.Submit(context.Background(), []byte(validSignalJSON))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection reset")
}

// TestCreateRuleDefaultsEnabled proves an omitted enabled field creates an
// enabled rule, because a rule that silently never fires is a trap.
func TestCreateRuleDefaultsEnabled(t *testing.T) {
	rules := &fakeRuleStore{}
	service := services.NewSignalService(rules, &fakeStore{}, nil, nil, true)

	body := `{"name":"errors","conditions":[{"field":"type","operator":"eq","value":"log.error"}]}`
	rule, err := service.CreateRule(context.Background(), []byte(body))
	require.NoError(t, err)

	assert.True(t, rule.Enabled)
	assert.NotEmpty(t, rule.ID)
	assert.Contains(t, rule.ID, "rule_")
	assert.Positive(t, rule.CreateAtMs)
	assert.Equal(t, rule.CreateAtMs, rule.UpdateAtMs)
	require.Len(t, rules.inserted, 1)
	assert.Equal(t, rule.ID, rules.inserted[0].ID)
}

// TestCreateRuleHonoursExplicitDisabled proves an explicit false is preserved
// rather than overwritten by the default.
func TestCreateRuleHonoursExplicitDisabled(t *testing.T) {
	service := services.NewSignalService(&fakeRuleStore{}, &fakeStore{}, nil, nil, true)

	body := `{"name":"errors","enabled":false,"conditions":[{"field":"type","operator":"eq","value":"log.error"}]}`
	rule, err := service.CreateRule(context.Background(), []byte(body))
	require.NoError(t, err)

	assert.False(t, rule.Enabled)
}

// TestCreateRuleRejectsEmptyConditions proves a rule that would promote every
// signal in the system is refused.
func TestCreateRuleRejectsEmptyConditions(t *testing.T) {
	service := services.NewSignalService(&fakeRuleStore{}, &fakeStore{}, nil, nil, true)

	_, err := service.CreateRule(context.Background(), []byte(`{"name":"everything"}`))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrInvalidRule))
	assert.Contains(t, err.Error(), "at least one condition")
}

// TestCreateRuleRejectsUnknownOperator proves the error names the allowed set so
// the caller can correct the rule without reading the source.
func TestCreateRuleRejectsUnknownOperator(t *testing.T) {
	service := services.NewSignalService(&fakeRuleStore{}, &fakeStore{}, nil, nil, true)

	body := `{"name":"errors","conditions":[{"field":"type","operator":"regex","value":"log.*"}]}`
	_, err := service.CreateRule(context.Background(), []byte(body))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrInvalidRule))
	assert.Contains(t, err.Error(), models.OperatorEquals)
	assert.Contains(t, err.Error(), models.OperatorExists)
}

// TestCreateRuleRejectsExistsWithValue proves a meaningless value is rejected
// rather than silently ignored.
func TestCreateRuleRejectsExistsWithValue(t *testing.T) {
	service := services.NewSignalService(&fakeRuleStore{}, &fakeStore{}, nil, nil, true)

	body := `{"name":"errors","conditions":[{"field":"data.level","operator":"exists","value":"error"}]}`
	_, err := service.CreateRule(context.Background(), []byte(body))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "value must be empty")
}

// TestCreateRuleRejectsNonObjectBody proves a non-object body is a client error.
func TestCreateRuleRejectsNonObjectBody(t *testing.T) {
	service := services.NewSignalService(&fakeRuleStore{}, &fakeStore{}, nil, nil, true)

	_, err := service.CreateRule(context.Background(), []byte(`"rule"`))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrInvalidRule))
}

// TestCreateRulePropagatesInsertError proves a write failure is not swallowed.
func TestCreateRulePropagatesInsertError(t *testing.T) {
	rules := &fakeRuleStore{insertErr: errors.New("disk full")}
	service := services.NewSignalService(rules, &fakeStore{}, nil, nil, true)

	body := `{"name":"errors","conditions":[{"field":"type","operator":"eq","value":"log.error"}]}`
	_, err := service.CreateRule(context.Background(), []byte(body))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "disk full")
}

// TestUpdateRulePreservesCreationTime proves an update keeps the original
// identifier and creation time, so the rule's age stays truthful.
func TestUpdateRulePreservesCreationTime(t *testing.T) {
	existing := matchingRule("rule_a", 10)
	existing.CreateAtMs = 1000
	existing.UpdateAtMs = 1000

	rules := &fakeRuleStore{getRule: &existing}
	service := services.NewSignalService(rules, &fakeStore{}, nil, nil, true)

	body := `{"name":"renamed","priority":50,"conditions":[{"field":"type","operator":"eq","value":"log.error"}]}`
	rule, err := service.UpdateRule(context.Background(), "rule_a", []byte(body))
	require.NoError(t, err)

	assert.Equal(t, "rule_a", rule.ID)
	assert.Equal(t, int64(1000), rule.CreateAtMs)
	assert.Greater(t, rule.UpdateAtMs, int64(1000))
	assert.Equal(t, "renamed", rule.Name)
	assert.Equal(t, 50, rule.Priority)
	require.Len(t, rules.updated, 1)
	assert.Equal(t, "rule_a", rules.updated[0].ID)
}

// TestUpdateRulePropagatesNotFound proves an unknown identifier is reported as
// not found instead of being created implicitly.
func TestUpdateRulePropagatesNotFound(t *testing.T) {
	rules := &fakeRuleStore{getErr: repositories.ErrSignalRuleNotFound}
	service := services.NewSignalService(rules, &fakeStore{}, nil, nil, true)

	body := `{"name":"renamed","conditions":[{"field":"type","operator":"eq","value":"log.error"}]}`
	_, err := service.UpdateRule(context.Background(), "rule_missing", []byte(body))
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrSignalRuleNotFound))
	assert.Empty(t, rules.updated)
}

// TestUpdateRuleRejectsInvalidBody proves validation happens before the write, so
// a rejected update leaves the stored rule untouched.
func TestUpdateRuleRejectsInvalidBody(t *testing.T) {
	existing := matchingRule("rule_a", 10)
	rules := &fakeRuleStore{getRule: &existing}
	service := services.NewSignalService(rules, &fakeStore{}, nil, nil, true)

	_, err := service.UpdateRule(context.Background(), "rule_a", []byte(`{"name":"empty"}`))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrInvalidRule))
	assert.Empty(t, rules.updated)
}

// TestUpdateRulePropagatesUpdateError proves a write failure is not swallowed.
func TestUpdateRulePropagatesUpdateError(t *testing.T) {
	existing := matchingRule("rule_a", 10)
	rules := &fakeRuleStore{getRule: &existing, updateErr: errors.New("disk full")}
	service := services.NewSignalService(rules, &fakeStore{}, nil, nil, true)

	body := `{"name":"renamed","conditions":[{"field":"type","operator":"eq","value":"log.error"}]}`
	_, err := service.UpdateRule(context.Background(), "rule_a", []byte(body))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "disk full")
}

// TestDeleteRulePropagatesError proves a delete failure is not swallowed.
func TestDeleteRulePropagatesError(t *testing.T) {
	rules := &fakeRuleStore{deleteErr: repositories.ErrSignalRuleNotFound}
	service := services.NewSignalService(rules, &fakeStore{}, nil, nil, true)

	err := service.DeleteRule(context.Background(), "rule_missing")
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrSignalRuleNotFound))
}

// TestDeleteRuleRemovesRule proves a successful delete reaches the store.
func TestDeleteRuleRemovesRule(t *testing.T) {
	rules := &fakeRuleStore{}
	service := services.NewSignalService(rules, &fakeStore{}, nil, nil, true)

	require.NoError(t, service.DeleteRule(context.Background(), "rule_a"))
	assert.Equal(t, []string{"rule_a"}, rules.deleted)
}

// TestGetRulePropagatesNotFound proves a missing rule is reported as not found.
func TestGetRulePropagatesNotFound(t *testing.T) {
	rules := &fakeRuleStore{getErr: repositories.ErrSignalRuleNotFound}
	service := services.NewSignalService(rules, &fakeStore{}, nil, nil, true)

	_, err := service.GetRule(context.Background(), "rule_missing")
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrSignalRuleNotFound))
}

// TestListRulesReturnsDisabledRules proves a disabled rule stays visible, because
// a rule nobody can see is a rule nobody remembers to re-enable.
func TestListRulesReturnsDisabledRules(t *testing.T) {
	disabled := matchingRule("rule_off", 10)
	disabled.Enabled = false

	rules := &fakeRuleStore{listRules: []models.SignalRule{matchingRule("rule_on", 20), disabled}}
	service := services.NewSignalService(rules, &fakeStore{}, nil, nil, true)

	list, err := service.ListRules(context.Background())
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "rule_on", list[0].ID)
	assert.False(t, list[1].Enabled)
}

// TestListRulesPropagatesStoreError proves a read failure is not swallowed.
func TestListRulesPropagatesStoreError(t *testing.T) {
	rules := &fakeRuleStore{listErr: errors.New("connection reset")}
	service := services.NewSignalService(rules, &fakeStore{}, nil, nil, true)

	_, err := service.ListRules(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection reset")
}
