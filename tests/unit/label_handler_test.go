package unit

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/handlers"
	"event_hub/src/middleware"
	"event_hub/src/services"
	"event_hub/src/utils"
)

// newLabelRouter builds the real label routes over a controllable store, so the
// handler paths are exercised without a database.
func newLabelRouter(rules services.LabelRuleStore) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(utils.RequestIDMiddleware())

	handler := handlers.NewLabelHandler(services.NewLabelService(rules))

	v1 := router.Group("/v1")
	v1.Use(middleware.RequireIdentity())
	v1.GET("/label-rules", handler.ListRules)
	v1.POST("/label-rules", handler.CreateRule)
	v1.GET("/label-rules/:id", handler.GetRule)
	v1.PUT("/label-rules/:id", handler.UpdateRule)
	v1.DELETE("/label-rules/:id", handler.DeleteRule)
	return router
}

// labelEnvelope is the documented response envelope for one label rule.
type labelEnvelope struct {
	Code int `json:"code"`
	Data struct {
		RuleID     string            `json:"rule_id"`
		Name       string            `json:"name"`
		Enabled    bool              `json:"enabled"`
		Priority   int               `json:"priority"`
		Labels     map[string]string `json:"labels"`
		Conditions []struct {
			Field    string `json:"field"`
			Operator string `json:"operator"`
			Value    string `json:"value"`
		} `json:"conditions"`
	} `json:"data"`
}

// labelListEnvelope is the documented response envelope for a rule list.
type labelListEnvelope struct {
	Code int `json:"code"`
	Data struct {
		List  []labelEnvelope `json:"list"`
		Total int             `json:"total"`
	} `json:"data"`
}

// TestCreateLabelRuleReturnsCreated proves a valid rule answers 201 with its
// identifier and stored definition.
func TestCreateLabelRuleReturnsCreated(t *testing.T) {
	router := newLabelRouter(newFakeLabelRuleStore())

	recorder := doRequest(router, http.MethodPost, "/v1/label-rules", string(validLabelRuleBody()), "user-1")
	require.Equal(t, http.StatusCreated, recorder.Code)

	var envelope labelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeOK, envelope.Code)
	assert.Contains(t, envelope.Data.RuleID, "lrule_")
	assert.Equal(t, "high risk login", envelope.Data.Name)
	assert.True(t, envelope.Data.Enabled)
	assert.Equal(t, "high", envelope.Data.Labels["risk"])
	require.Len(t, envelope.Data.Conditions, 1)
	assert.Equal(t, "type", envelope.Data.Conditions[0].Field)
}

// TestCreateLabelRuleRejectsInvalidRule proves a rule with no labels answers 400
// with the rule-invalid business code.
func TestCreateLabelRuleRejectsInvalidRule(t *testing.T) {
	router := newLabelRouter(newFakeLabelRuleStore())

	body := []byte(`{"name":"x","conditions":[{"field":"type","operator":"eq","value":"a"}]}`)
	recorder := doRequest(router, http.MethodPost, "/v1/label-rules", string(body), "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope labelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeRuleInvalid, envelope.Code)
}

// TestCreateLabelRuleRejectsMalformedBody proves a non-JSON body answers 400.
func TestCreateLabelRuleRejectsMalformedBody(t *testing.T) {
	router := newLabelRouter(newFakeLabelRuleStore())

	recorder := doRequest(router, http.MethodPost, "/v1/label-rules", "not json", "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope labelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeInvalidRequest, envelope.Code)
}

// TestGetLabelRuleReturnsRule proves a stored rule is readable by identifier.
func TestGetLabelRuleReturnsRule(t *testing.T) {
	store := newFakeLabelRuleStore()
	router := newLabelRouter(store)

	created := doRequest(router, http.MethodPost, "/v1/label-rules", string(validLabelRuleBody()), "user-1")
	require.Equal(t, http.StatusCreated, created.Code)

	var createdEnvelope labelEnvelope
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &createdEnvelope))

	recorder := doRequest(router, http.MethodGet, "/v1/label-rules/"+createdEnvelope.Data.RuleID, "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope labelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, createdEnvelope.Data.RuleID, envelope.Data.RuleID)
}

// TestGetLabelRuleReturnsNotFound proves an unknown identifier answers 404.
func TestGetLabelRuleReturnsNotFound(t *testing.T) {
	router := newLabelRouter(newFakeLabelRuleStore())

	recorder := doRequest(router, http.MethodGet, "/v1/label-rules/lrule_missing", "", "user-1")
	require.Equal(t, http.StatusNotFound, recorder.Code)

	var envelope labelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeNotFound, envelope.Code)
}

