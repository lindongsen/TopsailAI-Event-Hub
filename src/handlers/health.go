package handlers

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"event_hub/src/utils"
)

// HealthChecker reports whether a dependency is reachable.
type HealthChecker interface {
	Ping(ctx context.Context) error
}

// HealthHandler serves the unauthenticated health endpoint.
type HealthHandler struct {
	checker HealthChecker
	version string
}

// NewHealthHandler builds a health handler over the given dependency checker.
func NewHealthHandler(checker HealthChecker, version string) *HealthHandler {
	return &HealthHandler{checker: checker, version: version}
}

// HealthResponse is the payload returned by GET /healthz.
type HealthResponse struct {
	Status   string `json:"status"`
	Version  string `json:"version"`
	Database string `json:"database"`
}

// Health reports service and database status without requiring authentication.
// A reachable service with an unreachable database is reported as degraded and
// returns 503, because a health check that hides a broken dependency is useless.
func (h *HealthHandler) Health(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
	defer cancel()

	resp := HealthResponse{Status: "ok", Version: h.version, Database: "ok"}
	status := http.StatusOK

	if h.checker == nil {
		resp.Status = "degraded"
		resp.Database = "unconfigured"
		status = http.StatusServiceUnavailable
	} else if err := h.checker.Ping(ctx); err != nil {
		resp.Status = "degraded"
		resp.Database = "unreachable"
		status = http.StatusServiceUnavailable
		utils.Warn("health check found database unreachable", map[string]any{"error": err.Error()})
	}

	c.JSON(status, utils.Response{
		Code:      utils.CodeOK,
		Message:   resp.Status,
		Data:      resp,
		RequestID: c.GetString(utils.RequestIDKey),
		Timestamp: time.Now().UTC().UnixMilli(),
	})
}
