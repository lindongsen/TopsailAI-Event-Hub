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

// fakeLabelRuleStore is an in-memory label rule store.
type fakeLabelRuleStore struct {
	rules      map[string]*models.LabelRule
	insertErr  error
	updateErr  error
	deleteErr  error
	getErr     error
	listErr    error
	enabledErr error
}

// newFakeLabelRuleStore builds an empty store.
func newFakeLabelRuleStore() *fakeLabelRuleStore {
	return &fakeLabelRuleStore{rules: make(map[string]*models.LabelRule)}
}

// Insert records a rule.
func (f *fakeLabelRuleStore) Insert(_ context.Context, rule *models.LabelRule) error {
	if f.insertErr != nil {
		return f.insertErr
	}
	copied := *rule
	f.rules[rule.ID] = &copied
	return nil
}

// Update replaces a stored rule.
func (f *fakeLabelRuleStore) Update(_ context.Context, rule *models.LabelRule) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.rules[rule.ID]; !ok {
		return repositories.ErrLabelRuleNotFound
	}
	copied := *rule
	f.rules[rule.ID] = &copied
	return nil
}

// Delete removes a stored rule.
func (f *fakeLabelRuleStore) Delete(_ context.Context, id string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	if _, ok := f.rules[id]; !ok {
		return repositories.ErrLabelRuleNotFound
	}
	delete(f.rules, id)
	return nil
}

// GetByID returns one stored rule.
func (f *fakeLabelRuleStore) GetByID(_ context.Context, id string) (*models.LabelRule, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	rule, ok := f.rules[id]
	if !ok {
		return nil, repositories.ErrLabelRuleNotFound
	}
	copied := *rule
	return &copied, nil
}

// List returns every stored rule.
func (f *fakeLabelRuleStore) List(_ context.Context) ([]models.LabelRule, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.sorted(), nil
}

// ListEnabled returns only enabled rules.
func (f *fakeLabelRuleStore) ListEnabled(_ context.Context) ([]models.LabelRule, error) {
	if f.enabledErr != nil {
		return nil, f.enabledErr
	}
	all := f.sorted()
	enabled := make([]models.LabelRule, 0, len(all))
	for _, rule := range all {
		if rule.Enabled {
			enabled = append(enabled, rule)
		}
	}
	return enabled, nil
}

// sorted returns the rules ordered by priority descending, mirroring the SQL.
func (f *fakeLabelRuleStore) sorted() []models.LabelRule {
	rules := make([]models.LabelRule, 0, len(f.rules))
	for _, rule := range f.rules {
		rules = append(rules, *rule)
	}
	for i := 0; i < len(rules); i++ {
		for j := i + 1; j < len(rules); j++ {
			if rules[j].Priority > rules[i].Priority {
				rules[i], rules[j] = rules[j], rules[i]
			}
		}
	}
	return rules
}

// validLabelRuleBody returns a JSON rule body that passes validation.
func validLabelRuleBody() []byte {
	return []byte(`{
		"name": "high risk login",
		"priority": 10,
		"conditions": [{"field":"type","operator":"eq","value":"auth.login"}],
		"labels": {"risk":"high"}
	}`)
}

func TestCreateLabelRuleStoresRule(t *testing.T) {
	store := newFakeLabelRuleStore()
	service := services.NewLabelService(store)

	rule, err := service.CreateRule(context.Background(), validLabelRuleBody())
	require.NoError(t, err)

	assert.Contains(t, rule.ID, "lrule_")
	assert.Equal(t, "high risk login", rule.Name)
	assert.True(t, rule.Enabled, "an omitted enabled field must default to true")
	assert.Equal(t, 10, rule.Priority)
	assert.Equal(t, "high", rule.Labels["risk"])
	assert.NotZero(t, rule.CreateAtMs)
	assert.Equal(t, rule.CreateAtMs, rule.UpdateAtMs)
	assert.Len(t, store.rules, 1)
}

func TestCreateLabelRuleHonoursExplicitDisabled(t *testing.T) {
	store := newFakeLabelRuleStore()
	service := services.NewLabelService(store)

	body := []byte(`{
		"name": "off",
		"enabled": false,
		"conditions": [{"field":"type","operator":"eq","value":"x"}],
		"labels": {"a":"b"}
	}`)
	rule, err := service.CreateRule(context.Background(), body)
	require.NoError(t, err)
	assert.False(t, rule.Enabled, "an explicit false must not be replaced by the default")
}