// TestUpdateLabelRuleReplacesFields proves an update changes the mutable fields
// and keeps the identifier.
func TestUpdateLabelRuleReplacesFields(t *testing.T) {
	store := newFakeLabelRuleStore()
	router := newLabelRouter(store)

	created := doRequest(router, http.MethodPost, "/v1/label-rules", string(validLabelRuleBody()), "user-1")
	require.Equal(t, http.StatusCreated, created.Code)

	var createdEnvelope labelEnvelope
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &createdEnvelope))

	body := []byte(`{
		"name": "renamed",
		"priority": 20,
		"conditions": [{"field":"type","operator":"eq","value":"auth.logout"}],
		"labels": {"risk":"low"}
	}`)
	recorder := doRequest(router, http.MethodPut, "/v1/label-rules/"+createdEnvelope.Data.RuleID, string(body), "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope labelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, createdEnvelope.Data.RuleID, envelope.Data.RuleID)
	assert.Equal(t, "renamed", envelope.Data.Name)
	assert.Equal(t, 20, envelope.Data.Priority)
	assert.Equal(t, "low", envelope.Data.Labels["risk"])
}

// TestUpdateLabelRuleReturnsNotFound proves updating an unknown rule answers 404.
func TestUpdateLabelRuleReturnsNotFound(t *testing.T) {
	router := newLabelRouter(newFakeLabelRuleStore())

	recorder := doRequest(router, http.MethodPut, "/v1/label-rules/lrule_missing", string(validLabelRuleBody()), "user-1")
	require.Equal(t, http.StatusNotFound, recorder.Code)
}

// TestDeleteLabelRuleRemovesRule proves a delete answers 200 and the rule is gone.
func TestDeleteLabelRuleRemovesRule(t *testing.T) {
	store := newFakeLabelRuleStore()
	router := newLabelRouter(store)

	created := doRequest(router, http.MethodPost, "/v1/label-rules", string(validLabelRuleBody()), "user-1")
	require.Equal(t, http.StatusCreated, created.Code)

	var createdEnvelope labelEnvelope
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &createdEnvelope))

	recorder := doRequest(router, http.MethodDelete, "/v1/label-rules/"+createdEnvelope.Data.RuleID, "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	after := doRequest(router, http.MethodGet, "/v1/label-rules/"+createdEnvelope.Data.RuleID, "", "user-1")
	require.Equal(t, http.StatusNotFound, after.Code)
}

// TestDeleteLabelRuleReturnsNotFound proves deleting an unknown rule answers 404.
func TestDeleteLabelRuleReturnsNotFound(t *testing.T) {
	router := newLabelRouter(newFakeLabelRuleStore())

	recorder := doRequest(router, http.MethodDelete, "/v1/label-rules/lrule_missing", "", "user-1")
	require.Equal(t, http.StatusNotFound, recorder.Code)
}

// TestListLabelRulesReturnsEveryRule proves the list includes disabled rules.
func TestListLabelRulesReturnsEveryRule(t *testing.T) {
	store := newFakeLabelRuleStore()
	router := newLabelRouter(store)

	first := doRequest(router, http.MethodPost, "/v1/label-rules", string(validLabelRuleBody()), "user-1")
	require.Equal(t, http.StatusCreated, first.Code)

	disabledBody := []byte(`{
		"name": "off",
		"enabled": false,
		"conditions": [{"field":"type","operator":"eq","value":"x"}],
		"labels": {"a":"b"}
	}`)
	second := doRequest(router, http.MethodPost, "/v1/label-rules", string(disabledBody), "user-1")
	require.Equal(t, http.StatusCreated, second.Code)

	recorder := doRequest(router, http.MethodGet, "/v1/label-rules", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope labelListEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, 2, envelope.Data.Total)
	assert.Len(t, envelope.Data.List, 2)
}

// TestLabelRoutesRequireIdentity proves every label route rejects a request with
// no caller identity.
func TestLabelRoutesRequireIdentity(t *testing.T) {
	router := newLabelRouter(newFakeLabelRuleStore())

	cases := []struct {
		method string
		path   string
		body   []byte
	}{
		{http.MethodGet, "/v1/label-rules", nil},
		{http.MethodPost, "/v1/label-rules", validLabelRuleBody()},
		{http.MethodGet, "/v1/label-rules/lrule_x", nil},
		{http.MethodPut, "/v1/label-rules/lrule_x", validLabelRuleBody()},
		{http.MethodDelete, "/v1/label-rules/lrule_x", nil},
	}

	for _, testCase := range cases {
		recorder := doRequest(router, testCase.method, testCase.path, string(testCase.body), "")
		assert.Equal(t, http.StatusUnauthorized, recorder.Code,
			"%s %s must reject a request without identity", testCase.method, testCase.path)
	}
}

// TestLabelRoutesRejectWhitespaceIdentity proves a whitespace-only identity is
// treated as missing.
func TestLabelRoutesRejectWhitespaceIdentity(t *testing.T) {
	router := newLabelRouter(newFakeLabelRuleStore())

	recorder := doRequest(router, http.MethodGet, "/v1/label-rules", "", "   ")
	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
}
