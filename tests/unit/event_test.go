package unit

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/handlers"
	"event_hub/src/middleware"
	"event_hub/src/models"
	"event_hub/src/services"
	"event_hub/src/utils"
)

// newEventRouter builds a router with the identity middleware and the event
// routes, over a service whose repository is never reached by these cases.
func newEventRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(utils.RequestIDMiddleware())

	service := services.NewEventService(nil, nil, nil, true)
	handler := handlers.NewEventHandler(service, 20, 100)

	v1 := router.Group("/v1")
	v1.Use(middleware.RequireIdentity())
	v1.POST("/events", handler.Create)
	v1.POST("/events/batch", handler.CreateBatch)
	v1.GET("/events", handler.List)
	v1.GET("/events/:id", handler.Get)
	return router
}

// doRequest performs one request with an optional identity header.
func doRequest(router *gin.Engine, method, path, body, identity string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if identity != "" {
		request.Header.Set(middleware.ExternalUserIDHeader, identity)
	}
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

// TestDeriveEventIDIsStable proves the identifier depends only on (source, id),
// so a retried submission resolves to the same record.
func TestDeriveEventIDIsStable(t *testing.T) {
	first := models.DeriveEventID("app-a", "evt-1")
	second := models.DeriveEventID("app-a", "evt-1")
	require.Equal(t, first, second)
	assert.True(t, strings.HasPrefix(first, "evt_"))
}

// TestDeriveEventIDSeparatesSourceAndID proves the two components cannot collide
// by concatenation: ("ab","c") and ("a","bc") must differ.
func TestDeriveEventIDSeparatesSourceAndID(t *testing.T) {
	assert.NotEqual(t, models.DeriveEventID("ab", "c"), models.DeriveEventID("a", "bc"))
	assert.NotEqual(t, models.DeriveEventID("app-a", "evt-1"), models.DeriveEventID("app-b", "evt-1"))
}

// TestCloudEventValidateNamesMissingField proves each required attribute is
// reported by name, so a producer can correct the payload.
func TestCloudEventValidateNamesMissingField(t *testing.T) {
	cases := []struct {
		name    string
		event   models.CloudEvent
		missing string
	}{
		{"id", models.CloudEvent{Source: "s", SpecVersion: "1.0", Type: "t"}, "id"},
		{"source", models.CloudEvent{ID: "i", SpecVersion: "1.0", Type: "t"}, "source"},
		{"specversion", models.CloudEvent{ID: "i", Source: "s", Type: "t"}, "specversion"},
		{"type", models.CloudEvent{ID: "i", Source: "s", SpecVersion: "1.0"}, "type"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := testCase.event.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), testCase.missing)
		})
	}
}

// TestCloudEventValidateAcceptsCompleteEnvelope proves a complete envelope passes.
func TestCloudEventValidateAcceptsCompleteEnvelope(t *testing.T) {
	event := models.CloudEvent{ID: "i", Source: "s", SpecVersion: "1.0", Type: "t"}
	assert.NoError(t, event.Validate())
}

// TestCloudEventValidateRejectsWhitespaceOnly proves a whitespace-only value is
// treated as missing rather than accepted as a real attribute.
func TestCloudEventValidateRejectsWhitespaceOnly(t *testing.T) {
	event := models.CloudEvent{ID: "   ", Source: "s", SpecVersion: "1.0", Type: "t"}
	err := event.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "id")
}

// TestIdentityRequired proves a request without identity is rejected.
func TestIdentityRequired(t *testing.T) {
	router := newEventRouter()
	recorder := doRequest(router, http.MethodGet, "/v1/events", "", "")

	require.Equal(t, http.StatusUnauthorized, recorder.Code)

	var envelope utils.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeUnauthorized, envelope.Code)
}

// TestIdentityEmptyHeaderRejected proves an empty header is treated as missing.
func TestIdentityEmptyHeaderRejected(t *testing.T) {
	router := newEventRouter()
	request := httptest.NewRequest(http.MethodGet, "/v1/events", nil)
	request.Header.Set(middleware.ExternalUserIDHeader, "")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
}

// TestIdentityWhitespaceHeaderRejected proves a whitespace-only header is not
// normalized into a valid identity.
func TestIdentityWhitespaceHeaderRejected(t *testing.T) {
	router := newEventRouter()
	recorder := doRequest(router, http.MethodGet, "/v1/events", "", "   ")

	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
}

