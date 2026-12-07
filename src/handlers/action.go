package handlers

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"event_hub/src/models"
	"event_hub/src/repositories"
	"event_hub/src/services"
	"event_hub/src/utils"
)

// ActionHandler serves channel and action rule management.
type ActionHandler struct {
	service *services.ActionService
}

// NewActionHandler builds the handler over the action service.
func NewActionHandler(service *services.ActionService) *ActionHandler {
	return &ActionHandler{service: service}
}

// CreateChannel stores a new channel.
func (h *ActionHandler) CreateChannel(c *gin.Context) {
	body, err := readLimitedBody(c)
	if err != nil {
		utils.Fail(c, http.StatusBadRequest, utils.CodeInvalidRequest, err.Error())
		return
	}

	channel, err := h.service.CreateChannel(c.Request.Context(), body)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}

	c.JSON(http.StatusCreated, utils.Response{
		Code:      utils.CodeOK,
		Message:   "success",
		Data:      channel.Public(),
		RequestID: utils.RequestID(c),
		Timestamp: utils.NowMillis(),
	})
}

// UpdateChannel replaces the mutable fields of a stored channel.
func (h *ActionHandler) UpdateChannel(c *gin.Context) {
	body, err := readLimitedBody(c)
	if err != nil {
		utils.Fail(c, http.StatusBadRequest, utils.CodeInvalidRequest, err.Error())
		return
	}

	channel, err := h.service.UpdateChannel(c.Request.Context(), c.Param("id"), body)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, channel.Public())
}

// DeleteChannel removes a stored channel.
func (h *ActionHandler) DeleteChannel(c *gin.Context) {
	if err := h.service.DeleteChannel(c.Request.Context(), c.Param("id")); err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, gin.H{"deleted": true})
}

// GetChannel returns one stored channel.
func (h *ActionHandler) GetChannel(c *gin.Context) {
	channel, err := h.service.GetChannel(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, channel.Public())
}

// ListChannels returns every stored channel, including disabled ones.
func (h *ActionHandler) ListChannels(c *gin.Context) {
	channels, err := h.service.ListChannels(c.Request.Context())
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	public := make([]*models.Channel, 0, len(channels))
	for _, channel := range channels {
		public = append(public, channel.Public())
	}
	utils.Success(c, gin.H{"list": public, "total": len(public)})
}

// CreateRule stores a new action rule.
func (h *ActionHandler) CreateRule(c *gin.Context) {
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
func (h *ActionHandler) UpdateRule(c *gin.Context) {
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
func (h *ActionHandler) DeleteRule(c *gin.Context) {
	if err := h.service.DeleteRule(c.Request.Context(), c.Param("id")); err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, gin.H{"deleted": true})
}

// GetRule returns one stored rule.
func (h *ActionHandler) GetRule(c *gin.Context) {
	rule, err := h.service.GetRule(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, rule)
}

// ListRules returns every stored rule, including disabled ones.
func (h *ActionHandler) ListRules(c *gin.Context) {
	rules, err := h.service.ListRules(c.Request.Context())
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, gin.H{"list": rules, "total": len(rules)})
}

// writeServiceError maps a service error onto the documented envelope.
func (h *ActionHandler) writeServiceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, services.ErrMalformedChannelBody),
		errors.Is(err, services.ErrMalformedActionRuleBody):
		utils.Fail(c, http.StatusBadRequest, utils.CodeInvalidRequest, err.Error())
	case errors.Is(err, services.ErrInvalidChannel),
		errors.Is(err, services.ErrInvalidActionRule),
		errors.Is(err, services.ErrChannelMissing):
		utils.Fail(c, http.StatusBadRequest, utils.CodeRuleInvalid, err.Error())
	case errors.Is(err, repositories.ErrChannelNotFound):
		utils.Fail(c, http.StatusNotFound, utils.CodeNotFound, "channel not found")
	case errors.Is(err, repositories.ErrActionRuleNotFound):
		utils.Fail(c, http.StatusNotFound, utils.CodeNotFound, "action rule not found")
	case errors.Is(err, repositories.ErrRepositoryUnavailable):
		utils.Error("action repository unavailable", map[string]any{
			"path":  c.Request.URL.Path,
			"error": err.Error(),
		})
		utils.Fail(c, http.StatusServiceUnavailable, utils.CodeUnavailable,
			"action storage is unavailable")
	default:
		utils.Error("action request failed", map[string]any{
			"path":  c.Request.URL.Path,
			"error": err.Error(),
		})
		utils.Fail(c, http.StatusServiceUnavailable, utils.CodeUnavailable,
			"action storage is unavailable")
	}
}
