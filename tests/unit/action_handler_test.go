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
	"event_hub/src/repositories"
	"event_hub/src/services"
	"event_hub/src/utils"
)

// newActionRouter builds the real action routes over controllable stores, so the
// handler paths are exercised without a database.
//
// The validator is optional so the existing cases keep their meaning: a router
// built without one exercises the shape checks alone.
func newActionRouter(channels services.ChannelStore, rules services.ActionRuleStore, validator ...services.ChannelValidator) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(utils.RequestIDMiddleware())

	service := services.NewActionService(channels, rules)
	if len(validator) > 0 && validator[0] != nil {
		service.WithChannelValidator(validator[0])
	}
	handler := handlers.NewActionHandler(service)

	v1 := router.Group("/v1")
	v1.Use(middleware.RequireIdentity())
	v1.GET("/channels", handler.ListChannels)
	v1.POST("/channels", handler.CreateChannel)
	v1.GET("/channels/:id", handler.GetChannel)
	v1.PUT("/channels/:id", handler.UpdateChannel)
	v1.DELETE("/channels/:id", handler.DeleteChannel)
	v1.GET("/action-rules", handler.ListRules)
	v1.POST("/action-rules", handler.CreateRule)
	v1.GET("/action-rules/:id", handler.GetRule)
	v1.PUT("/action-rules/:id", handler.UpdateRule)
	v1.DELETE("/action-rules/:id", handler.DeleteRule)
	return router
}

// actionEnvelope is the documented response envelope for one action rule.
type actionEnvelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		RuleID    string `json:"rule_id"`
		Name      string `json:"name"`
		Enabled   bool   `json:"enabled"`
		Priority  int    `json:"priority"`
		ChannelID string `json:"channel_id"`
	} `json:"data"`
}

// channelEnvelope is the documented response envelope for one channel.
type channelEnvelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		ChannelID string            `json:"channel_id"`
		Name      string            `json:"name"`
		Kind      string            `json:"kind"`
		Config    map[string]string `json:"config"`
		Enabled   bool              `json:"enabled"`
	} `json:"data"`
}

// actionListEnvelope is the documented response envelope for a rule list.
type actionListEnvelope struct {
	Code int `json:"code"`
	Data struct {
		List  []actionEnvelope `json:"list"`
		Total int              `json:"total"`
	} `json:"data"`
}

// TestCreateChannelHandlerReturnsCreated proves a valid channel is stored and
// reported with 201.
func TestCreateChannelHandlerReturnsCreated(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	recorder := doRequest(router, http.MethodPost, "/v1/channels",
		string(channelBody("risk hook", "https://example.test/hook")), "user-1")
	require.Equal(t, http.StatusCreated, recorder.Code)

	var envelope channelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeOK, envelope.Code)
	assert.Contains(t, envelope.Data.ChannelID, "chan_")
	assert.Equal(t, "webhook", envelope.Data.Kind)
	assert.Equal(t, "https://example.test/hook", envelope.Data.Config["url"])
}

// TestCreateChannelHandlerRejectsInvalidChannel proves a channel the owning
// adaptor refuses reports 400 with the rule code.
func TestCreateChannelHandlerRejectsInvalidChannel(t *testing.T) {
	validator := newFakeChannelValidator("webhook")
	validator.err = errors.New("url is required")
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore(), validator)

	recorder := doRequest(router, http.MethodPost, "/v1/channels",
		`{"name":"x","kind":"webhook","config":{}}`, "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope channelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeRuleInvalid, envelope.Code)
}

