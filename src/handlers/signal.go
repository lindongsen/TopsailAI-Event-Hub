package handlers

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"event_hub/src/repositories"
	"event_hub/src/services"
	"event_hub/src/utils"
)

// SignalHandler serves signal intake and signal rule management.
type SignalHandler struct {
	service *services.SignalService
}

// NewSignalHandler builds the handler over the signal service.
func NewSignalHandler(service *services.SignalService) *SignalHandler {
	return &SignalHandler{service: service}
}

// Submit evaluates one raw signal against the enabled rules.
//
// A signal that matches no rule is a normal outcome, not an error: the response
// reports matched=false so a producer can tell the difference between "accepted
// and promoted" and "accepted and ignored".
func (h *SignalHandler) Submit(c *gin.Context) {
	body, err := readLimitedBody(c)
	if err != nil {
		utils.Fail(c, http.StatusBadRequest, utils.CodeInvalidRequest, err.Error())
		return
	}

	result, err := h.service.Submit(c.Request.Context(), body)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}

	status := http.StatusOK
	if result.Created {
		status = http.StatusCreated
	}
	c.JSON(status, utils.Response{
		Code:      utils.CodeOK,
		Message:   "success",
		Data:      result,
		RequestID: utils.RequestID(c),
		Timestamp: utils.NowMillis(),
	})
}

// CreateRule stores a new signal rule.
func (h *SignalHandler) CreateRule(c *gin.Context) {
	body, err := readLimitedBody(c)
	if err != nil {
		utils.Fail(c, http.StatusBadRequest, utils.CodeInvalidRequest, err.Error())
		return
	}

	rule, err := h.service.CreateRule(c.Request.Context(), body)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}

	c.JSON(http.StatusCreated, utils.Response{
		Code:      utils.CodeOK,
		Message:   "success",
		Data:      rule,
		RequestID: utils.RequestID(c),
		Timestamp: utils.NowMillis(),
	})
}

// UpdateRule replaces the mutable fields of a stored rule.
func (h *SignalHandler) UpdateRule(c *gin.Context) {
	body, err := readLimitedBody(c)
	if err != nil {
		utils.Fail(c, http.StatusBadRequest, utils.CodeInvalidRequest, err.Error())
		return
	}

	rule, err := h.service.UpdateRule(c.Request.Context(), c.Param("id"), body)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, rule)
}

// DeleteRule removes a stored rule.
func (h *SignalHandler) DeleteRule(c *gin.Context) {
	if err := h.service.DeleteRule(c.Request.Context(), c.Param("id")); err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, gin.H{"deleted": true})
}

// GetRule returns one stored rule.
func (h *SignalHandler) GetRule(c *gin.Context) {
	rule, err := h.service.GetRule(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, rule)
}

// ListRules returns every stored rule, including disabled ones.
func (h *SignalHandler) ListRules(c *gin.Context) {
	rules, err := h.service.ListRules(c.Request.Context())
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, gin.H{"list": rules, "total": len(rules)})
}

// writeServiceError maps a service error onto the documented envelope.
func (h *SignalHandler) writeServiceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, services.ErrInvalidSignal):
		utils.Fail(c, http.StatusBadRequest, utils.CodeInvalidRequest, err.Error())
	case errors.Is(err, services.ErrInvalidRule):
		utils.Fail(c, http.StatusBadRequest, utils.CodeRuleInvalid, err.Error())
	case errors.Is(err, repositories.ErrSignalRuleNotFound):
		utils.Fail(c, http.StatusNotFound, utils.CodeNotFound, "signal rule not found")
	case errors.Is(err, repositories.ErrRepositoryUnavailable):
		utils.Error("signal repository unavailable", map[string]any{
			"path":  c.Request.URL.Path,
			"error": err.Error(),
		})
		utils.Fail(c, http.StatusServiceUnavailable, utils.CodeUnavailable,
			"signal storage is unavailable")
	default:
		utils.Error("signal request failed", map[string]any{
			"path":  c.Request.URL.Path,
			"error": err.Error(),
		})
		utils.Fail(c, http.StatusServiceUnavailable, utils.CodeUnavailable,
			"signal storage is unavailable")
	}
}