func TestCreateLabelRuleRejectsInvalidBody(t *testing.T) {
	service := services.NewLabelService(newFakeLabelRuleStore())

	_, err := service.CreateRule(context.Background(), []byte(`not json`))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrMalformedLabelRuleBody))
	assert.Contains(t, err.Error(), "not valid JSON")
}

// TestCreateLabelRuleNamesTheFieldWithTheWrongType proves a well-formed object
// with one wrong field type is reported as a field problem.
//
// The body is a JSON object, so telling the caller to fix the body shape sends
// them to rewrite something that is already correct. The message must name the
// field and the kind it expects.
func TestCreateLabelRuleNamesTheFieldWithTheWrongType(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		field string
	}{
		{
			name:  "labels sent as string",
			body:  `{"name":"p","labels":"risk=high","conditions":[]}`,
			field: "labels",
		},
		{
			name:  "labels sent as array",
			body:  `{"name":"p","labels":["risk=high"],"conditions":[]}`,
			field: "labels",
		},
		{
			name:  "priority sent as string",
			body:  `{"name":"p","priority":"high","conditions":[],"labels":{"a":"b"}}`,
			field: "priority",
		},
		{
			name:  "enabled sent as string",
			body:  `{"name":"p","enabled":"yes","conditions":[],"labels":{"a":"b"}}`,
			field: "enabled",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			service := services.NewLabelService(newFakeLabelRuleStore())

			_, err := service.CreateRule(context.Background(), []byte(testCase.body))
			require.Error(t, err)
			assert.True(t, errors.Is(err, services.ErrMalformedLabelRuleBody),
				"a field type error stays a request-format error")
			assert.Contains(t, err.Error(), testCase.field,
				"the message must name the offending field")
			assert.NotContains(t, err.Error(), "body must be a JSON object",
				"the body is an object, so the message must not claim otherwise")
		})
	}
}

// TestCreateLabelRuleRejectsNonObjectBody proves a body that is not an object is
// still reported as a body-shape problem.
func TestCreateLabelRuleRejectsNonObjectBody(t *testing.T) {
	service := services.NewLabelService(newFakeLabelRuleStore())

	_, err := service.CreateRule(context.Background(), []byte(`[]`))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrMalformedLabelRuleBody))
	assert.Contains(t, err.Error(), "body must be a JSON object")
}

func TestCreateLabelRuleRejectsMissingLabels(t *testing.T) {
	service := services.NewLabelService(newFakeLabelRuleStore())

	body := []byte(`{
		"name": "no labels",
		"conditions": [{"field":"type","operator":"eq","value":"x"}]
	}`)
	_, err := service.CreateRule(context.Background(), body)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one label is required")
}

func TestCreateLabelRulePropagatesStoreFailure(t *testing.T) {
	store := newFakeLabelRuleStore()
	store.insertErr = errors.New("insert failed")
	service := services.NewLabelService(store)

	_, err := service.CreateRule(context.Background(), validLabelRuleBody())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "insert failed")
}

func TestUpdateLabelRulePreservesIdentityAndCreation(t *testing.T) {
	store := newFakeLabelRuleStore()
	service := services.NewLabelService(store)

	created, err := service.CreateRule(context.Background(), validLabelRuleBody())
	require.NoError(t, err)

	body := []byte(`{
		"name": "renamed",
		"priority": 20,
		"conditions": [{"field":"type","operator":"eq","value":"auth.logout"}],
		"labels": {"risk":"low"}
	}`)
	updated, err := service.UpdateRule(context.Background(), created.ID, body)
	require.NoError(t, err)

	assert.Equal(t, created.ID, updated.ID)
	assert.Equal(t, created.CreateAtMs, updated.CreateAtMs)
	assert.Equal(t, "renamed", updated.Name)
	assert.Equal(t, 20, updated.Priority)
	assert.Equal(t, "low", updated.Labels["risk"])
}

func TestUpdateLabelRuleRejectsMissingRule(t *testing.T) {
	service := services.NewLabelService(newFakeLabelRuleStore())

	_, err := service.UpdateRule(context.Background(), "lrule_missing", validLabelRuleBody())
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrLabelRuleNotFound))
}

