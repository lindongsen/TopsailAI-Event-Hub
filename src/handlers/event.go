package handlers

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"event_hub/src/models"
	"event_hub/src/repositories"
	"event_hub/src/services"
	"event_hub/src/utils"
)

// maxEventBodyBytes bounds an intake payload. An unbounded read would let one
// caller exhaust memory, so the limit is enforced before parsing.
const maxEventBodyBytes = 1 << 20

// EventHandler serves event intake and query endpoints.
type EventHandler struct {
	service          *services.EventService
	defaultListLimit int
	maxListLimit     int

	// redactFields holds the configured additions to the built-in redaction
	// list. It is empty unless the deployment adds names, because the built-in
	// list lives in one place and a second copy here would drift.
	redactFields []string
}

// NewEventHandler builds the handler over the event service.
func NewEventHandler(service *services.EventService, defaultListLimit, maxListLimit int) *EventHandler {
	return &EventHandler{
		service:          service,
		defaultListLimit: defaultListLimit,
		maxListLimit:     maxListLimit,
	}
}

// WithRedaction attaches the configured redaction additions.
//
// It is a setter rather than a constructor argument for the same reason the
// metrics recorder is: the list is optional, and every existing caller would
// otherwise have to pass nil. It returns the handler so the wiring reads as one
// expression.
func (h *EventHandler) WithRedaction(extra []string) *EventHandler {
	h.redactFields = extra
	return h
}

// redactEvent returns a copy of the event whose payload is safe to return.
//
// The copy is deliberate: the stored value must stay intact, and a caller that
// later needs the original payload must not receive a rewritten one. Redaction
// is a presentation step, so it produces a new record rather than editing the
// one it was given.
func (h *EventHandler) redactEvent(event *models.Event) *models.Event {
	if event == nil {
		return nil
	}

	masked := *event
	if masked.Data != "" {
		masked.Data = string(utils.RedactPayload([]byte(masked.Data), h.redactFields))
	}
	return &masked
}

// redactEvents applies redaction to a list, preserving order and length.
func (h *EventHandler) redactEvents(events []models.Event) []models.Event {
	if len(events) == 0 {
		return events
	}

	masked := make([]models.Event, 0, len(events))
	for index := range events {
		masked = append(masked, *h.redactEvent(&events[index]))
	}
	return masked
}

// Create stores one directly submitted event.
func (h *EventHandler) Create(c *gin.Context) {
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

	status := http.StatusCreated
	if !result.Created {
		// A duplicate submission is not a new resource, so it reports 200 while
		// still returning the stable identifier the producer already holds.
		status = http.StatusOK
	}
	c.JSON(status, utils.Response{
		Code:      utils.CodeOK,
		Message:   "success",
		Data:      result,
		RequestID: utils.RequestID(c),
		Timestamp: utils.NowMillis(),
	})
}

// CreateBatch stores several events, reporting each item independently.
func (h *EventHandler) CreateBatch(c *gin.Context) {
	body, err := readLimitedBody(c)
	if err != nil {
		utils.Fail(c, http.StatusBadRequest, utils.CodeInvalidRequest, err.Error())
		return
	}

	result, err := h.service.SubmitBatch(c.Request.Context(), body)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}

	// A batch with failures is still a completed request: the caller needs the
	// per-item outcome, so the response is 200 with the counts in the payload.
	utils.Success(c, result)
}

// Get returns one stored event.
func (h *EventHandler) Get(c *gin.Context) {
	event, err := h.service.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, h.redactEvent(event))
}

// List returns stored events matching the query parameters.
func (h *EventHandler) List(c *gin.Context) {
	filter, err := h.parseListFilter(c)
	if err != nil {
		utils.Fail(c, http.StatusBadRequest, utils.CodeInvalidRequest, err.Error())
		return
	}

	events, total, err := h.service.List(c.Request.Context(), filter)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}

	utils.Success(c, gin.H{
		"list":   h.redactEvents(events),
		"total":  total,
		"offset": filter.Offset,
		"limit":  filter.Limit,
	})
}

// Facets returns the distinct filter values present in stored events, so a
// client can offer dropdowns instead of free-text filters.
func (h *EventHandler) Facets(c *gin.Context) {
	facets, err := h.service.Facets(c.Request.Context())
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	utils.Success(c, facets)
}

