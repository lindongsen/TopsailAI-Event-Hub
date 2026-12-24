package unit

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/handlers"
	"event_hub/src/middleware"
	"event_hub/src/models"
	"event_hub/src/repositories"
	"event_hub/src/services"
	"event_hub/src/utils"
)

// newRouterWithStore builds the real event routes over a controllable store, so
// the handler success paths are exercised without a database.
func newRouterWithStore(store services.EventStore, failClosed bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(utils.RequestIDMiddleware())

	handler := handlers.NewEventHandler(services.NewEventService(store, nil, nil, failClosed), 20, 100)

	v1 := router.Group("/v1")
	v1.Use(middleware.RequireIdentity())
	v1.POST("/events", handler.Create)
	v1.POST("/events/batch", handler.CreateBatch)
	v1.GET("/events", handler.List)
	v1.GET("/events/facets", handler.Facets)
	v1.GET("/events/:id", handler.Get)
	return router
}

// TestCreateReturnsCreated proves a new event answers 201 with its identifier.
func TestCreateReturnsCreated(t *testing.T) {
	router := newRouterWithStore(&fakeStore{}, true)
	recorder := doRequest(router, http.MethodPost, "/v1/events", validEventJSON, "user-1")

	require.Equal(t, http.StatusCreated, recorder.Code)

	var envelope struct {
		Code int `json:"code"`
		Data struct {
			EventID string `json:"event_id"`
			Created bool   `json:"created"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeOK, envelope.Code)
	assert.NotEmpty(t, envelope.Data.EventID)
	assert.True(t, envelope.Data.Created)
}

// TestCreateReturnsOKOnDuplicate proves a repeated submission answers 200 with
// the same identifier instead of creating a second record.
func TestCreateReturnsOKOnDuplicate(t *testing.T) {
	store := &fakeStore{}
	router := newRouterWithStore(store, true)

	first := doRequest(router, http.MethodPost, "/v1/events", validEventJSON, "user-1")
	require.Equal(t, http.StatusCreated, first.Code)

	second := doRequest(router, http.MethodPost, "/v1/events", validEventJSON, "user-1")
	require.Equal(t, http.StatusOK, second.Code)
	assert.Len(t, store.inserted, 1)
}

// TestCreateReportsUnavailableOnWriteFailure proves a storage failure is never
// reported as success.
func TestCreateReportsUnavailableOnWriteFailure(t *testing.T) {
	store := &fakeStore{insertErr: errors.New("connection refused")}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodPost, "/v1/events", validEventJSON, "user-1")
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)

	var envelope utils.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeUnavailable, envelope.Code)
}

// TestCreatePermissiveReportsSuccessWithoutStorage proves the permissive policy
// answers without crashing and marks the record as not created.
func TestCreatePermissiveReportsSuccessWithoutStorage(t *testing.T) {
	store := &fakeStore{insertErr: errors.New("connection refused")}
	router := newRouterWithStore(store, false)

	recorder := doRequest(router, http.MethodPost, "/v1/events", validEventJSON, "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope struct {
		Data struct {
			Created bool `json:"created"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.False(t, envelope.Data.Created)
}

// TestCreateBatchReportsPerItemOutcome proves a partially invalid batch answers
// 200 with both counts.
func TestCreateBatchReportsPerItemOutcome(t *testing.T) {
	router := newRouterWithStore(&fakeStore{}, true)
	body := `[` + validEventJSON + `,{"id":"e2","source":"app-a"}]`
	recorder := doRequest(router, http.MethodPost, "/v1/events/batch", body, "user-1")

	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope struct {
		Data struct {
			Success int `json:"success"`
			Failed  int `json:"failed"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, 1, envelope.Data.Success)
	assert.Equal(t, 1, envelope.Data.Failed)
}

// TestGetReturnsStoredEvent proves a lookup returns the stored record.
func TestGetReturnsStoredEvent(t *testing.T) {
	store := &fakeStore{getEvent: &models.Event{
		ID: "evt_1", Source: "app-a", Type: "risk.op", IntakePath: models.IntakePathDirect,
	}}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodGet, "/v1/events/evt_1", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "evt_1")
}

// TestGetReturnsNotFound proves a missing record answers 404.
func TestGetReturnsNotFound(t *testing.T) {
	store := &fakeStore{getErr: repositories.ErrEventNotFound}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodGet, "/v1/events/evt_missing", "", "user-1")
	require.Equal(t, http.StatusNotFound, recorder.Code)

	var envelope utils.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeNotFound, envelope.Code)
}

// TestListReturnsPage proves the list endpoint returns the documented page shape.
func TestListReturnsPage(t *testing.T) {
	store := &fakeStore{
		listItems: []models.Event{{ID: "evt_1", Source: "app-a"}},
		listTotal: 1,
	}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodGet, "/v1/events?limit=5&offset=0", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope struct {
		Data struct {
			List   []models.Event `json:"list"`
			Total  int64          `json:"total"`
			Offset int            `json:"offset"`
			Limit  int            `json:"limit"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, int64(1), envelope.Data.Total)
	assert.Equal(t, 5, envelope.Data.Limit)
	assert.Equal(t, 0, envelope.Data.Offset)
	require.Len(t, envelope.Data.List, 1)
}

// TestListDefaultsLimit proves an omitted limit falls back to the configured
// default rather than returning everything.
func TestListDefaultsLimit(t *testing.T) {
	router := newRouterWithStore(&fakeStore{}, true)

	recorder := doRequest(router, http.MethodGet, "/v1/events", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope struct {
		Data struct {
			Limit int `json:"limit"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, 20, envelope.Data.Limit)
}

// TestListReportsUnavailableOnStoreFailure proves a read failure is reported as
// unavailable instead of an empty page.
func TestListReportsUnavailableOnStoreFailure(t *testing.T) {
	store := &fakeStore{listErr: errors.New("connection reset")}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodGet, "/v1/events", "", "user-1")
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
}

// TestIdentityReturnsValidatedValue proves the middleware exposes the trimmed
// identity to downstream handlers.
func TestIdentityReturnsValidatedValue(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()

	var captured string
	router.Use(middleware.RequireIdentity())
	router.GET("/probe", func(c *gin.Context) {
		captured = middleware.Identity(c)
		c.Status(http.StatusOK)
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/probe", nil)
	request.Header.Set(middleware.ExternalUserIDHeader, "  user-1  ")
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "user-1", captured)
}

// TestIdentityEmptyWithoutMiddleware proves an unset identity reads as empty
// rather than panicking.
func TestIdentityEmptyWithoutMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()

	var captured string
	router.GET("/probe", func(c *gin.Context) {
		captured = middleware.Identity(c)
		c.Status(http.StatusOK)
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/probe", nil))

	assert.Equal(t, "", captured)
}

// TestListParsesSingleLabelFilter proves one `label` query parameter becomes one
// key-value filter, so the handler passes the requested classification to the
// store instead of dropping it.
func TestListParsesSingleLabelFilter(t *testing.T) {
	store := &fakeStore{}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodGet, "/v1/events?label=risk=high", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	require.Len(t, store.lastFilter.Labels, 1)
	assert.Equal(t, "risk", store.lastFilter.Labels[0].Key)
	assert.Equal(t, "high", store.lastFilter.Labels[0].Value)
}

// TestListParsesRepeatedLabelFilters proves several `label` parameters are all
// kept, because dropping one would silently widen the result.
func TestListParsesRepeatedLabelFilters(t *testing.T) {
	store := &fakeStore{}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodGet,
		"/v1/events?label=risk=high&label=level=critical", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	require.Len(t, store.lastFilter.Labels, 2)
	assert.Equal(t, models.Label{Key: "risk", Value: "high"}, store.lastFilter.Labels[0])
	assert.Equal(t, models.Label{Key: "level", Value: "critical"}, store.lastFilter.Labels[1])
}

// TestListKeepsLabelValueContainingEquals proves the value is split on the first
// `=` only, so a value that itself contains `=` survives parsing.
func TestListKeepsLabelValueContainingEquals(t *testing.T) {
	store := &fakeStore{}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodGet, "/v1/events?label=expr=a%3Db", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	require.Len(t, store.lastFilter.Labels, 1)
	assert.Equal(t, "expr", store.lastFilter.Labels[0].Key)
	assert.Equal(t, "a=b", store.lastFilter.Labels[0].Value)
}

// TestListKeepsLabelValueWithSpecialCharacters proves a colon, a space, and
// non-ASCII text reach the store unchanged, so a filter is not silently
// normalised into something that matches nothing.
func TestListKeepsLabelValueWithSpecialCharacters(t *testing.T) {
	store := &fakeStore{}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodGet,
		"/v1/events?label=route=eu%3Awest&label=team=core%20payments&label=%E4%B8%9A%E5%8A%A1=%E7%BB%93%E7%AE%97",
		"", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	require.Len(t, store.lastFilter.Labels, 3)
	assert.Equal(t, models.Label{Key: "route", Value: "eu:west"}, store.lastFilter.Labels[0])
	assert.Equal(t, models.Label{Key: "team", Value: "core payments"}, store.lastFilter.Labels[1])
	assert.Equal(t, models.Label{Key: "业务", Value: "结算"}, store.lastFilter.Labels[2])
}

// TestListAcceptsEmptyLabelValue proves an empty value is a valid filter, because
// a label may exist without carrying a payload.
func TestListAcceptsEmptyLabelValue(t *testing.T) {
	store := &fakeStore{}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodGet, "/v1/events?label=reviewed=", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	require.Len(t, store.lastFilter.Labels, 1)
	assert.Equal(t, "reviewed", store.lastFilter.Labels[0].Key)
	assert.Equal(t, "", store.lastFilter.Labels[0].Value)
}

// TestListRejectsLabelWithoutSeparator proves a malformed label is rejected
// instead of being ignored, because ignoring it would return a wider result than
// the caller asked for.
func TestListRejectsLabelWithoutSeparator(t *testing.T) {
	store := &fakeStore{}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodGet, "/v1/events?label=risk", "", "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope struct {
		Code int `json:"code"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeInvalidRequest, envelope.Code)
	assert.Empty(t, store.lastFilter.Labels)
}

// TestListRejectsEmptyLabelKey proves a label with no key is rejected, because an
// empty key cannot identify a classification.
func TestListRejectsEmptyLabelKey(t *testing.T) {
	store := &fakeStore{}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodGet, "/v1/events?label=%3Dhigh", "", "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope struct {
		Code int `json:"code"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeInvalidRequest, envelope.Code)
}

// TestListCombinesLabelWithAttributeFilters proves a label filter does not
// replace the attribute filters, so a caller can narrow by both.
func TestListCombinesLabelWithAttributeFilters(t *testing.T) {
	store := &fakeStore{}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodGet,
		"/v1/events?type=risk.delete&source=app-a&intake_path=direct&label=risk=high",
		"", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	assert.Equal(t, "risk.delete", store.lastFilter.Type)
	assert.Equal(t, "app-a", store.lastFilter.Source)
	assert.Equal(t, models.IntakePathDirect, store.lastFilter.IntakePath)
	require.Len(t, store.lastFilter.Labels, 1)
	assert.Equal(t, models.Label{Key: "risk", Value: "high"}, store.lastFilter.Labels[0])
}

// TestListWithoutLabelFilterSendsNoLabels proves an unfiltered query carries no
// label condition, so the store does not accidentally narrow every query.
func TestListWithoutLabelFilterSendsNoLabels(t *testing.T) {
	store := &fakeStore{}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodGet, "/v1/events", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Empty(t, store.lastFilter.Labels)
}

// newRouterWithRedaction builds the event routes with configured redaction
// additions, so a test can prove the deployment-supplied names reach the handler.
func newRouterWithRedaction(store services.EventStore, extra []string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(utils.RequestIDMiddleware())

	handler := handlers.NewEventHandler(services.NewEventService(store, nil, nil, true), 20, 100).
		WithRedaction(extra)

	v1 := router.Group("/v1")
	v1.Use(middleware.RequireIdentity())
	v1.GET("/events", handler.List)
	v1.GET("/events/:id", handler.Get)
	return router
}

// sensitiveEvent is an event whose payload carries two default redaction names
// at different depths, so a shallow-only implementation fails the assertion.
func sensitiveEvent() *models.Event {
	return &models.Event{
		ID:         "evt_secret",
		Source:     "app-a",
		Type:       "risk.op",
		IntakePath: models.IntakePathDirect,
		Data:       `{"action":"delete","password":"hunter2","nested":{"token":"abc123"}}`,
	}
}

// TestGetRedactsSensitivePayload proves a single-event read masks every default
// field, including one nested below the top level.
func TestGetRedactsSensitivePayload(t *testing.T) {
	store := &fakeStore{getEvent: sensitiveEvent()}
	router := newRouterWithRedaction(store, nil)

	recorder := doRequest(router, http.MethodGet, "/v1/events/evt_secret", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	body := recorder.Body.String()
	assert.NotContains(t, body, "hunter2")
	assert.NotContains(t, body, "abc123")
	assert.Contains(t, body, utils.RedactionMarker)
	assert.Contains(t, body, "delete")
}

// TestListRedactsSensitivePayload proves every item in a page is masked, because
// a list that leaks is the same disclosure as a single read that leaks.
func TestListRedactsSensitivePayload(t *testing.T) {
	store := &fakeStore{
		listItems: []models.Event{*sensitiveEvent(), *sensitiveEvent()},
		listTotal: 2,
	}
	router := newRouterWithRedaction(store, nil)

	recorder := doRequest(router, http.MethodGet, "/v1/events", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	body := recorder.Body.String()
	assert.NotContains(t, body, "hunter2")
	assert.NotContains(t, body, "abc123")

	var envelope struct {
		Data struct {
			List []models.Event `json:"list"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	require.Len(t, envelope.Data.List, 2)
	for _, item := range envelope.Data.List {
		assert.Contains(t, item.Data, utils.RedactionMarker)
	}
}

// TestRedactionDoesNotAlterStoredValue proves redaction is a presentation step:
// the record the store handed over keeps its original payload, so the audit
// trail still holds what the producer actually sent.
func TestRedactionDoesNotAlterStoredValue(t *testing.T) {
	stored := sensitiveEvent()
	original := stored.Data
	store := &fakeStore{getEvent: stored}
	router := newRouterWithRedaction(store, nil)

	recorder := doRequest(router, http.MethodGet, "/v1/events/evt_secret", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	assert.Equal(t, original, stored.Data)
	assert.Contains(t, stored.Data, "hunter2")
}

// TestRedactionExtendsWithConfiguredFields proves a deployment-supplied name is
// masked in addition to the built-in list rather than replacing it.
func TestRedactionExtendsWithConfiguredFields(t *testing.T) {
	event := sensitiveEvent()
	event.Data = `{"pin":"4321","password":"hunter2"}`
	store := &fakeStore{getEvent: event}
	router := newRouterWithRedaction(store, []string{"pin"})

	recorder := doRequest(router, http.MethodGet, "/v1/events/evt_secret", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	body := recorder.Body.String()
	assert.NotContains(t, body, "4321")
	assert.NotContains(t, body, "hunter2")
}

// TestRedactionKeepsNonSensitiveFields proves masking is targeted: a field the
// caller never asked to hide keeps its value, so the response stays useful.
func TestRedactionKeepsNonSensitiveFields(t *testing.T) {
	store := &fakeStore{getEvent: sensitiveEvent()}
	router := newRouterWithRedaction(store, nil)

	recorder := doRequest(router, http.MethodGet, "/v1/events/evt_secret", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope struct {
		Data models.Event `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Contains(t, envelope.Data.Data, `"action":"delete"`)
	assert.Equal(t, "evt_secret", envelope.Data.ID)
	assert.Equal(t, "app-a", envelope.Data.Source)
}

// TestRedactionLeavesEmptyPayloadUntouched proves an event with no payload is
// returned as-is instead of being parsed, which would log a spurious warning on
// every such read.
func TestRedactionLeavesEmptyPayloadUntouched(t *testing.T) {
	store := &fakeStore{getEvent: &models.Event{ID: "evt_empty", Source: "app-a"}}
	router := newRouterWithRedaction(store, nil)

	recorder := doRequest(router, http.MethodGet, "/v1/events/evt_empty", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope struct {
		Data models.Event `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Empty(t, envelope.Data.Data)
}

// TestFacetsReturnsDistinctValues proves the facets endpoint returns the
// distinct sources, types, and labels the dashboard offers as dropdowns.
func TestFacetsReturnsDistinctValues(t *testing.T) {
	store := &fakeStore{facets: &models.EventFacets{
		Sources: []string{"app-a", "app-b"},
		Types:   []string{"risk.delete"},
		Labels:  []models.Label{{Key: "risk", Value: "high"}},
	}}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodGet, "/v1/events/facets", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope struct {
		Code int                `json:"code"`
		Data models.EventFacets `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeOK, envelope.Code)
	assert.Equal(t, []string{"app-a", "app-b"}, envelope.Data.Sources)
	assert.Equal(t, []string{"risk.delete"}, envelope.Data.Types)
	require.Len(t, envelope.Data.Labels, 1)
	assert.Equal(t, models.Label{Key: "risk", Value: "high"}, envelope.Data.Labels[0])
}

// TestFacetsReportsUnavailableOnStoreFailure proves a facet read failure is
// reported as unavailable instead of an empty dropdown.
func TestFacetsReportsUnavailableOnStoreFailure(t *testing.T) {
	store := &fakeStore{facetsErr: errors.New("connection reset")}
	router := newRouterWithStore(store, true)

	recorder := doRequest(router, http.MethodGet, "/v1/events/facets", "", "user-1")
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
}

// TestFacetsRequiresIdentity proves the facets endpoint stays behind the same
// caller identity gate as the rest of the API.
func TestFacetsRequiresIdentity(t *testing.T) {
	router := newRouterWithStore(&fakeStore{}, true)

	recorder := doRequest(router, http.MethodGet, "/v1/events/facets", "", "")
	require.Equal(t, http.StatusUnauthorized, recorder.Code)
}
