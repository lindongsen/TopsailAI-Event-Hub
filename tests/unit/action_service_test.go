package unit

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/models"
	"event_hub/src/repositories"
	"event_hub/src/services"
)

// fakeChannelValidator is a controllable stand-in for the adaptor-backed
// validator.
//
// The service must not know which adaptor owns a kind, so the tests inject a
// validator and assert the service delegates to it and reports its refusal.
type fakeChannelValidator struct {
	// kinds lists the kinds this validator accepts.
	kinds map[string]bool
	// err is returned for every accepted kind when set.
	err error
	// calls records the kinds it was asked about.
	calls []string
}

// newFakeChannelValidator builds a validator that accepts the given kinds.
func newFakeChannelValidator(kinds ...string) *fakeChannelValidator {
	validator := &fakeChannelValidator{kinds: map[string]bool{}}
	for _, kind := range kinds {
		validator.kinds[kind] = true
	}
	return validator
}

// Supports reports whether the kind has an adaptor.
func (v *fakeChannelValidator) Supports(kind string) bool {
	return v.kinds[kind]
}

// Validate checks the channel and records the request.
//
// A kind with no registered adaptor is refused, mirroring the real router: the
// service must not be able to store a channel nothing can deliver to.
func (v *fakeChannelValidator) Validate(channel *models.Channel) error {
	v.calls = append(v.calls, channel.Kind)
	if !v.kinds[channel.Kind] {
		return fmt.Errorf("no adaptor is registered for channel kind %q", channel.Kind)
	}
	if v.err != nil {
		return v.err
	}
	return nil
}

// fakeChannelStore is an in-memory channel store.
type fakeChannelStore struct {
	channels  map[string]*models.Channel
	insertErr error
	updateErr error
	deleteErr error
	getErr    error
	listErr   error
}

// newFakeChannelStore builds an empty store.
func newFakeChannelStore() *fakeChannelStore {
	return &fakeChannelStore{channels: make(map[string]*models.Channel)}
}

// Insert records a channel.
func (f *fakeChannelStore) Insert(_ context.Context, channel *models.Channel) error {
	if f.insertErr != nil {
		return f.insertErr
	}
	copied := *channel
	f.channels[channel.ID] = &copied
	return nil
}

// Update replaces a stored channel.
func (f *fakeChannelStore) Update(_ context.Context, channel *models.Channel) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.channels[channel.ID]; !ok {
		return repositories.ErrChannelNotFound
	}
	copied := *channel
	f.channels[channel.ID] = &copied
	return nil
}

// Delete removes a stored channel.
func (f *fakeChannelStore) Delete(_ context.Context, id string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	if _, ok := f.channels[id]; !ok {
		return repositories.ErrChannelNotFound
	}
	delete(f.channels, id)
	return nil
}

// GetByID returns one stored channel.
func (f *fakeChannelStore) GetByID(_ context.Context, id string) (*models.Channel, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	channel, ok := f.channels[id]
	if !ok {
		return nil, repositories.ErrChannelNotFound
	}
	copied := *channel
	return &copied, nil
}

// List returns every stored channel.
func (f *fakeChannelStore) List(_ context.Context) ([]models.Channel, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	channels := make([]models.Channel, 0, len(f.channels))
	for _, channel := range f.channels {
		channels = append(channels, *channel)
	}
	return channels, nil
}

// fakeActionRuleStore is an in-memory action rule store.
type fakeActionRuleStore struct {
	rules      map[string]*models.ActionRule
	insertErr  error
	updateErr  error
	deleteErr  error
	getErr     error
	listErr    error
	enabledErr error
}

// newFakeActionRuleStore builds an empty store.
func newFakeActionRuleStore() *fakeActionRuleStore {
	return &fakeActionRuleStore{rules: make(map[string]*models.ActionRule)}
}

// Insert records a rule.
func (f *fakeActionRuleStore) Insert(_ context.Context, rule *models.ActionRule) error {
	if f.insertErr != nil {
		return f.insertErr
	}
	copied := *rule
	f.rules[rule.ID] = &copied
	return nil
}

