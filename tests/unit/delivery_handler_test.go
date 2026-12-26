package unit

import (
	"context"
	"encoding/json"
	"net/http"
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

// newDeliveryRouter builds the real delivery routes over a controllable store, so
// the handler paths are exercised without a database.
func newDeliveryRouter(store services.DeliveryStore) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(utils.RequestIDMiddleware())

	service := services.NewDeliveryService(
		store,
		&fakeChannelReader{channels: map[string]*models.Channel{"chan_1": enabledChannel("chan_1")}},
		&deliveryEventStore{event: &models.Event{ID: "evt_1"}},
		&fakeSender{},
		5,
		0,
	)
	handler := handlers.NewDeliveryHandler(service, 100, 1000)

	v1 := router.Group("/v1")
	v1.Use(middleware.RequireIdentity())
	v1.GET("/deliveries", handler.List)
	v1.GET("/deliveries/:id", handler.Get)
	return router
}

// deliveryEnvelope is the documented response envelope for one delivery.
type deliveryEnvelope struct {
	Code int `json:"code"`
	Data struct {
		DeliveryID   string `json:"delivery_id"`
		EventID      string `json:"event_id"`
		ActionRuleID string `json:"action_rule_id"`
		ChannelID    string `json:"channel_id"`
		Status       string `json:"status"`
		Attempts     int    `json:"attempts"`
		LastError    string `json:"last_error"`
		ResultStatus string `json:"result_status"`
		Result       string `json:"result"`
	} `json:"data"`
}

// deliveryItem is one delivery inside a list response.
type deliveryItem struct {
	DeliveryID   string `json:"delivery_id"`
	EventID      string `json:"event_id"`
	ActionRuleID string `json:"action_rule_id"`
	ChannelID    string `json:"channel_id"`
	Status       string `json:"status"`
	Attempts     int    `json:"attempts"`
	LastError    string `json:"last_error"`
	ResultStatus string `json:"result_status"`
	Result       string `json:"result"`
}

// deliveryListEnvelope is the documented response envelope for a delivery list.
type deliveryListEnvelope struct {
	Code int `json:"code"`
	Data struct {
		List   []deliveryItem `json:"list"`
		Total  int64          `json:"total"`
		Offset int            `json:"offset"`
		Limit  int            `json:"limit"`
	} `json:"data"`
}

// TestListDeliveriesHandlerReturnsPage proves a listing returns the documented
// envelope with the page bounds echoed back.
func TestListDeliveriesHandlerReturnsPage(t *testing.T) {
	store := &fakeDeliveryStore{
		listItems: []models.Delivery{pendingDelivery("dlv_1", 1)},
		listTotal: 1,
	}
	router := newDeliveryRouter(store)

	recorder := doRequest(router, http.MethodGet, "/v1/deliveries", "", "user-a")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope deliveryListEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, 0, envelope.Code)
	assert.Equal(t, int64(1), envelope.Data.Total)
	require.Len(t, envelope.Data.List, 1)
	assert.Equal(t, "dlv_1", envelope.Data.List[0].DeliveryID)
	assert.Equal(t, 100, envelope.Data.Limit)
	assert.Equal(t, 0, envelope.Data.Offset)
}

// TestListDeliveriesHandlerRejectsBadLimit proves a non-positive limit is refused
// instead of silently falling back to the default.
func TestListDeliveriesHandlerRejectsBadLimit(t *testing.T) {
	router := newDeliveryRouter(&fakeDeliveryStore{})

	for _, raw := range []string{"0", "-1", "abc"} {
		recorder := doRequest(router, http.MethodGet, "/v1/deliveries?limit="+raw, "", "user-a")
		require.Equal(t, http.StatusBadRequest, recorder.Code, "limit=%s must be refused", raw)

		var envelope deliveryEnvelope
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
		assert.Equal(t, utils.CodeInvalidRequest, envelope.Code)
	}
}

// TestListDeliveriesHandlerRejectsNegativeOffset proves a negative offset is
// refused.
func TestListDeliveriesHandlerRejectsNegativeOffset(t *testing.T) {
	router := newDeliveryRouter(&fakeDeliveryStore{})

	recorder := doRequest(router, http.MethodGet, "/v1/deliveries?offset=-1", "", "user-a")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope deliveryEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeInvalidRequest, envelope.Code)
}