// parseListFilter reads and validates the supported query dimensions.
func (h *EventHandler) parseListFilter(c *gin.Context) (models.ListFilter, error) {
	filter := models.ListFilter{
		Type:       strings.TrimSpace(c.Query("type")),
		Source:     strings.TrimSpace(c.Query("source")),
		IntakePath: strings.TrimSpace(c.Query("intake_path")),
	}

	if filter.IntakePath != "" &&
		filter.IntakePath != models.IntakePathDirect &&
		filter.IntakePath != models.IntakePathSignal {
		return filter, errors.New("intake_path must be 'direct' or 'signal'")
	}

	offset, err := parseNonNegative(c.Query("offset"), 0)
	if err != nil {
		return filter, errors.New("offset must be a non-negative integer")
	}
	filter.Offset = offset

	limit, err := parseNonNegative(c.Query("limit"), h.defaultListLimit)
	if err != nil {
		return filter, errors.New("limit must be a non-negative integer")
	}
	if limit == 0 {
		limit = h.defaultListLimit
	}
	if limit > h.maxListLimit {
		return filter, errors.New("limit must not exceed " + strconv.Itoa(h.maxListLimit))
	}
	filter.Limit = limit

	startMs, endMs, err := parseTimeRange(c.Query("create_at_ms"))
	if err != nil {
		return filter, err
	}
	filter.StartMs = startMs
	filter.EndMs = endMs

	labels, err := parseLabelFilters(c.QueryArray("label"))
	if err != nil {
		return filter, err
	}
	filter.Labels = labels

	return filter, nil
}

// parseLabelFilters reads the repeated `label` query parameter. Each occurrence
// is one `<key>=<value>` pair, and several occurrences are combined with AND.
//
// The value is split on the first `=` only, so a value may itself contain `=`,
// a colon, a space, or any non-ASCII text. Values are never interpolated into
// SQL, so a value that looks like SQL cannot alter the statement.
func parseLabelFilters(raw []string) ([]models.Label, error) {
	labels := make([]models.Label, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			return nil, errors.New("label must be formatted as <key>=<value>")
		}
		key, value, found := strings.Cut(trimmed, "=")
		if !found {
			return nil, errors.New("label must be formatted as <key>=<value>")
		}
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, errors.New("label key must not be empty")
		}
		labels = append(labels, models.Label{Key: key, Value: value})
	}
	return labels, nil
}

// writeServiceError maps a service error onto the documented envelope.
func (h *EventHandler) writeServiceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, services.ErrInvalidEvent):
		utils.Fail(c, http.StatusBadRequest, utils.CodeInvalidRequest, err.Error())
	case errors.Is(err, repositories.ErrEventNotFound):
		utils.Fail(c, http.StatusNotFound, utils.CodeNotFound, "event not found")
	case errors.Is(err, repositories.ErrRepositoryUnavailable):
		// A missing pool is a deployment fault, not a caller fault, so it is
		// reported as unavailable instead of as a bad request.
		utils.Error("event repository unavailable", map[string]any{
			"path":  c.Request.URL.Path,
			"error": err.Error(),
		})
		utils.Fail(c, http.StatusServiceUnavailable, utils.CodeUnavailable,
			"event storage is unavailable")
	default:
		// A storage failure is reported as unavailable rather than as a generic
		// internal error, because the caller must know the write did not happen.
		utils.Error("event request failed", map[string]any{
			"path":  c.Request.URL.Path,
			"error": err.Error(),
		})
		utils.Fail(c, http.StatusServiceUnavailable, utils.CodeUnavailable,
			"event storage is unavailable")
	}
}

// readLimitedBody reads the request body up to the configured cap.
func readLimitedBody(c *gin.Context) ([]byte, error) {
	limited := io.LimitReader(c.Request.Body, maxEventBodyBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, errors.New("request body could not be read")
	}
	if len(body) > maxEventBodyBytes {
		return nil, errors.New("request body exceeds 1 MiB")
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil, errors.New("request body is required")
	}
	return body, nil
}

// parseNonNegative parses an optional non-negative integer query parameter.
func parseNonNegative(raw string, defaultValue int) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultValue, nil
	}
	value, err := strconv.Atoi(trimmed)
	if err != nil || value < 0 {
		return 0, errors.New("invalid integer")
	}
	return value, nil
}

// parseTimeRange parses a "{start}-{end}" millisecond range. Either bound may be
// omitted, so "1000-" and "-2000" are both valid.
func parseTimeRange(raw string) (int64, int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, 0, nil
	}

	parts := strings.SplitN(trimmed, "-", 2)
	if len(parts) != 2 {
		return 0, 0, errors.New("create_at_ms must be formatted as {start}-{end}")
	}

	start, err := parseOptionalMillis(parts[0])
	if err != nil {
		return 0, 0, errors.New("create_at_ms start must be a millisecond integer")
	}
	end, err := parseOptionalMillis(parts[1])
	if err != nil {
		return 0, 0, errors.New("create_at_ms end must be a millisecond integer")
	}
	if start > 0 && end > 0 && start > end {
		return 0, 0, errors.New("create_at_ms start must not exceed end")
	}
	return start, end, nil
}

// parseOptionalMillis parses one bound of a time range.
func parseOptionalMillis(raw string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	value, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || value < 0 {
		return 0, errors.New("invalid millisecond value")
	}
	return value, nil
}