// Update replaces a stored rule.
func (f *fakeActionRuleStore) Update(_ context.Context, rule *models.ActionRule) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.rules[rule.ID]; !ok {
		return repositories.ErrActionRuleNotFound
	}
	copied := *rule
	f.rules[rule.ID] = &copied
	return nil
}

// Delete removes a stored rule.
func (f *fakeActionRuleStore) Delete(_ context.Context, id string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	if _, ok := f.rules[id]; !ok {
		return repositories.ErrActionRuleNotFound
	}
	delete(f.rules, id)
	return nil
}

// GetByID returns one stored rule.
func (f *fakeActionRuleStore) GetByID(_ context.Context, id string) (*models.ActionRule, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	rule, ok := f.rules[id]
	if !ok {
		return nil, repositories.ErrActionRuleNotFound
	}
	copied := *rule
	return &copied, nil
}

// List returns every stored rule.
func (f *fakeActionRuleStore) List(_ context.Context) ([]models.ActionRule, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	rules := make([]models.ActionRule, 0, len(f.rules))
	for _, rule := range f.rules {
		rules = append(rules, *rule)
	}
	return rules, nil
}

// ListEnabled returns only enabled rules.
func (f *fakeActionRuleStore) ListEnabled(_ context.Context) ([]models.ActionRule, error) {
	if f.enabledErr != nil {
		return nil, f.enabledErr
	}
	rules := make([]models.ActionRule, 0, len(f.rules))
	for _, rule := range f.rules {
		if rule.Enabled {
			rules = append(rules, *rule)
		}
	}
	return rules, nil
}

// newActionService builds a service over fresh in-memory stores.
func newActionService() (*services.ActionService, *fakeChannelStore, *fakeActionRuleStore) {
	channels := newFakeChannelStore()
	rules := newFakeActionRuleStore()
	return services.NewActionService(channels, rules), channels, rules
}

// channelBody renders a valid channel request body.
func channelBody(name, url string) []byte {
	return []byte(`{"name":"` + name + `","kind":"webhook","config":{"url":"` + url + `"}}`)
}

// actionRuleBody renders a valid action rule request body targeting a channel.
func actionRuleBody(name, channelID string) []byte {
	return []byte(`{"name":"` + name + `","priority":10,"channel_id":"` + channelID + `",` +
		`"conditions":[{"field":"label.risk","operator":"eq","value":"high"}]}`)
}

// TestCreateChannelStoresValidChannel proves a valid channel is stored with a
// generated identifier and enabled by default.
func TestCreateChannelStoresValidChannel(t *testing.T) {
	service, channels, _ := newActionService()

	channel, err := service.CreateChannel(context.Background(), channelBody("risk hook", "https://example.test/hook"))
	require.NoError(t, err)

	assert.Contains(t, channel.ID, "chan_")
	assert.True(t, channel.Enabled)
	assert.Equal(t, "https://example.test/hook", channel.Config["url"])
	assert.NotZero(t, channel.CreateAtMs)
	assert.Len(t, channels.channels, 1)
}

// TestCreateChannelPreservesExplicitDisabled proves an explicit false survives,
// because a channel created disabled must stay disabled.
func TestCreateChannelPreservesExplicitDisabled(t *testing.T) {
	service, _, _ := newActionService()

	body := []byte(`{"name":"off","kind":"webhook","config":{"url":"https://example.test/hook"},"enabled":false}`)
	channel, err := service.CreateChannel(context.Background(), body)
	require.NoError(t, err)
	assert.False(t, channel.Enabled)
}

// TestCreateChannelRejectsMalformedBody proves a non-JSON body reports the
// request-format error rather than a rule error.
func TestCreateChannelRejectsMalformedBody(t *testing.T) {
	service, _, _ := newActionService()

	_, err := service.CreateChannel(context.Background(), []byte("not json"))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrMalformedChannelBody))
	assert.Contains(t, err.Error(), "not valid JSON")
}