// TestListDeliveriesHandlerClampsLimit proves a limit above the maximum is
// clamped rather than rejected, so a caller asking for too much still gets a
// usable page.
func TestListDeliveriesHandlerClampsLimit(t *testing.T) {
	router := newDeliveryRouter(&fakeDeliveryStore{})

	recorder := doRequest(router, http.MethodGet, "/v1/deliveries?limit=99999", "", "user-a")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope deliveryListEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, 1000, envelope.Data.Limit)
}

// TestListDeliveriesHandlerPassesFilters proves the documented filters reach the
// store.
func TestListDeliveriesHandlerPassesFilters(t *testing.T) {
	store := &recordingDeliveryStore{}
	router := newDeliveryRouter(store)

	recorder := doRequest(router, http.MethodGet,
		"/v1/deliveries?event_id=evt_1&channel_id=chan_1&status=dead", "", "user-a")
	require.Equal(t, http.StatusOK, recorder.Code)

	assert.Equal(t, "evt_1", store.lastFilter.EventID)
	assert.Equal(t, "chan_1", store.lastFilter.ChannelID)
	assert.Equal(t, models.DeliveryStatusDead, store.lastFilter.Status)
}

// TestListDeliveriesHandlerPassesResultFilters proves the outcome filter and the
// policy filter reach the store, because an operator looking for failures needs
// both to narrow the page.
func TestListDeliveriesHandlerPassesResultFilters(t *testing.T) {
	store := &recordingDeliveryStore{}
	router := newDeliveryRouter(store)

	recorder := doRequest(router, http.MethodGet,
		"/v1/deliveries?action_rule_id=arule_1&result_status=failure", "", "user-a")
	require.Equal(t, http.StatusOK, recorder.Code)

	assert.Equal(t, "arule_1", store.lastFilter.ActionRuleID)
	assert.Equal(t, models.DeliveryResultFailure, store.lastFilter.ResultStatus)
}

// TestListDeliveriesHandlerRejectsUnknownResultStatus proves an unknown outcome
// is refused rather than silently matching nothing, because an empty page reads
// as "no failures" to an operator who asked for them.
func TestListDeliveriesHandlerRejectsUnknownResultStatus(t *testing.T) {
	router := newDeliveryRouter(&fakeDeliveryStore{})

	recorder := doRequest(router, http.MethodGet, "/v1/deliveries?result_status=maybe", "", "user-a")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope deliveryEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeInvalidRequest, envelope.Code)
}

// TestListDeliveriesHandlerExposesTheOutcome proves the outcome and the result
// content are returned, because the field is only useful if a caller can read it.
func TestListDeliveriesHandlerExposesTheOutcome(t *testing.T) {
	delivery := pendingDelivery("dlv_1", 1)
	delivery.ResultStatus = models.DeliveryResultSuccess
	delivery.Result = "ticket-4711"
	store := &fakeDeliveryStore{listItems: []models.Delivery{delivery}, listTotal: 1}
	router := newDeliveryRouter(store)

	recorder := doRequest(router, http.MethodGet, "/v1/deliveries", "", "user-a")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope deliveryListEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	require.Len(t, envelope.Data.List, 1)
	assert.Equal(t, models.DeliveryResultSuccess, envelope.Data.List[0].ResultStatus)
	assert.Equal(t, "ticket-4711", envelope.Data.List[0].Result)
}

// TestGetDeliveryHandlerExposesTheOutcome proves one delivery reports its outcome
// and result content.
func TestGetDeliveryHandlerExposesTheOutcome(t *testing.T) {
	delivery := pendingDelivery("dlv_1", 1)
	delivery.Status = models.DeliveryStatusDead
	delivery.ResultStatus = models.DeliveryResultFailure
	delivery.Result = "partial work"
	store := &fakeDeliveryStore{getDelivery: &delivery}
	router := newDeliveryRouter(store)

	recorder := doRequest(router, http.MethodGet, "/v1/deliveries/dlv_1", "", "user-a")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope deliveryEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, models.DeliveryResultFailure, envelope.Data.ResultStatus)
	assert.Equal(t, "partial work", envelope.Data.Result)
}

