package unit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"event_hub/src/handlers"
	"event_hub/src/routes"
	"event_hub/src/utils"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubChecker is a controllable HealthChecker.
type stubChecker struct {
	err error
}

// Ping reports the configured error.
func (s stubChecker) Ping(context.Context) error { return s.err }

// newTestRouter builds a router over a stub health checker.
func newTestRouter(checker handlers.HealthChecker) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(utils.RequestIDMiddleware())
	router.GET("/healthz", handlers.NewHealthHandler(checker, "test-version").Health)
	return router
}

// TestHealthzReportsOKWhenDatabaseReachable proves a healthy service answers 200.
func TestHealthzReportsOKWhenDatabaseReachable(t *testing.T) {
	router := newTestRouter(stubChecker{})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	require.Equal(t, http.StatusOK, recorder.Code)

	var body utils.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	assert.Equal(t, utils.CodeOK, body.Code)
	assert.NotEmpty(t, body.RequestID)
	assert.NotZero(t, body.Timestamp)

	payload, ok := body.Data.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "ok", payload["status"])
	assert.Equal(t, "ok", payload["database"])
	assert.Equal(t, "test-version", payload["version"])
}

// TestHealthzReportsDegradedWhenDatabaseUnreachable proves a broken dependency is
// reported instead of hidden behind a 200.
func TestHealthzReportsDegradedWhenDatabaseUnreachable(t *testing.T) {
	router := newTestRouter(stubChecker{err: errors.New("connection refused")})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)

	var body utils.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	payload, ok := body.Data.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "degraded", payload["status"])
	assert.Equal(t, "unreachable", payload["database"])
}

// TestHealthzReportsUnconfiguredWithoutChecker proves a missing dependency is
// visible rather than silently reported as healthy.
func TestHealthzReportsUnconfiguredWithoutChecker(t *testing.T) {
	router := newTestRouter(nil)

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)

	var body utils.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	payload, ok := body.Data.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "unconfigured", payload["database"])
}

// TestHealthzNeedsNoIdentity proves an operator can probe the service without
// holding an identity, which is required for a liveness probe.
func TestHealthzNeedsNoIdentity(t *testing.T) {
	router := newTestRouter(stubChecker{})

	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusOK, recorder.Code,
		"healthz must not require x-external-user-id")
}

// TestRequestIDIsEchoed proves a caller-supplied request id is preserved for
// correlation across services.
func TestRequestIDIsEchoed(t *testing.T) {
	router := newTestRouter(stubChecker{})

	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	request.Header.Set(utils.RequestIDHeader, "req_caller_supplied")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	assert.Equal(t, "req_caller_supplied", recorder.Header().Get(utils.RequestIDHeader))

	var body utils.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	assert.Equal(t, "req_caller_supplied", body.RequestID)
}

// TestRequestIDIsGeneratedWhenAbsent proves every response is traceable.
func TestRequestIDIsGeneratedWhenAbsent(t *testing.T) {
	router := newTestRouter(stubChecker{})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	generated := recorder.Header().Get(utils.RequestIDHeader)
	assert.NotEmpty(t, generated)
	assert.Contains(t, generated, "req_")
}

// TestRouterExposesHealthz proves the assembled router serves the health route.
func TestRouterExposesHealthz(t *testing.T) {
	deps := &routes.Dependencies{
		Health: handlers.NewHealthHandler(stubChecker{}, "test-version"),
	}
	router := routes.NewRouter(deps)

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	assert.Equal(t, http.StatusOK, recorder.Code)
}

// TestSuccessAndFailEnvelopes proves both response helpers keep the unified shape.
func TestSuccessAndFailEnvelopes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("success", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		c.Set(utils.RequestIDKey, "req_test")

		utils.Success(c, map[string]any{"value": 1})

		var body utils.Response
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
		assert.Equal(t, utils.CodeOK, body.Code)
		assert.Equal(t, "success", body.Message)
		assert.Equal(t, "req_test", body.RequestID)
	})

	t.Run("fail", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		c.Set(utils.RequestIDKey, "req_test")

		utils.Fail(c, http.StatusBadRequest, utils.CodeInvalidRequest, "bad input")

		var body utils.Response
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
		assert.Equal(t, utils.CodeInvalidRequest, body.Code)
		assert.Equal(t, "bad input", body.Message)
		assert.Nil(t, body.Data)
	})
}