// TestCreateChannelHandlerRejectsMalformedBody proves a non-JSON body reports
// 400 with the invalid-request code.
func TestCreateChannelHandlerRejectsMalformedBody(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	recorder := doRequest(router, http.MethodPost, "/v1/channels", "not json", "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope channelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeInvalidRequest, envelope.Code)
}

// TestCreateChannelHandlerRejectsMissingName proves a channel with no name reports
// 400 with the invalid-request code rather than the rule code.
//
// A missing name is a request that cannot be understood, not a channel that cannot
// be delivered to. Reporting the rule code here would make the code name lie and
// would leave a caller unable to tell a malformed request from an unusable one.
func TestCreateChannelHandlerRejectsMissingName(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	recorder := doRequest(router, http.MethodPost, "/v1/channels",
		`{"kind":"webhook","config":{"url":"https://example.test/a"}}`, "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope channelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeInvalidRequest, envelope.Code)
	assert.Contains(t, envelope.Message, "name is required")
}

// TestCreateChannelHandlerRejectsUnknownKind proves a kind no adaptor owns
// reports 400 with the rule code.
//
// The kind is no longer a closed enum, so "unsupported" now means the deployment
// has no adaptor for it. The rule code stays correct: the request parsed but
// describes a channel that cannot be delivered to.
func TestCreateChannelHandlerRejectsUnknownKind(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore(),
		newFakeChannelValidator("webhook"))

	recorder := doRequest(router, http.MethodPost, "/v1/channels",
		`{"name":"x","kind":"email","config":{"url":"https://example.test/a"}}`, "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope channelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeRuleInvalid, envelope.Code)
}

// TestUpdateChannelHandlerRejectsMissingName proves an update that drops the name
// reports the invalid-request code and leaves the stored channel unchanged.
func TestUpdateChannelHandlerRejectsMissingName(t *testing.T) {
	channels := newFakeChannelStore()
	router := newActionRouter(channels, newFakeActionRuleStore())

	created := doRequest(router, http.MethodPost, "/v1/channels",
		string(channelBody("hook", "https://example.test/a")), "user-1")
	require.Equal(t, http.StatusCreated, created.Code)

	var stored channelEnvelope
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &stored))

	recorder := doRequest(router, http.MethodPut, "/v1/channels/"+stored.Data.ChannelID,
		`{"kind":"webhook","config":{"url":"https://example.test/a"}}`, "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope channelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeInvalidRequest, envelope.Code)

	read := doRequest(router, http.MethodGet, "/v1/channels/"+stored.Data.ChannelID, "", "user-1")
	require.Equal(t, http.StatusOK, read.Code)

	var after channelEnvelope
	require.NoError(t, json.Unmarshal(read.Body.Bytes(), &after))
	assert.Equal(t, "hook", after.Data.Name)
}

// TestGetChannelHandlerReturnsStoredChannel proves a stored channel is readable.
func TestGetChannelHandlerReturnsStoredChannel(t *testing.T) {
	channels := newFakeChannelStore()
	router := newActionRouter(channels, newFakeActionRuleStore())

	created := doRequest(router, http.MethodPost, "/v1/channels",
		string(channelBody("hook", "https://example.test/a")), "user-1")
	require.Equal(t, http.StatusCreated, created.Code)

	var envelope channelEnvelope
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &envelope))

	recorder := doRequest(router, http.MethodGet, "/v1/channels/"+envelope.Data.ChannelID, "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var fetched channelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &fetched))
	assert.Equal(t, envelope.Data.ChannelID, fetched.Data.ChannelID)
}

// TestGetChannelHandlerMissingReturnsNotFound proves an unknown identifier
// reports 404 with the not-found code.
func TestGetChannelHandlerMissingReturnsNotFound(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	recorder := doRequest(router, http.MethodGet, "/v1/channels/chan_missing", "", "user-1")
	require.Equal(t, http.StatusNotFound, recorder.Code)

	var envelope channelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeNotFound, envelope.Code)
}

// TestUpdateChannelHandlerReplacesFields proves an update is applied and reported.
func TestUpdateChannelHandlerReplacesFields(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	created := doRequest(router, http.MethodPost, "/v1/channels",
		string(channelBody("first", "https://example.test/a")), "user-1")
	require.Equal(t, http.StatusCreated, created.Code)

	var envelope channelEnvelope
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &envelope))

	recorder := doRequest(router, http.MethodPut, "/v1/channels/"+envelope.Data.ChannelID,
		string(channelBody("second", "https://example.test/b")), "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var updated channelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &updated))
	assert.Equal(t, "second", updated.Data.Name)
	assert.Equal(t, "https://example.test/b", updated.Data.Config["url"])
}