func TestUpdateLabelRuleRejectsInvalidBody(t *testing.T) {
	store := newFakeLabelRuleStore()
	service := services.NewLabelService(store)

	created, err := service.CreateRule(context.Background(), validLabelRuleBody())
	require.NoError(t, err)

	_, err = service.UpdateRule(context.Background(), created.ID, []byte(`{"name":""}`))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrInvalidLabelRule))
}

func TestDeleteLabelRuleViaServiceRemovesRule(t *testing.T) {
	store := newFakeLabelRuleStore()
	service := services.NewLabelService(store)

	created, err := service.CreateRule(context.Background(), validLabelRuleBody())
	require.NoError(t, err)

	require.NoError(t, service.DeleteRule(context.Background(), created.ID))
	assert.Empty(t, store.rules)

	err = service.DeleteRule(context.Background(), created.ID)
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrLabelRuleNotFound))
}

func TestGetLabelRuleReturnsStoredRule(t *testing.T) {
	store := newFakeLabelRuleStore()
	service := services.NewLabelService(store)

	created, err := service.CreateRule(context.Background(), validLabelRuleBody())
	require.NoError(t, err)

	found, err := service.GetRule(context.Background(), created.ID)
	require.NoError(t, err)
	assert.Equal(t, created.ID, found.ID)
	assert.Equal(t, created.Labels, found.Labels)
}

func TestGetLabelRuleRejectsMissingRule(t *testing.T) {
	service := services.NewLabelService(newFakeLabelRuleStore())

	_, err := service.GetRule(context.Background(), "lrule_missing")
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrLabelRuleNotFound))
}

func TestListLabelRulesIncludesDisabledRules(t *testing.T) {
	store := newFakeLabelRuleStore()
	service := services.NewLabelService(store)

	_, err := service.CreateRule(context.Background(), validLabelRuleBody())
	require.NoError(t, err)

	disabledBody := []byte(`{
		"name": "off",
		"enabled": false,
		"conditions": [{"field":"type","operator":"eq","value":"x"}],
		"labels": {"a":"b"}
	}`)
	_, err = service.CreateRule(context.Background(), disabledBody)
	require.NoError(t, err)

	rules, err := service.ListRules(context.Background())
	require.NoError(t, err)
	assert.Len(t, rules, 2, "a disabled rule must stay visible so its existence is not forgotten")
}

func TestResolveReturnsLabelsForMatchingEvent(t *testing.T) {
	store := newFakeLabelRuleStore()
	service := services.NewLabelService(store)

	_, err := service.CreateRule(context.Background(), validLabelRuleBody())
	require.NoError(t, err)

	labels, err := service.Resolve(context.Background(), newEvent("auth.login", `{}`))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"risk": "high"}, labels)
}

func TestResolveReturnsEmptyForUnmatchedEvent(t *testing.T) {
	store := newFakeLabelRuleStore()
	service := services.NewLabelService(store)

	_, err := service.CreateRule(context.Background(), validLabelRuleBody())
	require.NoError(t, err)

	labels, err := service.Resolve(context.Background(), newEvent("other.event", `{}`))
	require.NoError(t, err)
	assert.Empty(t, labels)
}

func TestResolvePropagatesStoreFailure(t *testing.T) {
	// A partial rule set would silently misclassify the event, so a read failure
	// must surface instead of producing labels from whatever was readable.
	store := newFakeLabelRuleStore()
	store.enabledErr = errors.New("read failed")
	service := services.NewLabelService(store)

	_, err := service.Resolve(context.Background(), newEvent("auth.login", `{}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read failed")
}

func TestResolveAppliesPriorityAcrossStoredRules(t *testing.T) {
	store := newFakeLabelRuleStore()
	service := services.NewLabelService(store)

	highBody := []byte(`{
		"name": "high",
		"priority": 100,
		"conditions": [{"field":"type","operator":"eq","value":"auth.login"}],
		"labels": {"risk":"critical"}
	}`)
	lowBody := []byte(`{
		"name": "low",
		"priority": 10,
		"conditions": [{"field":"type","operator":"eq","value":"auth.login"}],
		"labels": {"risk":"low"}
	}`)
	_, err := service.CreateRule(context.Background(), highBody)
	require.NoError(t, err)
	_, err = service.CreateRule(context.Background(), lowBody)
	require.NoError(t, err)

	labels, err := service.Resolve(context.Background(), newEvent("auth.login", `{}`))
	require.NoError(t, err)
	assert.Equal(t, "critical", labels["risk"])
}
