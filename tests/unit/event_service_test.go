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

// fakeStore is a controllable EventStore. It records what the service asked it
// to persist so the tests can assert on the stored record rather than on a
// database.
type fakeStore struct {
	inserted   []models.Event
	insertErr  error
	getErr     error
	getEvent   *models.Event
	listErr    error
	listItems  []models.Event
	listTotal  int64
	lastFilter models.ListFilter
	facets     *models.EventFacets
	facetsErr  error
}

// Insert records the event and reports the configured error.
func (f *fakeStore) Insert(_ context.Context, event *models.Event) (bool, error) {
	if f.insertErr != nil {
		return false, f.insertErr
	}
	for _, existing := range f.inserted {
		if existing.ID == event.ID {
			return false, nil
		}
	}
	f.inserted = append(f.inserted, *event)
	return true, nil
}

// GetByID returns the configured event or error.
func (f *fakeStore) GetByID(_ context.Context, _ string) (*models.Event, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.getEvent, nil
}

// List returns the configured page and records the filter it received, so a test
// can assert that the handler parsed the query parameters into the filter.
func (f *fakeStore) List(_ context.Context, filter models.ListFilter) ([]models.Event, int64, error) {
	f.lastFilter = filter
	if f.listErr != nil {
		return nil, 0, f.listErr
	}
	return f.listItems, f.listTotal, nil
}

// Facets returns the configured facets or error.
func (f *fakeStore) Facets(_ context.Context) (*models.EventFacets, error) {
	if f.facetsErr != nil {
		return nil, f.facetsErr
	}
	if f.facets == nil {
		return &models.EventFacets{Sources: []string{}, Types: []string{}, Labels: []models.Label{}}, nil
	}
	return f.facets, nil
}

// validEventJSON is a complete CloudEvents envelope.
const validEventJSON = `{"id":"e1","source":"app-a","specversion":"1.0","type":"risk.op","data":{"action":"delete"}}`

// TestSubmitStoresDirectOriginFields proves a directly submitted event records
// intake_path=direct and an empty signal_rule_id, so the entry point survives
// storage.
func TestSubmitStoresDirectOriginFields(t *testing.T) {
	store := &fakeStore{}
	service := services.NewEventService(store, nil, nil, true)

	result, err := service.Submit(context.Background(), []byte(validEventJSON))
	require.NoError(t, err)
	require.True(t, result.Created)

	require.Len(t, store.inserted, 1)
	stored := store.inserted[0]
	assert.Equal(t, models.IntakePathDirect, stored.IntakePath)
	assert.Equal(t, "", stored.SignalRuleID)
	assert.Equal(t, "app-a", stored.Source)
	assert.Equal(t, "risk.op", stored.Type)
	assert.Equal(t, "e1", stored.CloudEventID)
	assert.Equal(t, models.DeriveEventID("app-a", "e1"), stored.ID)
}

// TestSubmitIsIdempotent proves a repeated submission returns the same
// identifier and does not create a second record.
func TestSubmitIsIdempotent(t *testing.T) {
	store := &fakeStore{}
	service := services.NewEventService(store, nil, nil, true)

	first, err := service.Submit(context.Background(), []byte(validEventJSON))
	require.NoError(t, err)
	second, err := service.Submit(context.Background(), []byte(validEventJSON))
	require.NoError(t, err)

	assert.Equal(t, first.EventID, second.EventID)
	assert.True(t, first.Created)
	assert.False(t, second.Created)
	assert.Len(t, store.inserted, 1)
}

// TestSubmitRejectsMissingField proves a missing attribute is named in the error.
func TestSubmitRejectsMissingField(t *testing.T) {
	service := services.NewEventService(&fakeStore{}, nil, nil, true)

	_, err := service.Submit(context.Background(), []byte(`{"id":"e1","source":"app-a","type":"t"}`))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrInvalidEvent))
	assert.Contains(t, err.Error(), "specversion")
}

// TestSubmitFailClosedRefusesOnWriteFailure proves the default policy reports a
// failure instead of pretending the record was stored.
func TestSubmitFailClosedRefusesOnWriteFailure(t *testing.T) {
	store := &fakeStore{insertErr: errors.New("disk full")}
	service := services.NewEventService(store, nil, nil, true)

	_, err := service.Submit(context.Background(), []byte(validEventJSON))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "disk full")
}

// TestSubmitPermissiveAllowsOnWriteFailure proves the non-default policy returns
// an identifier while the loss is logged rather than silent.
func TestSubmitPermissiveAllowsOnWriteFailure(t *testing.T) {
	store := &fakeStore{insertErr: errors.New("disk full")}
	service := services.NewEventService(store, nil, nil, false)

	result, err := service.Submit(context.Background(), []byte(validEventJSON))
	require.NoError(t, err)
	assert.NotEmpty(t, result.EventID)
	assert.Empty(t, store.inserted)
}