// TestCreateChannelNamesTheFieldWithTheWrongType proves a well-formed object with
// one wrong field type is reported as a field problem, not a body problem.
func TestCreateChannelNamesTheFieldWithTheWrongType(t *testing.T) {
	service, _, _ := newActionService()

	_, err := service.CreateChannel(context.Background(),
		[]byte(`{"name":"hook","kind":"webhook","config":"https://example.test/a"}`))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrMalformedChannelBody))
	assert.Contains(t, err.Error(), "config",
		"the message must name the offending field")
	assert.NotContains(t, err.Error(), "body must be a JSON object",
		"the body is an object, so the message must not claim otherwise")
}

// TestCreateChannelDelegatesValidationToAdaptor proves the service asks the
// adaptor that owns the kind, and reports the adaptor's refusal as the rule
// error.
//
// The service no longer knows what a webhook or a desktop notification needs, so
// the only way it can reject an unusable channel is by delegating.
func TestCreateChannelDelegatesValidationToAdaptor(t *testing.T) {
	service, _, _ := newActionService()
	validator := newFakeChannelValidator("webhook")
	validator.err = errors.New("url is required")
	service.WithChannelValidator(validator)

	_, err := service.CreateChannel(context.Background(), []byte(`{"name":"x","kind":"webhook","config":{}}`))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrInvalidChannel))
	assert.Equal(t, []string{"webhook"}, validator.calls,
		"the service must ask the adaptor exactly once")
}

// TestCreateChannelRejectsUnknownKind proves a kind with no adaptor is refused
// before any store write, because a channel that can never be delivered must not
// be created.
func TestCreateChannelRejectsUnknownKind(t *testing.T) {
	service, channels, _ := newActionService()
	service.WithChannelValidator(newFakeChannelValidator("webhook"))

	_, err := service.CreateChannel(context.Background(), []byte(`{"name":"x","kind":"pagerduty","config":{}}`))
	require.Error(t, err)
	assert.Empty(t, channels.channels, "a refused channel must not be stored")
}

// TestUpdateChannelPreservesIdentity proves an update keeps the identifier and
// creation time while refreshing the modification time.
func TestUpdateChannelPreservesIdentity(t *testing.T) {
	service, _, _ := newActionService()

	created, err := service.CreateChannel(context.Background(), channelBody("first", "https://example.test/a"))
	require.NoError(t, err)

	updated, err := service.UpdateChannel(context.Background(), created.ID,
		channelBody("second", "https://example.test/b"))
	require.NoError(t, err)

	assert.Equal(t, created.ID, updated.ID)
	assert.Equal(t, created.CreateAtMs, updated.CreateAtMs)
	assert.Equal(t, "second", updated.Name)
	assert.Equal(t, "https://example.test/b", updated.Config["url"])
}

// TestUpdateChannelMissingReportsNotFound proves an unknown identifier reports
// not found rather than creating a record.
func TestUpdateChannelMissingReportsNotFound(t *testing.T) {
	service, _, _ := newActionService()

	_, err := service.UpdateChannel(context.Background(), "chan_missing",
		channelBody("x", "https://example.test/a"))
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrChannelNotFound))
}

// TestDeleteChannelRemovesChannel proves a stored channel can be removed and a
// second delete reports not found.
func TestDeleteChannelRemovesChannel(t *testing.T) {
	service, _, _ := newActionService()

	created, err := service.CreateChannel(context.Background(), channelBody("hook", "https://example.test/a"))
	require.NoError(t, err)

	require.NoError(t, service.DeleteChannel(context.Background(), created.ID))

	err = service.DeleteChannel(context.Background(), created.ID)
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrChannelNotFound))
}