// TestIdentityAccepted proves a non-empty identity passes the boundary.
func TestIdentityAccepted(t *testing.T) {
	router := newEventRouter()
	recorder := doRequest(router, http.MethodGet, "/v1/events", "", "user-1")

	// The request reaches the handler, which fails on the nil repository rather
	// than on authentication.
	assert.NotEqual(t, http.StatusUnauthorized, recorder.Code)
}

// TestCreateRejectsMalformedJSON proves a non-object body is a client error.
func TestCreateRejectsMalformedJSON(t *testing.T) {
	router := newEventRouter()
	recorder := doRequest(router, http.MethodPost, "/v1/events", "not-json", "user-1")

	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope utils.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeInvalidRequest, envelope.Code)
}

// TestCreateRejectsMissingRequiredField proves a missing attribute is named.
func TestCreateRejectsMissingRequiredField(t *testing.T) {
	router := newEventRouter()
	body := `{"id":"e1","source":"app-a","type":"risk.op"}`
	recorder := doRequest(router, http.MethodPost, "/v1/events", body, "user-1")

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "specversion")
}

// TestCreateRejectsEmptyBody proves an empty body is a client error.
func TestCreateRejectsEmptyBody(t *testing.T) {
	router := newEventRouter()
	recorder := doRequest(router, http.MethodPost, "/v1/events", "   ", "user-1")

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

// TestCreateRejectsOversizedBody proves the intake cap is enforced.
func TestCreateRejectsOversizedBody(t *testing.T) {
	router := newEventRouter()
	body := strings.Repeat("a", (1<<20)+10)
	recorder := doRequest(router, http.MethodPost, "/v1/events", body, "user-1")

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "1 MiB")
}

// TestBatchRejectsNonArray proves a batch body must be an array.
func TestBatchRejectsNonArray(t *testing.T) {
	router := newEventRouter()
	recorder := doRequest(router, http.MethodPost, "/v1/events/batch", `{"id":"e1"}`, "user-1")

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "array")
}

// TestBatchRejectsEmptyArray proves an empty batch is rejected rather than
// reported as a successful no-op.
func TestBatchRejectsEmptyArray(t *testing.T) {
	router := newEventRouter()
	recorder := doRequest(router, http.MethodPost, "/v1/events/batch", `[]`, "user-1")

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "at least one")
}

// TestListRejectsInvalidIntakePath proves the intake_path filter is constrained
// to the two documented values.
func TestListRejectsInvalidIntakePath(t *testing.T) {
	router := newEventRouter()
	recorder := doRequest(router, http.MethodGet, "/v1/events?intake_path=other", "", "user-1")

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "intake_path")
}

// TestListRejectsNegativeOffset proves a negative offset is a client error.
func TestListRejectsNegativeOffset(t *testing.T) {
	router := newEventRouter()
	recorder := doRequest(router, http.MethodGet, "/v1/events?offset=-1", "", "user-1")

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

// TestListRejectsLimitAboveMaximum proves the limit cap is enforced.
func TestListRejectsLimitAboveMaximum(t *testing.T) {
	router := newEventRouter()
	recorder := doRequest(router, http.MethodGet, "/v1/events?limit=101", "", "user-1")

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "100")
}

// TestListRejectsMalformedTimeRange proves a malformed range is a client error.
func TestListRejectsMalformedTimeRange(t *testing.T) {
	router := newEventRouter()
	recorder := doRequest(router, http.MethodGet, "/v1/events?create_at_ms=abc", "", "user-1")

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

// TestListRejectsInvertedTimeRange proves a reversed range is rejected instead
// of silently returning nothing.
func TestListRejectsInvertedTimeRange(t *testing.T) {
	router := newEventRouter()
	recorder := doRequest(router, http.MethodGet, "/v1/events?create_at_ms=2000-1000", "", "user-1")

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "must not exceed")
}

// TestListAcceptsOpenEndedTimeRange proves either bound may be omitted.
func TestListAcceptsOpenEndedTimeRange(t *testing.T) {
	router := newEventRouter()

	for _, query := range []string{"create_at_ms=1000-", "create_at_ms=-2000"} {
		recorder := doRequest(router, http.MethodGet, "/v1/events?"+query, "", "user-1")
		assert.NotEqual(t, http.StatusBadRequest, recorder.Code, query)
	}
}

// TestGetRejectsUnknownEvent proves a lookup on the nil repository reports
// unavailability rather than a false success.
func TestGetRejectsUnknownEvent(t *testing.T) {
	router := newEventRouter()
	recorder := doRequest(router, http.MethodGet, "/v1/events/evt_missing", "", "user-1")

	assert.NotEqual(t, http.StatusOK, recorder.Code)
}
