package unit

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/models"
	"event_hub/src/services"
)

// fakeResolver is a controllable LabelResolver. It records the events it was
// asked about so a test can prove both intake paths reach the same seam.
type fakeResolver struct {
	labels    map[string]string
	err       error
	resolved  []models.Event
	callCount int
}

// Resolve records the event and returns the configured labels or error.
func (f *fakeResolver) Resolve(_ context.Context, event *models.Event) (map[string]string, error) {
	f.callCount++
	f.resolved = append(f.resolved, *event)
	if f.err != nil {
		return nil, f.err
	}
	return f.labels, nil
}

// TestSubmitAttachesResolvedLabels proves a directly submitted event carries the
// labels its rules produced.
func TestSubmitAttachesResolvedLabels(t *testing.T) {
	store := &fakeStore{}
	resolver := &fakeResolver{labels: map[string]string{"risk": "high"}}
	service := services.NewEventService(store, resolver, nil, true)

	result, err := service.Submit(context.Background(), []byte(validEventJSON))
	require.NoError(t, err)
	require.True(t, result.Created)

	require.Len(t, store.inserted, 1)
	require.Len(t, store.inserted[0].Labels, 1)
	assert.Equal(t, models.Label{Key: "risk", Value: "high"}, store.inserted[0].Labels[0])
}

// TestSubmitWithoutMatchingRuleStoresUnlabelledEvent proves an event that matches
// no label rule is stored normally with no labels, rather than rejected.
func TestSubmitWithoutMatchingRuleStoresUnlabelledEvent(t *testing.T) {
	store := &fakeStore{}
	resolver := &fakeResolver{labels: map[string]string{}}
	service := services.NewEventService(store, resolver, nil, true)

	result, err := service.Submit(context.Background(), []byte(validEventJSON))
	require.NoError(t, err)
	require.True(t, result.Created)

	require.Len(t, store.inserted, 1)
	assert.Empty(t, store.inserted[0].Labels)
}

// TestSubmitWithoutResolverStoresUnlabelledEvent proves a service built without a
// resolver still stores events, so a deployment with no label rules works.
func TestSubmitWithoutResolverStoresUnlabelledEvent(t *testing.T) {
	store := &fakeStore{}
	service := services.NewEventService(store, nil, nil, true)

	result, err := service.Submit(context.Background(), []byte(validEventJSON))
	require.NoError(t, err)
	require.True(t, result.Created)
	require.Len(t, store.inserted, 1)
	assert.Empty(t, store.inserted[0].Labels)
}

// TestSubmitFailClosedRefusesOnLabelResolutionFailure proves the fail-closed
// policy refuses a submission whose labels cannot be resolved, so an unlabelled
// audit record is never stored silently.
func TestSubmitFailClosedRefusesOnLabelResolutionFailure(t *testing.T) {
	store := &fakeStore{}
	resolver := &fakeResolver{err: errors.New("rule store down")}
	service := services.NewEventService(store, resolver, nil, true)

	_, err := service.Submit(context.Background(), []byte(validEventJSON))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "resolve event labels")
	assert.Empty(t, store.inserted, "a refused submission must not reach the store")
}

// TestSubmitPermissiveStoresUnlabelledOnLabelResolutionFailure proves the
// permissive policy still stores the event, without labels, and reports success
// honestly.
func TestSubmitPermissiveStoresUnlabelledOnLabelResolutionFailure(t *testing.T) {
	store := &fakeStore{}
	resolver := &fakeResolver{err: errors.New("rule store down")}
	service := services.NewEventService(store, resolver, nil, false)

	result, err := service.Submit(context.Background(), []byte(validEventJSON))
	require.NoError(t, err)
	require.True(t, result.Created)
	require.Len(t, store.inserted, 1)
	assert.Empty(t, store.inserted[0].Labels)
}