// TestListDeliveriesHandlerReportsStorageFailure proves a storage failure is
// reported as unavailable rather than as an empty page.
func TestListDeliveriesHandlerReportsStorageFailure(t *testing.T) {
	store := &fakeDeliveryStore{listErr: repositories.ErrRepositoryUnavailable}
	router := newDeliveryRouter(store)

	recorder := doRequest(router, http.MethodGet, "/v1/deliveries", "", "user-a")
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)

	var envelope deliveryEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeUnavailable, envelope.Code)
}

// TestGetDeliveryHandlerReturnsRecord proves one delivery is returned with its
// status and attempt count.
func TestGetDeliveryHandlerReturnsRecord(t *testing.T) {
	delivery := pendingDelivery("dlv_1", 2)
	delivery.Status = models.DeliveryStatusDead
	delivery.LastError = "budget exhausted"
	store := &fakeDeliveryStore{getDelivery: &delivery}
	router := newDeliveryRouter(store)

	recorder := doRequest(router, http.MethodGet, "/v1/deliveries/dlv_1", "", "user-a")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope deliveryEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, 0, envelope.Code)
	assert.Equal(t, "dlv_1", envelope.Data.DeliveryID)
	assert.Equal(t, models.DeliveryStatusDead, envelope.Data.Status)
	assert.Equal(t, 2, envelope.Data.Attempts)
	assert.Equal(t, "budget exhausted", envelope.Data.LastError)
}

// TestGetDeliveryHandlerReturnsNotFound proves an unknown identifier is reported
// as 404 rather than as a storage failure.
func TestGetDeliveryHandlerReturnsNotFound(t *testing.T) {
	store := &fakeDeliveryStore{getErr: repositories.ErrDeliveryNotFound}
	router := newDeliveryRouter(store)

	recorder := doRequest(router, http.MethodGet, "/v1/deliveries/dlv_absent", "", "user-a")
	require.Equal(t, http.StatusNotFound, recorder.Code)

	var envelope deliveryEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeNotFound, envelope.Code)
}

// TestDeliveryRoutesRequireIdentity proves both delivery routes refuse a request
// with no identity.
func TestDeliveryRoutesRequireIdentity(t *testing.T) {
	router := newDeliveryRouter(&fakeDeliveryStore{})

	for _, path := range []string{"/v1/deliveries", "/v1/deliveries/dlv_1"} {
		recorder := doRequest(router, http.MethodGet, path, "", "")
		assert.Equal(t, http.StatusUnauthorized, recorder.Code, "path %s must require identity", path)
	}
}

// TestDeliveryRoutesRejectBlankIdentity proves a whitespace-only identity is
// treated as missing.
func TestDeliveryRoutesRejectBlankIdentity(t *testing.T) {
	router := newDeliveryRouter(&fakeDeliveryStore{})

	recorder := doRequest(router, http.MethodGet, "/v1/deliveries", "", "   ")
	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
}

// recordingDeliveryStore captures the filter it received.
type recordingDeliveryStore struct {
	lastFilter models.DeliveryFilter
}

// ClaimPending returns nothing; this store only serves listings.
func (r *recordingDeliveryStore) ClaimPending(_ context.Context, _, _ int, _ int64) ([]models.Delivery, error) {
	return nil, nil
}

// MarkDelivered is unused by the listing tests.
func (r *recordingDeliveryStore) MarkDelivered(_ context.Context, _, _ string, _ int64) error {
	return nil
}

// MarkRetry is unused by the listing tests.
func (r *recordingDeliveryStore) MarkRetry(_ context.Context, _, _, _ string, _ int64, _ int64) error {
	return nil
}

// MarkDead is unused by the listing tests.
func (r *recordingDeliveryStore) MarkDead(_ context.Context, _, _, _ string, _ int64) error {
	return nil
}

// GetByID returns not found; this store only serves listings.
func (r *recordingDeliveryStore) GetByID(_ context.Context, _ string) (*models.Delivery, error) {
	return nil, repositories.ErrDeliveryNotFound
}

// List records the filter and returns an empty page.
func (r *recordingDeliveryStore) List(_ context.Context, filter models.DeliveryFilter) ([]models.Delivery, int64, error) {
	r.lastFilter = filter
	return []models.Delivery{}, 0, nil
}
