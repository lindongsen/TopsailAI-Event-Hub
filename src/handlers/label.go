package handlers

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"event_hub/src/repositories"
	"event_hub/src/services"
	"event_hub/src/utils"
)

// LabelHandler serves label rule management.
type LabelHandler struct {
	service *services.LabelService
}

// NewLabelHandler builds the handler over the label service.
func NewLabelHandler(service *services.LabelService) *LabelHandler {
	return &LabelHandler{service: service}
}

// CreateRule stores a new label rule.
func (h *LabelHandler) CreateRule(c *gin.Context) {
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
func (h *LabelHandler) UpdateRule(c *gin.Context) {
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
func (h *LabelHandler) DeleteRule(c *gin.Context) {
	if err := h.service.DeleteRule(c.Request.Context(), c.Param("id")); err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, gin.H{"deleted": true})
}

// GetRule returns one stored rule.
func (h *LabelHandler) GetRule(c *gin.Context) {
	rule, err := h.service.GetRule(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, rule)
}

// ListRules returns every stored rule, including disabled ones.
func (h *LabelHandler) ListRules(c *gin.Context) {
	rules, err := h.service.ListRules(c.Request.Context())
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, gin.H{"list": rules, "total": len(rules)})
}

// writeServiceError maps a service error onto the documented envelope.
func (h *LabelHandler) writeServiceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, services.ErrMalformedLabelRuleBody):
		utils.Fail(c, http.StatusBadRequest, utils.CodeInvalidRequest, err.Error())
	case errors.Is(err, services.ErrInvalidLabelRule):
		utils.Fail(c, http.StatusBadRequest, utils.CodeRuleInvalid, err.Error())
	case errors.Is(err, repositories.ErrLabelRuleNotFound):
		utils.Fail(c, http.StatusNotFound, utils.CodeNotFound, "label rule not found")
	case errors.Is(err, repositories.ErrRepositoryUnavailable):
		utils.Error("label repository unavailable", map[string]any{
			"path":  c.Request.URL.Path,
			"error": err.Error(),
		})
		utils.Fail(c, http.StatusServiceUnavailable, utils.CodeUnavailable,
			"label storage is unavailable")
	default:
		utils.Error("label request failed", map[string]any{
			"path":  c.Request.URL.Path,
			"error": err.Error(),
		})
		utils.Fail(c, http.StatusServiceUnavailable, utils.CodeUnavailable,
			"label storage is unavailable")
	}
}