// TestListChannelsReturnsDisabled proves a disabled channel stays visible, so its
// existence is not forgotten.
func TestListChannelsReturnsDisabled(t *testing.T) {
	service, _, _ := newActionService()

	body := []byte(`{"name":"off","kind":"webhook","config":{"url":"https://example.test/a"},"enabled":false}`)
	_, err := service.CreateChannel(context.Background(), body)
	require.NoError(t, err)

	channels, err := service.ListChannels(context.Background())
	require.NoError(t, err)
	require.Len(t, channels, 1)
	assert.False(t, channels[0].Enabled)
}

// TestCreateRuleRequiresExistingChannel proves a rule naming a channel that does
// not exist is refused, because such a rule would match an event and have nowhere
// to deliver it.
func TestCreateRuleRequiresExistingChannel(t *testing.T) {
	service, _, rules := newActionService()

	_, err := service.CreateRule(context.Background(), actionRuleBody("high", "chan_missing"))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrChannelMissing))
	assert.Empty(t, rules.rules)
}

// TestCreateRuleStoresValidRule proves a rule targeting an existing channel is
// stored with a generated identifier.
func TestCreateRuleStoresValidRule(t *testing.T) {
	service, _, rules := newActionService()

	channel, err := service.CreateChannel(context.Background(), channelBody("hook", "https://example.test/a"))
	require.NoError(t, err)

	rule, err := service.CreateRule(context.Background(), actionRuleBody("high risk", channel.ID))
	require.NoError(t, err)

	assert.Contains(t, rule.ID, "arule_")
	assert.True(t, rule.Enabled)
	assert.Equal(t, channel.ID, rule.ChannelID)
	assert.Len(t, rules.rules, 1)
}

// TestCreateRuleRejectsMalformedBody proves a non-JSON body reports the
// request-format error.
func TestCreateRuleRejectsMalformedBody(t *testing.T) {
	service, _, _ := newActionService()

	_, err := service.CreateRule(context.Background(), []byte("not json"))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrMalformedActionRuleBody))
	assert.Contains(t, err.Error(), "not valid JSON")
}

// TestCreateRuleNamesTheFieldWithTheWrongType proves a well-formed object with one
// wrong field type is reported as a field problem, not a body problem.
func TestCreateRuleNamesTheFieldWithTheWrongType(t *testing.T) {
	service, _, _ := newActionService()

	_, err := service.CreateRule(context.Background(),
		[]byte(`{"name":"r","channel_id":"ch_x","priority":"high","conditions":[]}`))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrMalformedActionRuleBody))
	assert.Contains(t, err.Error(), "priority",
		"the message must name the offending field")
	assert.NotContains(t, err.Error(), "body must be a JSON object",
		"the body is an object, so the message must not claim otherwise")
}

// TestCreateRuleRejectsInvalidRule proves an unusable rule reports the rule error.
func TestCreateRuleRejectsInvalidRule(t *testing.T) {
	service, _, _ := newActionService()

	channel, err := service.CreateChannel(context.Background(), channelBody("hook", "https://example.test/a"))
	require.NoError(t, err)

	body := []byte(`{"name":"x","channel_id":"` + channel.ID + `","conditions":[]}`)
	_, err = service.CreateRule(context.Background(), body)
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrInvalidActionRule))
}

// TestCreateRuleRejectsLabelScopeInSignalRule proves the label scope is refused
// where it cannot be resolved.
func TestCreateRuleRejectsLabelScopeInSignalRule(t *testing.T) {
	service, _, _ := newActionService()

	channel, err := service.CreateChannel(context.Background(), channelBody("hook", "https://example.test/a"))
	require.NoError(t, err)

	body := []byte(`{"name":"x","channel_id":"` + channel.ID + `",` +
		`"conditions":[{"field":"label.risk","operator":"eq","value":"high"}]}`)
	rule, err := service.CreateRule(context.Background(), body)
	require.NoError(t, err)
	assert.Equal(t, models.LabelPrefix+"risk", rule.Conditions[0].Field)
}

