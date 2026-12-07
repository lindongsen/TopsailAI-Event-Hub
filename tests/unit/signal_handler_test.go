package unit

import (
	"encoding/json"
	"errors"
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

// newSignalRouter builds the real signal routes over controllable stores, so the
// handler paths are exercised without a database.
func newSignalRouter(rules services.SignalRuleStore, store services.EventStore, failClosed bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(utils.RequestIDMiddleware())

	handler := handlers.NewSignalHandler(services.NewSignalService(rules, store, nil, nil, failClosed))

	v1 := router.Group("/v1")
	v1.Use(middleware.RequireIdentity())
	v1.POST("/signals", handler.Submit)
	v1.GET("/signal-rules", handler.ListRules)
	v1.POST("/signal-rules", handler.CreateRule)
	v1.GET("/signal-rules/:id", handler.GetRule)
	v1.PUT("/signal-rules/:id", handler.UpdateRule)
	v1.DELETE("/signal-rules/:id", handler.DeleteRule)
	return router
}

// signalEnvelope is the documented response envelope for a signal submission.
type signalEnvelope struct {
	Code int `json:"code"`
	Data struct {
		SignalID string `json:"signal_id"`
		Matched  bool   `json:"matched"`
		EventID  string `json:"event_id"`
		RuleID   string `json:"rule_id"`
		Created  bool   `json:"created"`
	} `json:"data"`
}

// TestSubmitSignalReturnsCreatedOnPromotion proves a promoted signal answers 201
// and names the rule that promoted it.
func TestSubmitSignalReturnsCreatedOnPromotion(t *testing.T) {
	rules := &fakeRuleStore{enabledList: []models.SignalRule{matchingRule("rule_a", 10)}}
	router := newSignalRouter(rules, &fakeStore{}, true)

	recorder := doRequest(router, http.MethodPost, "/v1/signals", validSignalJSON, "user-1")
	require.Equal(t, http.StatusCreated, recorder.Code)

	var envelope signalEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeOK, envelope.Code)
	assert.True(t, envelope.Data.Matched)
	assert.True(t, envelope.Data.Created)
	assert.Equal(t, "rule_a", envelope.Data.RuleID)
	assert.NotEmpty(t, envelope.Data.EventID)
	assert.NotEmpty(t, envelope.Data.SignalID)
}