// TestSubmitBatchKeepsValidItems proves one invalid item does not discard the
// valid ones.
func TestSubmitBatchKeepsValidItems(t *testing.T) {
	store := &fakeStore{}
	service := services.NewEventService(store, nil, nil, true)

	body := `[` + validEventJSON + `,{"id":"e2","source":"app-a"},` +
		`{"id":"e3","source":"app-a","specversion":"1.0","type":"risk.op"}]`
	result, err := service.SubmitBatch(context.Background(), []byte(body))
	require.NoError(t, err)

	assert.Equal(t, 2, result.Success)
	assert.Equal(t, 1, result.Failed)
	require.Len(t, result.Results, 3)
	assert.Equal(t, 1, result.Results[1].Index)
	assert.Contains(t, result.Results[1].Error, "specversion")
	assert.Len(t, store.inserted, 2)
}

// TestSubmitBatchRejectsNonArray proves a non-array body is a client error.
func TestSubmitBatchRejectsNonArray(t *testing.T) {
	service := services.NewEventService(&fakeStore{}, nil, nil, true)

	_, err := service.SubmitBatch(context.Background(), []byte(`{"id":"e1"}`))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrInvalidEvent))
}

// TestSubmitBatchRejectsEmptyArray proves an empty batch is rejected.
func TestSubmitBatchRejectsEmptyArray(t *testing.T) {
	service := services.NewEventService(&fakeStore{}, nil, nil, true)

	_, err := service.SubmitBatch(context.Background(), []byte(`[]`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one")
}

// TestSubmitEventNamesTheFieldWithTheWrongType proves a well-formed envelope with
// one wrong field type is reported as a field problem, not a body problem.
func TestSubmitEventNamesTheFieldWithTheWrongType(t *testing.T) {
	service := services.NewEventService(&fakeStore{}, nil, nil, true)

	_, err := service.Submit(context.Background(),
		[]byte(`{"id":42,"source":"app-a","specversion":"1.0","type":"t"}`))
	require.Error(t, err)
	assert.True(t, errors.Is(err, services.ErrInvalidEvent))
	assert.Contains(t, err.Error(), "id",
		"the message must name the offending field")
	assert.NotContains(t, err.Error(), "body must be a JSON object",
		"the body is an object, so the message must not claim otherwise")
}

// TestSubmitNormalizesAbsentData proves an absent payload is stored as an empty
// string rather than the literal "null".
func TestSubmitNormalizesAbsentData(t *testing.T) {
	store := &fakeStore{}
	service := services.NewEventService(store, nil, nil, true)

	body := `{"id":"e1","source":"app-a","specversion":"1.0","type":"t"}`
	_, err := service.Submit(context.Background(), []byte(body))
	require.NoError(t, err)
	require.Len(t, store.inserted, 1)
	assert.Equal(t, "", store.inserted[0].Data)
}

// TestSubmitPreservesDataPayload proves a present payload is stored verbatim.
func TestSubmitPreservesDataPayload(t *testing.T) {
	store := &fakeStore{}
	service := services.NewEventService(store, nil, nil, true)

	_, err := service.Submit(context.Background(), []byte(validEventJSON))
	require.NoError(t, err)
	require.Len(t, store.inserted, 1)
	assert.JSONEq(t, `{"action":"delete"}`, store.inserted[0].Data)
}

// TestGetPropagatesNotFound proves a missing record is reported as not found.
func TestGetPropagatesNotFound(t *testing.T) {
	store := &fakeStore{getErr: repositories.ErrEventNotFound}
	service := services.NewEventService(store, nil, nil, true)

	_, err := service.Get(context.Background(), "evt_missing")
	assert.True(t, errors.Is(err, repositories.ErrEventNotFound))
}

// TestListPropagatesStoreError proves a read failure is not swallowed.
func TestListPropagatesStoreError(t *testing.T) {
	store := &fakeStore{listErr: errors.New("connection reset")}
	service := services.NewEventService(store, nil, nil, true)

	_, _, err := service.List(context.Background(), models.ListFilter{Limit: 10})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection reset")
}

// TestListReturnsStorePage proves the service passes the page through unchanged.
func TestListReturnsStorePage(t *testing.T) {
	store := &fakeStore{
		listItems: []models.Event{{ID: "evt_1", Source: "app-a"}},
		listTotal: 1,
	}
	service := services.NewEventService(store, nil, nil, true)

	events, total, err := service.List(context.Background(), models.ListFilter{Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, events, 1)
	assert.Equal(t, "evt_1", events[0].ID)
}