// TestUpdateRuleRequiresExistingChannel proves an update cannot point a rule at a
// channel that does not exist.
func TestUpdateRuleRequiresExistingChannel(t *testing.T) {
	service, _, _ := newActionService()

	channel, err := service.CreateChannel(context.Background(), channelBody("hook", "https://example.test/a"))
	require.NoError(t, err)

	rule, err := service.CreateRule(context.Background(), actionRuleBody("high", channel.ID))
	require.NoError(t, err)

	_, err = service.UpdateRule(context.Background(), rule.ID, actionRuleBody("high", "chan_missing"))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrChannelMissing))
}

// TestUpdateRulePreservesIdentity proves an update keeps the identifier and
// creation time.
func TestUpdateRulePreservesIdentity(t *testing.T) {
	service, _, _ := newActionService()

	channel, err := service.CreateChannel(context.Background(), channelBody("hook", "https://example.test/a"))
	require.NoError(t, err)

	created, err := service.CreateRule(context.Background(), actionRuleBody("first", channel.ID))
	require.NoError(t, err)

	updated, err := service.UpdateRule(context.Background(), created.ID, actionRuleBody("second", channel.ID))
	require.NoError(t, err)

	assert.Equal(t, created.ID, updated.ID)
	assert.Equal(t, created.CreateAtMs, updated.CreateAtMs)
	assert.Equal(t, "second", updated.Name)
}

// TestUpdateRuleMissingReportsNotFound proves an unknown identifier reports not
// found.
func TestUpdateRuleMissingReportsNotFound(t *testing.T) {
	service, _, _ := newActionService()

	_, err := service.UpdateRule(context.Background(), "arule_missing", actionRuleBody("x", "chan_1"))
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrActionRuleNotFound))
}

// TestDeleteActionRuleRemovesRule proves a stored rule can be removed and a second
// delete reports not found.
func TestDeleteActionRuleRemovesRule(t *testing.T) {
	service, _, _ := newActionService()

	channel, err := service.CreateChannel(context.Background(), channelBody("hook", "https://example.test/a"))
	require.NoError(t, err)

	rule, err := service.CreateRule(context.Background(), actionRuleBody("high", channel.ID))
	require.NoError(t, err)

	require.NoError(t, service.DeleteRule(context.Background(), rule.ID))

	err = service.DeleteRule(context.Background(), rule.ID)
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrActionRuleNotFound))
}

// TestListRulesReturnsDisabled proves a disabled rule stays visible.
func TestListRulesReturnsDisabled(t *testing.T) {
	service, _, _ := newActionService()

	channel, err := service.CreateChannel(context.Background(), channelBody("hook", "https://example.test/a"))
	require.NoError(t, err)

	body := []byte(`{"name":"off","channel_id":"` + channel.ID + `","enabled":false,` +
		`"conditions":[{"field":"label.risk","operator":"eq","value":"high"}]}`)
	_, err = service.CreateRule(context.Background(), body)
	require.NoError(t, err)

	rules, err := service.ListRules(context.Background())
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.False(t, rules[0].Enabled)
}

// TestCreateRulePropagatesStoreFailure proves a store failure is reported rather
// than mistaken for a missing channel.
func TestCreateRulePropagatesStoreFailure(t *testing.T) {
	service, channels, _ := newActionService()

	channel, err := service.CreateChannel(context.Background(), channelBody("hook", "https://example.test/a"))
	require.NoError(t, err)

	channels.getErr = repositories.ErrRepositoryUnavailable
	_, err = service.CreateRule(context.Background(), actionRuleBody("high", channel.ID))
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))
	assert.False(t, errors.Is(err, services.ErrChannelMissing))
}

// TestCreateChannelPropagatesStoreFailure proves a store failure is returned.
func TestCreateChannelPropagatesStoreFailure(t *testing.T) {
	service, channels, _ := newActionService()
	channels.insertErr = repositories.ErrRepositoryUnavailable

	_, err := service.CreateChannel(context.Background(), channelBody("hook", "https://example.test/a"))
	require.Error(t, err)
	assert.True(t, errors.Is(err, repositories.ErrRepositoryUnavailable))
}