// TestDeleteChannelHandlerRemovesChannel proves a delete succeeds and a second
// delete reports 404.
func TestDeleteChannelHandlerRemovesChannel(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	created := doRequest(router, http.MethodPost, "/v1/channels",
		string(channelBody("hook", "https://example.test/a")), "user-1")
	require.Equal(t, http.StatusCreated, created.Code)

	var envelope channelEnvelope
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &envelope))

	recorder := doRequest(router, http.MethodDelete, "/v1/channels/"+envelope.Data.ChannelID, "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	again := doRequest(router, http.MethodDelete, "/v1/channels/"+envelope.Data.ChannelID, "", "user-1")
	require.Equal(t, http.StatusNotFound, again.Code)
}

// TestListChannelsHandlerReturnsTotal proves the list reports the documented
// shape with a total.
func TestListChannelsHandlerReturnsTotal(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	created := doRequest(router, http.MethodPost, "/v1/channels",
		string(channelBody("hook", "https://example.test/a")), "user-1")
	require.Equal(t, http.StatusCreated, created.Code)

	recorder := doRequest(router, http.MethodGet, "/v1/channels", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope struct {
		Code int `json:"code"`
		Data struct {
			List  []channelEnvelope `json:"list"`
			Total int               `json:"total"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, 1, envelope.Data.Total)
	require.Len(t, envelope.Data.List, 1)
}

// TestCreateActionRuleHandlerReturnsCreated proves a valid rule is stored and
// reported with 201.
func TestCreateActionRuleHandlerReturnsCreated(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	created := doRequest(router, http.MethodPost, "/v1/channels",
		string(channelBody("hook", "https://example.test/a")), "user-1")
	require.Equal(t, http.StatusCreated, created.Code)

	var channel channelEnvelope
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &channel))

	recorder := doRequest(router, http.MethodPost, "/v1/action-rules",
		string(actionRuleBody("high risk", channel.Data.ChannelID)), "user-1")
	require.Equal(t, http.StatusCreated, recorder.Code)

	var envelope actionEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeOK, envelope.Code)
	assert.Contains(t, envelope.Data.RuleID, "arule_")
	assert.Equal(t, channel.Data.ChannelID, envelope.Data.ChannelID)
}

// TestCreateActionRuleHandlerRejectsMissingChannel proves a rule naming a channel
// that does not exist reports 400 with the rule code.
func TestCreateActionRuleHandlerRejectsMissingChannel(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	recorder := doRequest(router, http.MethodPost, "/v1/action-rules",
		string(actionRuleBody("high risk", "chan_missing")), "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope actionEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeRuleInvalid, envelope.Code)
}

// TestCreateActionRuleHandlerRejectsMalformedBody proves a non-JSON body reports
// 400 with the invalid-request code.
func TestCreateActionRuleHandlerRejectsMalformedBody(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	recorder := doRequest(router, http.MethodPost, "/v1/action-rules", "not json", "user-1")
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var envelope actionEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeInvalidRequest, envelope.Code)
}

// TestGetActionRuleHandlerMissingReturnsNotFound proves an unknown identifier
// reports 404.
func TestGetActionRuleHandlerMissingReturnsNotFound(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	recorder := doRequest(router, http.MethodGet, "/v1/action-rules/arule_missing", "", "user-1")
	require.Equal(t, http.StatusNotFound, recorder.Code)

	var envelope actionEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeNotFound, envelope.Code)
}

// TestUpdateActionRuleHandlerReplacesFields proves an update is applied.
func TestUpdateActionRuleHandlerReplacesFields(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	created := doRequest(router, http.MethodPost, "/v1/channels",
		string(channelBody("hook", "https://example.test/a")), "user-1")
	require.Equal(t, http.StatusCreated, created.Code)

	var channel channelEnvelope
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &channel))

	ruleCreated := doRequest(router, http.MethodPost, "/v1/action-rules",
		string(actionRuleBody("first", channel.Data.ChannelID)), "user-1")
	require.Equal(t, http.StatusCreated, ruleCreated.Code)

	var rule actionEnvelope
	require.NoError(t, json.Unmarshal(ruleCreated.Body.Bytes(), &rule))

	recorder := doRequest(router, http.MethodPut, "/v1/action-rules/"+rule.Data.RuleID,
		string(actionRuleBody("second", channel.Data.ChannelID)), "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var updated actionEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &updated))
	assert.Equal(t, "second", updated.Data.Name)
}

// TestDeleteActionRuleHandlerRemovesRule proves a delete succeeds and a second
// delete reports 404.
func TestDeleteActionRuleHandlerRemovesRule(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	created := doRequest(router, http.MethodPost, "/v1/channels",
		string(channelBody("hook", "https://example.test/a")), "user-1")
	require.Equal(t, http.StatusCreated, created.Code)

	var channel channelEnvelope
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &channel))

	ruleCreated := doRequest(router, http.MethodPost, "/v1/action-rules",
		string(actionRuleBody("high", channel.Data.ChannelID)), "user-1")
	require.Equal(t, http.StatusCreated, ruleCreated.Code)

	var rule actionEnvelope
	require.NoError(t, json.Unmarshal(ruleCreated.Body.Bytes(), &rule))

	recorder := doRequest(router, http.MethodDelete, "/v1/action-rules/"+rule.Data.RuleID, "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	again := doRequest(router, http.MethodDelete, "/v1/action-rules/"+rule.Data.RuleID, "", "user-1")
	require.Equal(t, http.StatusNotFound, again.Code)
}

// TestListActionRulesHandlerReturnsTotal proves the list reports the documented
// shape with a total.
func TestListActionRulesHandlerReturnsTotal(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	created := doRequest(router, http.MethodPost, "/v1/channels",
		string(channelBody("hook", "https://example.test/a")), "user-1")
	require.Equal(t, http.StatusCreated, created.Code)

	var channel channelEnvelope
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &channel))

	ruleCreated := doRequest(router, http.MethodPost, "/v1/action-rules",
		string(actionRuleBody("high", channel.Data.ChannelID)), "user-1")
	require.Equal(t, http.StatusCreated, ruleCreated.Code)

	recorder := doRequest(router, http.MethodGet, "/v1/action-rules", "", "user-1")
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope actionListEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, 1, envelope.Data.Total)
	require.Len(t, envelope.Data.List, 1)
}

// TestActionRoutesRequireIdentity proves every action endpoint refuses a request
// without a caller identity.
func TestActionRoutesRequireIdentity(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	requests := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v1/channels"},
		{http.MethodPost, "/v1/channels"},
		{http.MethodGet, "/v1/channels/chan_1"},
		{http.MethodPut, "/v1/channels/chan_1"},
		{http.MethodDelete, "/v1/channels/chan_1"},
		{http.MethodGet, "/v1/action-rules"},
		{http.MethodPost, "/v1/action-rules"},
		{http.MethodGet, "/v1/action-rules/arule_1"},
		{http.MethodPut, "/v1/action-rules/arule_1"},
		{http.MethodDelete, "/v1/action-rules/arule_1"},
	}

	for _, request := range requests {
		t.Run(request.method+" "+request.path, func(t *testing.T) {
			recorder := doRequest(router, request.method, request.path, "", "")
			require.Equal(t, http.StatusUnauthorized, recorder.Code)

			var envelope channelEnvelope
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
			assert.Equal(t, utils.CodeUnauthorized, envelope.Code)
		})
	}
}

// TestActionRoutesRejectWhitespaceIdentity proves a whitespace-only identity is
// treated as missing rather than normalized into a valid one.
func TestActionRoutesRejectWhitespaceIdentity(t *testing.T) {
	router := newActionRouter(newFakeChannelStore(), newFakeActionRuleStore())

	recorder := doRequest(router, http.MethodGet, "/v1/channels", "", "   ")
	require.Equal(t, http.StatusUnauthorized, recorder.Code)
}

// TestActionHandlerReportsUnavailableStorage proves a store outage is reported as
// 503 rather than as a missing resource.
func TestActionHandlerReportsUnavailableStorage(t *testing.T) {
	channels := newFakeChannelStore()
	channels.listErr = repositories.ErrRepositoryUnavailable
	router := newActionRouter(channels, newFakeActionRuleStore())

	recorder := doRequest(router, http.MethodGet, "/v1/channels", "", "user-1")
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)

	var envelope channelEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope))
	assert.Equal(t, utils.CodeUnavailable, envelope.Code)
}
