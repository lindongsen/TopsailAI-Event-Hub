package unit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"event_hub/src/handlers"
	"event_hub/src/metrics"
	"event_hub/src/models"
)

// TestNewRegistryStartsEverySeriesAtZero proves a scrape taken immediately after
// startup already has the shape an action rule expects, instead of an empty
// document that only fills in once traffic arrives.
func TestNewRegistryStartsEverySeriesAtZero(t *testing.T) {
	registry := metrics.NewRegistry()

	output := registry.Render()

	for _, intakePath := range metrics.IntakePathValues {
		want := metrics.NameEventsReceived + `{intake_path="` + intakePath + `"} 0`
		if !strings.Contains(output, want) {
			t.Fatalf("expected %q in output, got:\n%s", want, output)
		}
	}
	for _, status := range metrics.DeliveryStatusValues {
		want := metrics.NameDeliveriesTotal + `{status="` + status + `"} 0`
		if !strings.Contains(output, want) {
			t.Fatalf("expected %q in output, got:\n%s", want, output)
		}
	}
	if !strings.Contains(output, metrics.NameDeliveryAttempts+" 0") {
		t.Fatalf("expected the attempts counter at zero, got:\n%s", output)
	}
}

// TestRenderOmitsPendingGaugeUntilComputed proves the gauge is absent rather than
// zero before the first query. Reporting zero would claim an empty backlog when
// the truth is that nobody looked yet.
func TestRenderOmitsPendingGaugeUntilComputed(t *testing.T) {
	registry := metrics.NewRegistry()

	if strings.Contains(registry.Render(), metrics.NameDeliveriesPending) {
		t.Fatalf("the pending gauge must be omitted before it is computed")
	}

	registry.SetDeliveriesPending(7)

	output := registry.Render()
	if !strings.Contains(output, metrics.NameDeliveriesPending+" 7") {
		t.Fatalf("expected the pending gauge at 7, got:\n%s", output)
	}
}

// TestIncEventsReceivedCountsPerIntakePath proves the two intake paths are
// counted separately, so an operator can tell a direct submission from a
// signal-derived event.
func TestIncEventsReceivedCountsPerIntakePath(t *testing.T) {
	registry := metrics.NewRegistry()

	if err := registry.IncEventsReceived(models.IntakePathDirect); err != nil {
		t.Fatalf("counting a direct event: %v", err)
	}
	if err := registry.IncEventsReceived(models.IntakePathDirect); err != nil {
		t.Fatalf("counting a direct event: %v", err)
	}
	if err := registry.IncEventsReceived(models.IntakePathSignal); err != nil {
		t.Fatalf("counting a signal event: %v", err)
	}

	output := registry.Render()
	if !strings.Contains(output, metrics.NameEventsReceived+`{intake_path="direct"} 2`) {
		t.Fatalf("expected two direct events, got:\n%s", output)
	}
	if !strings.Contains(output, metrics.NameEventsReceived+`{intake_path="signal"} 1`) {
		t.Fatalf("expected one signal event, got:\n%s", output)
	}
}

// TestIncEventsReceivedRejectsUnknownIntakePath proves the label set is closed.
// An open label would create a series per unknown value and grow memory without
// bound, so the value is refused instead of recorded.
func TestIncEventsReceivedRejectsUnknownIntakePath(t *testing.T) {
	registry := metrics.NewRegistry()

	err := registry.IncEventsReceived("evt_1234")
	if err == nil {
		t.Fatalf("expected an error for an unknown intake_path value")
	}
	if !strings.Contains(err.Error(), "unknown intake_path") {
		t.Fatalf("expected the error to name the label, got: %v", err)
	}
	if strings.Contains(registry.Render(), "evt_1234") {
		t.Fatalf("an unknown label value must never reach the output")
	}
}

// TestIncDeliveriesCountsTerminalStatuses proves delivered and dead are counted
// separately, and that a pending delivery is not counted here at all.
func TestIncDeliveriesCountsTerminalStatuses(t *testing.T) {
	registry := metrics.NewRegistry()

	if err := registry.IncDeliveries(models.DeliveryStatusDelivered); err != nil {
		t.Fatalf("counting a delivered delivery: %v", err)
	}
	if err := registry.IncDeliveries(models.DeliveryStatusDead); err != nil {
		t.Fatalf("counting a dead delivery: %v", err)
	}
	if err := registry.IncDeliveries(models.DeliveryStatusDead); err != nil {
		t.Fatalf("counting a dead delivery: %v", err)
	}

	output := registry.Render()
	if !strings.Contains(output, metrics.NameDeliveriesTotal+`{status="delivered"} 1`) {
		t.Fatalf("expected one delivered delivery, got:\n%s", output)
	}
	if !strings.Contains(output, metrics.NameDeliveriesTotal+`{status="dead"} 2`) {
		t.Fatalf("expected two dead deliveries, got:\n%s", output)
	}
}

// TestIncDeliveriesRejectsPendingStatus proves a waiting delivery cannot be
// counted as a terminal one. Counting it here would double count it against the
// pending gauge.
func TestIncDeliveriesRejectsPendingStatus(t *testing.T) {
	registry := metrics.NewRegistry()

	err := registry.IncDeliveries(models.DeliveryStatusPending)
	if err == nil {
		t.Fatalf("expected an error for the pending status")
	}
	if !strings.Contains(err.Error(), "unknown delivery status") {
		t.Fatalf("expected the error to name the label, got: %v", err)
	}
}