// TestSubmitSignalReturnsOKWithoutMatch proves an unmatched signal answers 200
// with matched=false, because being ignored is a normal outcome.
func TestSubmitSignalReturnsOKWithoutMatch(t *testing.T) {
	router := newSignalRouter(&fakeRuleStore{}, &fakeStore{}, true)

	recorder := doRequest(router, http.MethodPost, "/v1/signals", validSignalJSON, "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope signalEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.False(t, envelope.Data.Matched)
	assert.False(t, envelope.Data.Created)
	assert.Empty(t, envelope.Data.EventID)
}

// TestSubmitSignalRejectsInvalidPayload proves a malformed signal answers 400
// with the invalid-request code.
func TestSubmitSignalRejectsInvalidPayload(t *testing.T) {
	router := newSignalRouter(&fakeRuleStore{}, &fakeStore{}, true)

	recorder := doRequest(router, http.MethodPost, "/v1/signals", `{"id":"s1"}`, "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope utils.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeInvalidRequest, envelope.Code)
	assert.Contains(t, envelope.Message, "source")
}

// TestSubmitSignalRejectsEmptyBody proves an empty body answers 400 rather than
// being treated as an empty signal.
func TestSubmitSignalRejectsEmptyBody(t *testing.T) {
	router := newSignalRouter(&fakeRuleStore{}, &fakeStore{}, true)

	recorder := doRequest(router, http.MethodPost, "/v1/signals", "   ", "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope utils.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeInvalidRequest, envelope.Code)
}

// TestSubmitSignalReportsUnavailableOnWriteFailure proves a storage failure is
// never reported as success.
func TestSubmitSignalReportsUnavailableOnWriteFailure(t *testing.T) {
	rules := &fakeRuleStore{enabledList: []models.SignalRule{matchingRule("rule_a", 10)}}
	store := &fakeStore{insertErr: errors.New("connection refused")}
	router := newSignalRouter(rules, store, true)

	recorder := doRequest(router, http.MethodPost, "/v1/signals", validSignalJSON, "user-1")
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)

	var envelope utils.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeUnavailable, envelope.Code)
}

// TestSubmitSignalPermissiveReportsNotCreated proves the permissive policy answers
// 200 while reporting created=false.
func TestSubmitSignalPermissiveReportsNotCreated(t *testing.T) {
	rules := &fakeRuleStore{enabledList: []models.SignalRule{matchingRule("rule_a", 10)}}
	store := &fakeStore{insertErr: errors.New("connection refused")}
	router := newSignalRouter(rules, store, false)

	recorder := doRequest(router, http.MethodPost, "/v1/signals", validSignalJSON, "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope signalEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.True(t, envelope.Data.Matched)
	assert.False(t, envelope.Data.Created)
}

// TestSubmitSignalRequiresIdentity proves the signal endpoint refuses a request
// without an identity header.
func TestSubmitSignalRequiresIdentity(t *testing.T) {
	router := newSignalRouter(&fakeRuleStore{}, &fakeStore{}, true)

	recorder := doRequest(router, http.MethodPost, "/v1/signals", validSignalJSON, "")
	require.Equal(t, http.StatusUnauthorized, recorder.Code)
}

// TestCreateSignalRuleReturnsCreated proves a valid rule answers 201 with its
// identifier.
func TestCreateSignalRuleReturnsCreated(t *testing.T) {
	rules := &fakeRuleStore{}
	router := newSignalRouter(rules, &fakeStore{}, true)

	body := `{"name":"errors","conditions":[{"field":"type","operator":"eq","value":"log.error"}]}`
	recorder := doRequest(router, http.MethodPost, "/v1/signal-rules", body, "user-1")
	require.Equal(t, http.StatusCreated, recorder.Code)

	var envelope struct {
		Data models.SignalRule `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.NotEmpty(t, envelope.Data.ID)
	assert.True(t, envelope.Data.Enabled)
	require.Len(t, rules.inserted, 1)
}

// TestCreateSignalRuleRejectsInvalidRule proves an unusable rule answers 400 with
// the rule-invalid code, distinct from a malformed request.
func TestCreateSignalRuleRejectsInvalidRule(t *testing.T) {
	router := newSignalRouter(&fakeRuleStore{}, &fakeStore{}, true)

	recorder := doRequest(router, http.MethodPost, "/v1/signal-rules", `{"name":"everything"}`, "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope utils.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeRuleInvalid, envelope.Code)
	assert.Contains(t, envelope.Message, "at least one condition")
}

// TestCreateSignalRuleRejectsEmptyBody proves an empty body answers 400.
func TestCreateSignalRuleRejectsEmptyBody(t *testing.T) {
	router := newSignalRouter(&fakeRuleStore{}, &fakeStore{}, true)

	recorder := doRequest(router, http.MethodPost, "/v1/signal-rules", "", "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)
}

// TestGetSignalRuleReturnsStoredRule proves a lookup returns the stored rule.
func TestGetSignalRuleReturnsStoredRule(t *testing.T) {
	existing := matchingRule("rule_a", 10)
	router := newSignalRouter(&fakeRuleStore{getRule: &existing}, &fakeStore{}, true)

	recorder := doRequest(router, http.MethodGet, "/v1/signal-rules/rule_a", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "rule_a")
}

// TestGetSignalRuleReturnsNotFound proves a missing rule answers 404.
func TestGetSignalRuleReturnsNotFound(t *testing.T) {
	rules := &fakeRuleStore{getErr: repositories.ErrSignalRuleNotFound}
	router := newSignalRouter(rules, &fakeStore{}, true)

	recorder := doRequest(router, http.MethodGet, "/v1/signal-rules/rule_missing", "", "user-1")
	require.Equal(t, http.StatusNotFound, recorder.Code)

	var envelope utils.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeNotFound, envelope.Code)
}

// TestUpdateSignalRuleReturnsUpdatedRule proves an update answers 200 with the
// new definition.
func TestUpdateSignalRuleReturnsUpdatedRule(t *testing.T) {
	existing := matchingRule("rule_a", 10)
	router := newSignalRouter(&fakeRuleStore{getRule: &existing}, &fakeStore{}, true)

	body := `{"name":"renamed","priority":50,"conditions":[{"field":"type","operator":"eq","value":"log.error"}]}`
	recorder := doRequest(router, http.MethodPut, "/v1/signal-rules/rule_a", body, "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope struct {
		Data models.SignalRule `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, "rule_a", envelope.Data.ID)
	assert.Equal(t, "renamed", envelope.Data.Name)
	assert.Equal(t, 50, envelope.Data.Priority)
}

// TestUpdateSignalRuleReturnsNotFound proves updating an unknown rule answers 404
// instead of creating it.
func TestUpdateSignalRuleReturnsNotFound(t *testing.T) {
	rules := &fakeRuleStore{getErr: repositories.ErrSignalRuleNotFound}
	router := newSignalRouter(rules, &fakeStore{}, true)

	body := `{"name":"renamed","conditions":[{"field":"type","operator":"eq","value":"log.error"}]}`
	recorder := doRequest(router, http.MethodPut, "/v1/signal-rules/rule_missing", body, "user-1")
	require.Equal(t, http.StatusNotFound, recorder.Code)
}

// TestUpdateSignalRuleRejectsInvalidRule proves an invalid update answers 400.
func TestUpdateSignalRuleRejectsInvalidRule(t *testing.T) {
	existing := matchingRule("rule_a", 10)
	router := newSignalRouter(&fakeRuleStore{getRule: &existing}, &fakeStore{}, true)

	recorder := doRequest(router, http.MethodPut, "/v1/signal-rules/rule_a", `{"name":"empty"}`, "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope utils.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeRuleInvalid, envelope.Code)
}

// TestDeleteSignalRuleReturnsDeleted proves a successful delete answers 200.
func TestDeleteSignalRuleReturnsDeleted(t *testing.T) {
	rules := &fakeRuleStore{}
	router := newSignalRouter(rules, &fakeStore{}, true)

	recorder := doRequest(router, http.MethodDelete, "/v1/signal-rules/rule_a", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, []string{"rule_a"}, rules.deleted)
}

// TestDeleteSignalRuleReturnsNotFound proves deleting an unknown rule answers 404.
func TestDeleteSignalRuleReturnsNotFound(t *testing.T) {
	rules := &fakeRuleStore{deleteErr: repositories.ErrSignalRuleNotFound}
	router := newSignalRouter(rules, &fakeStore{}, true)

	recorder := doRequest(router, http.MethodDelete, "/v1/signal-rules/rule_missing", "", "user-1")
	require.Equal(t, http.StatusNotFound, recorder.Code)
}

// TestListSignalRulesReturnsEveryRule proves the list includes disabled rules and
// reports the total.
func TestListSignalRulesReturnsEveryRule(t *testing.T) {
	disabled := matchingRule("rule_off", 10)
	disabled.Enabled = false

	rules := &fakeRuleStore{listRules: []models.SignalRule{matchingRule("rule_on", 20), disabled}}
	router := newSignalRouter(rules, &fakeStore{}, true)

	recorder := doRequest(router, http.MethodGet, "/v1/signal-rules", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope struct {
		Data struct {
			List  []models.SignalRule `json:"list"`
			Total int                 `json:"total"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, 2, envelope.Data.Total)
	require.Len(t, envelope.Data.List, 2)
	assert.False(t, envelope.Data.List[1].Enabled)
}

// TestListSignalRulesReportsUnavailableOnStoreFailure proves a read failure is
// reported as unavailable instead of an empty list.
func TestListSignalRulesReportsUnavailableOnStoreFailure(t *testing.T) {
	rules := &fakeRuleStore{listErr: errors.New("connection reset")}
	router := newSignalRouter(rules, &fakeStore{}, true)

	recorder := doRequest(router, http.MethodGet, "/v1/signal-rules", "", "user-1")
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)

	var envelope utils.Response
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeUnavailable, envelope.Code)
}

// TestSignalRoutesRequireIdentity proves every signal route refuses a request
// without an identity header.
func TestSignalRoutesRequireIdentity(t *testing.T) {
	router := newSignalRouter(&fakeRuleStore{}, &fakeStore{}, true)

	cases := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/v1/signals"},
		{http.MethodGet, "/v1/signal-rules"},
		{http.MethodPost, "/v1/signal-rules"},
		{http.MethodGet, "/v1/signal-rules/rule_a"},
		{http.MethodPut, "/v1/signal-rules/rule_a"},
		{http.MethodDelete, "/v1/signal-rules/rule_a"},
	}
	for _, testCase := range cases {
		recorder := doRequest(router, testCase.method, testCase.path, validSignalJSON, "")
		assert.Equal(t, http.StatusUnauthorized, recorder.Code,
			"%s %s must require an identity", testCase.method, testCase.path)
	}
}

// TestSignalRoutesRejectWhitespaceIdentity proves a whitespace-only header is
// treated as missing rather than as a valid identity.
func TestSignalRoutesRejectWhitespaceIdentity(t *testing.T) {
	router := newSignalRouter(&fakeRuleStore{}, &fakeStore{}, true)

	recorder := doRequest(router, http.MethodPost, "/v1/signals", validSignalJSON, "   ")
	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
}
