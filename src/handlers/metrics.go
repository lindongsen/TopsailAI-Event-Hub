package handlers

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"event_hub/src/metrics"
	"event_hub/src/utils"
)

// PendingCounter reports the number of deliveries still waiting for a successful
// attempt. It is an interface so the handler can be tested without a database.
type PendingCounter interface {
	CountPending(ctx context.Context) (int64, error)
}

// MetricsHandler serves the unauthenticated metrics endpoint.
type MetricsHandler struct {
	registry *metrics.Registry
	pending  PendingCounter
}

// NewMetricsHandler builds a metrics handler over the given registry and backlog
// source.
func NewMetricsHandler(registry *metrics.Registry, pending PendingCounter) *MetricsHandler {
	return &MetricsHandler{registry: registry, pending: pending}
}

// Metrics renders the registry in the Prometheus text exposition format.
//
// The endpoint is deliberately unauthenticated, like the health check. Requiring
// a caller identity would make the service unscrapeable by a standard Prometheus
// configuration, which would defeat the purpose of exposing metrics at all.
//
// A failed backlog query does not fail the scrape. The gauge is simply omitted
// and the failure is logged, because a partial scrape still tells an operator
// what the counters say, while a 500 tells them nothing.
func (h *MetricsHandler) Metrics(c *gin.Context) {
	if h.pending != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()

		count, err := h.pending.CountPending(ctx)
		if err != nil {
			utils.Warn("metrics could not compute the pending delivery gauge", map[string]any{
				"error": err.Error(),
			})
		} else {
			h.registry.SetDeliveriesPending(count)
		}
	}

	c.Header("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	c.String(http.StatusOK, h.registry.Render())
}