// TestSubmitLabelsAreSorted proves the stored label slice has a stable order, so
// two responses for the same event are comparable.
func TestSubmitLabelsAreSorted(t *testing.T) {
	store := &fakeStore{}
	resolver := &fakeResolver{labels: map[string]string{
		"risk":       "high",
		"biz_domain": "settlement",
		"severity":   "p1",
	}}
	service := services.NewEventService(store, resolver, nil, true)

	_, err := service.Submit(context.Background(), []byte(validEventJSON))
	require.NoError(t, err)

	require.Len(t, store.inserted, 1)
	labels := store.inserted[0].Labels
	require.Len(t, labels, 3)
	assert.Equal(t, "biz_domain", labels[0].Key)
	assert.Equal(t, "risk", labels[1].Key)
	assert.Equal(t, "severity", labels[2].Key)
}

// TestSignalSubmitAttachesResolvedLabels proves a signal-derived event is
// classified by the same seam as a directly submitted event.
func TestSignalSubmitAttachesResolvedLabels(t *testing.T) {
	rules := &fakeRuleStore{enabledList: []models.SignalRule{matchingRule("rule_attach", 10)}}
	store := &fakeStore{}
	resolver := &fakeResolver{labels: map[string]string{"risk": "high"}}
	service := services.NewSignalService(rules, store, resolver, nil, true)

	result, err := service.Submit(context.Background(), []byte(validSignalJSON))
	require.NoError(t, err)
	require.True(t, result.Matched)

	require.Len(t, store.inserted, 1)
	require.Len(t, store.inserted[0].Labels, 1)
	assert.Equal(t, models.Label{Key: "risk", Value: "high"}, store.inserted[0].Labels[0])
}

// TestBothIntakePathsUseTheSameResolver proves the two entry points reach one
// resolver instance, so a direct event and a signal-derived event with the same
// attributes cannot be classified differently.
func TestBothIntakePathsUseTheSameResolver(t *testing.T) {
	resolver := &fakeResolver{labels: map[string]string{"risk": "high"}}

	directStore := &fakeStore{}
	directService := services.NewEventService(directStore, resolver, nil, true)
	_, err := directService.Submit(context.Background(), []byte(validEventJSON))
	require.NoError(t, err)

	signalRules := &fakeRuleStore{enabledList: []models.SignalRule{matchingRule("rule_attach", 10)}}
	signalStore := &fakeStore{}
	signalService := services.NewSignalService(signalRules, signalStore, resolver, nil, true)
	_, err = signalService.Submit(context.Background(), []byte(validSignalJSON))
	require.NoError(t, err)

	// One resolver instance served both paths.
	assert.Equal(t, 2, resolver.callCount)
	require.Len(t, directStore.inserted, 1)
	require.Len(t, signalStore.inserted, 1)
	assert.Equal(t, directStore.inserted[0].Labels, signalStore.inserted[0].Labels,
		"both intake paths must produce the same labels for the same attributes")
}

// TestSignalSubmitFailClosedRefusesOnLabelResolutionFailure proves the signal
// path honours the same label policy as the direct path.
func TestSignalSubmitFailClosedRefusesOnLabelResolutionFailure(t *testing.T) {
	rules := &fakeRuleStore{enabledList: []models.SignalRule{matchingRule("rule_attach", 10)}}
	store := &fakeStore{}
	resolver := &fakeResolver{err: errors.New("rule store down")}
	service := services.NewSignalService(rules, store, resolver, nil, true)

	_, err := service.Submit(context.Background(), []byte(validSignalJSON))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "resolve event labels")
	assert.Empty(t, store.inserted)
}

// TestSignalSubmitWithoutResolverStoresUnlabelledEvent proves a signal path built
// without a resolver still promotes signals.
func TestSignalSubmitWithoutResolverStoresUnlabelledEvent(t *testing.T) {
	rules := &fakeRuleStore{enabledList: []models.SignalRule{matchingRule("rule_attach", 10)}}
	store := &fakeStore{}
	service := services.NewSignalService(rules, store, nil, nil, true)

	result, err := service.Submit(context.Background(), []byte(validSignalJSON))
	require.NoError(t, err)
	require.True(t, result.Matched)
	require.Len(t, store.inserted, 1)
	assert.Empty(t, store.inserted[0].Labels)
}
