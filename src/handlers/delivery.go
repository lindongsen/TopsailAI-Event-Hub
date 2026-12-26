package handlers

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"event_hub/src/models"
	"event_hub/src/repositories"
	"event_hub/src/services"
	"event_hub/src/utils"
)

// DeliveryHandler serves delivery queries.
//
// It exposes no create endpoint on purpose: a delivery row is created only by the
// intake path, inside the transaction that stores the event. Letting a caller
// create one directly would allow a delivery with no event behind it.
type DeliveryHandler struct {
	service          *services.DeliveryService
	defaultListLimit int
	maxListLimit     int
}

// NewDeliveryHandler builds the handler over the delivery service.
func NewDeliveryHandler(service *services.DeliveryService, defaultListLimit, maxListLimit int) *DeliveryHandler {
	return &DeliveryHandler{
		service:          service,
		defaultListLimit: defaultListLimit,
		maxListLimit:     maxListLimit,
	}
}

// List returns stored deliveries matching the query.
func (h *DeliveryHandler) List(c *gin.Context) {
	filter := models.DeliveryFilter{
		EventID:      c.Query("event_id"),
		ChannelID:    c.Query("channel_id"),
		ActionRuleID: c.Query("action_rule_id"),
		Status:       c.Query("status"),
		ResultStatus: c.Query("result_status"),
		Limit:        h.defaultListLimit,
	}

	// The result status is a closed set. An unknown value would silently match
	// nothing, which reads as "no failures" to an operator looking for them, so
	// it is refused instead.
	if filter.ResultStatus != "" &&
		filter.ResultStatus != models.DeliveryResultSuccess &&
		filter.ResultStatus != models.DeliveryResultFailure {
		utils.Fail(c, http.StatusBadRequest, utils.CodeInvalidRequest,
			"result_status must be 'success' or 'failure'")
		return
	}

	if raw := c.Query("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			utils.Fail(c, http.StatusBadRequest, utils.CodeInvalidRequest,
				"limit must be a positive integer")
			return
		}
		if parsed > h.maxListLimit {
			parsed = h.maxListLimit
		}
		filter.Limit = parsed
	}

	if raw := c.Query("offset"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			utils.Fail(c, http.StatusBadRequest, utils.CodeInvalidRequest,
				"offset must be a non-negative integer")
			return
		}
		filter.Offset = parsed
	}

	deliveries, total, err := h.service.List(c.Request.Context(), filter)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}

	utils.Success(c, gin.H{
		"list":   deliveries,
		"total":  total,
		"offset": filter.Offset,
		"limit":  filter.Limit,
	})
}

// Get returns one stored delivery.
func (h *DeliveryHandler) Get(c *gin.Context) {
	delivery, err := h.service.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, delivery)
}

// writeServiceError maps a service error onto the documented envelope.
func (h *DeliveryHandler) writeServiceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, repositories.ErrDeliveryNotFound):
		utils.Fail(c, http.StatusNotFound, utils.CodeNotFound, "delivery not found")
	case errors.Is(err, repositories.ErrRepositoryUnavailable):
		utils.Error("delivery repository unavailable", map[string]any{
			"path":  c.Request.URL.Path,
			"error": err.Error(),
		})
		utils.Fail(c, http.StatusServiceUnavailable, utils.CodeUnavailable,
			"delivery storage is unavailable")
	default:
		utils.Error("delivery request failed", map[string]any{
			"path":  c.Request.URL.Path,
			"error": err.Error(),
		})
		utils.Fail(c, http.StatusServiceUnavailable, utils.CodeUnavailable,
			"delivery storage is unavailable")
	}
}