// TestIncDeliveryAttemptsCountsEveryAttempt proves the attempts counter is not
// limited to terminal outcomes: a retried delivery contributes one per attempt.
func TestIncDeliveryAttemptsCountsEveryAttempt(t *testing.T) {
	registry := metrics.NewRegistry()

	for i := 0; i < 5; i++ {
		registry.IncDeliveryAttempts()
	}

	if !strings.Contains(registry.Render(), metrics.NameDeliveryAttempts+" 5") {
		t.Fatalf("expected five attempts, got:\n%s", registry.Render())
	}
}

// TestRenderIsStableAcrossScrapes proves two scrapes of an unchanged service
// produce identical bytes, so a diff between them shows change rather than
// reordering.
func TestRenderIsStableAcrossScrapes(t *testing.T) {
	registry := metrics.NewRegistry()
	if err := registry.IncEventsReceived(models.IntakePathSignal); err != nil {
		t.Fatalf("counting a signal event: %v", err)
	}
	registry.SetDeliveriesPending(3)

	first := registry.Render()
	for i := 0; i < 20; i++ {
		if next := registry.Render(); next != first {
			t.Fatalf("render %d differed from the first scrape:\nfirst:\n%s\nnext:\n%s", i, first, next)
		}
	}
}

// TestRenderDeclaresTypeAndHelpForEveryMetric proves each metric carries the
// HELP and TYPE lines a Prometheus parser requires.
func TestRenderDeclaresTypeAndHelpForEveryMetric(t *testing.T) {
	registry := metrics.NewRegistry()
	registry.SetDeliveriesPending(0)

	output := registry.Render()

	for _, name := range []string{
		metrics.NameEventsReceived,
		metrics.NameDeliveriesTotal,
		metrics.NameDeliveryAttempts,
		metrics.NameDeliveriesPending,
	} {
		if !strings.Contains(output, "# HELP "+name+" ") {
			t.Fatalf("missing HELP for %s in:\n%s", name, output)
		}
		if !strings.Contains(output, "# TYPE "+name+" ") {
			t.Fatalf("missing TYPE for %s in:\n%s", name, output)
		}
	}
}

// TestNilRegistryIsSafe proves a service built without metrics keeps working.
// Losing a counter is recoverable; rejecting an audit event because a metric
// broke is not.
func TestNilRegistryIsSafe(t *testing.T) {
	var registry *metrics.Registry

	if err := registry.IncEventsReceived(models.IntakePathDirect); err != nil {
		t.Fatalf("a nil registry must not fail a count: %v", err)
	}
	if err := registry.IncDeliveries(models.DeliveryStatusDelivered); err != nil {
		t.Fatalf("a nil registry must not fail a count: %v", err)
	}
	registry.IncDeliveryAttempts()
	registry.SetDeliveriesPending(4)

	if output := registry.Render(); output != "" {
		t.Fatalf("a nil registry must render an empty document, got:\n%s", output)
	}
}

// fakePendingCounter is a PendingCounter whose answer and error are fixed.
type fakePendingCounter struct {
	count int64
	err   error
}

// CountPending returns the configured answer.
func (f fakePendingCounter) CountPending(ctx context.Context) (int64, error) {
	return f.count, f.err
}

// newMetricsRouter builds a router exposing only the metrics endpoint.
func newMetricsRouter(handler *handlers.MetricsHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/metrics", handler.Metrics)
	return router
}

// TestMetricsEndpointServesWithoutIdentity proves the endpoint is scrapeable by
// a standard Prometheus configuration, which cannot supply a caller identity.
func TestMetricsEndpointServesWithoutIdentity(t *testing.T) {
	registry := metrics.NewRegistry()
	router := newMetricsRouter(handlers.NewMetricsHandler(registry, fakePendingCounter{count: 2}))

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200 without an identity, got %d", recorder.Code)
	}
	if contentType := recorder.Header().Get("Content-Type"); !strings.Contains(contentType, "text/plain") {
		t.Fatalf("expected a text/plain content type, got %q", contentType)
	}
	if !strings.Contains(recorder.Body.String(), metrics.NameDeliveriesPending+" 2") {
		t.Fatalf("expected the gauge to reflect the backlog, got:\n%s", recorder.Body.String())
	}
}

// TestMetricsEndpointOmitsGaugeWhenTheBacklogQueryFails proves a failed backlog
// query does not fail the scrape. A partial scrape still tells an operator what
// the counters say, while a 500 tells them nothing.
func TestMetricsEndpointOmitsGaugeWhenTheBacklogQueryFails(t *testing.T) {
	registry := metrics.NewRegistry()
	if err := registry.IncEventsReceived(models.IntakePathDirect); err != nil {
		t.Fatalf("counting a direct event: %v", err)
	}
	router := newMetricsRouter(handlers.NewMetricsHandler(registry, fakePendingCounter{
		err: errors.New("database is unreachable"),
	}))

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200 despite the failed backlog query, got %d", recorder.Code)
	}
	body := recorder.Body.String()
	if strings.Contains(body, metrics.NameDeliveriesPending) {
		t.Fatalf("the gauge must be omitted when the query fails, got:\n%s", body)
	}
	if !strings.Contains(body, metrics.NameEventsReceived+`{intake_path="direct"} 1`) {
		t.Fatalf("the counters must still be served, got:\n%s", body)
	}
}

// TestMetricsEndpointToleratesNilBacklogSource proves the handler works when no
// backlog source is wired, which keeps the endpoint usable in a build that has
// no delivery table.
func TestMetricsEndpointToleratesNilBacklogSource(t *testing.T) {
	registry := metrics.NewRegistry()
	router := newMetricsRouter(handlers.NewMetricsHandler(registry, nil))

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200 without a backlog source, got %d", recorder.Code)
	}
	if strings.Contains(recorder.Body.String(), metrics.NameDeliveriesPending) {
		t.Fatalf("the gauge must be omitted without a backlog source")
	}
}
