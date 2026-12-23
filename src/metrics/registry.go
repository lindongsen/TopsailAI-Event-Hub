// Package metrics holds the service counters and the pending-delivery gauge.
//
// The exposition format is written by hand instead of pulling in a client
// library. Four metrics need a few dozen lines of text formatting, while a
// dependency would add transitive packages and risk the CGO_ENABLED=0 static
// build the Makefile guarantees.
package metrics

import (
	"fmt"
	"sync"

	"event_hub/src/models"
)

// Metric names as they appear in the exposition output.
const (
	NameEventsReceived    = "event_hub_events_received_total"
	NameEventsDeleted     = "event_hub_events_deleted_total"
	NameDeliveriesTotal   = "event_hub_deliveries_total"
	NameDeliveryAttempts  = "event_hub_delivery_attempts_total"
	NameDeliveriesPending = "event_hub_deliveries_pending"
)

// IntakePathValues lists every allowed intake_path label value, in render order.
//
// The set is closed on purpose. An open label such as an event identifier would
// create a new series per event and grow memory without bound, so an unknown
// value is rejected rather than recorded.
var IntakePathValues = []string{models.IntakePathDirect, models.IntakePathSignal}

// DeliveryStatusValues lists every allowed status label value, in render order.
//
// Only terminal statuses appear here. A delivery still waiting for an attempt is
// reported by the pending gauge instead, so one delivery is never counted twice.
var DeliveryStatusValues = []string{models.DeliveryStatusDelivered, models.DeliveryStatusDead}

// Registry holds the counters and the gauge for one process.
//
// Every method tolerates a nil receiver and does nothing, so a service built
// without metrics keeps working. Losing a counter is recoverable; rejecting an
// audit event because a metric broke is not.
type Registry struct {
	mu sync.Mutex

	// eventsReceived counts stored events by intake path.
	eventsReceived map[string]int64

	// deliveries counts deliveries by terminal status.
	deliveries map[string]int64

	// deliveryAttempts counts every HTTP attempt, successful or not.
	deliveryAttempts int64

	// eventsDeleted counts events removed by the retention sweep.
	eventsDeleted int64

	// deliveriesPending is the last computed backlog size.
	deliveriesPending int64

	// pendingKnown reports whether deliveriesPending was ever computed. Until it
	// is, the gauge is omitted from the output rather than reported as zero: a
	// zero would claim the backlog is empty when the truth is that nobody looked.
	pendingKnown bool
}

// NewRegistry builds a registry with every allowed series present at zero.
//
// Starting the series at zero rather than creating them on first traffic means a
// scrape immediately after startup already has the shape an action rule expects.
func NewRegistry() *Registry {
	registry := &Registry{
		eventsReceived: make(map[string]int64, len(IntakePathValues)),
		deliveries:     make(map[string]int64, len(DeliveryStatusValues)),
	}
	for _, value := range IntakePathValues {
		registry.eventsReceived[value] = 0
	}
	for _, value := range DeliveryStatusValues {
		registry.deliveries[value] = 0
	}
	return registry
}

// IncEventsReceived counts one stored event on the given intake path.
//
// It must be called after the event commits, never when the request arrives. A
// duplicate submission returns success without storing a row, so counting
// requests would make the metric disagree with the table, and the table is the
// audit record.
func (r *Registry) IncEventsReceived(intakePath string) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.eventsReceived[intakePath]; !ok {
		return fmt.Errorf("unknown intake_path label value %q", intakePath)
	}
	r.eventsReceived[intakePath]++
	return nil
}

// IncDeliveries counts one delivery that reached a terminal status.
func (r *Registry) IncDeliveries(status string) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.deliveries[status]; !ok {
		return fmt.Errorf("unknown delivery status label value %q", status)
	}
	r.deliveries[status]++
	return nil
}

// IncDeliveryAttempts counts one HTTP attempt against a webhook destination.
func (r *Registry) IncDeliveryAttempts() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deliveryAttempts++
}

// SetDeliveriesPending records the backlog size computed for this scrape.
func (r *Registry) SetDeliveriesPending(count int64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deliveriesPending = count
	r.pendingKnown = true
}

// IncEventsDeleted counts events removed by the retention sweep.
//
// The count is added rather than incremented by one because one sweep removes a
// batch. A negative count is ignored: a counter that can go backwards would make
// the scrape disagree with the table it is meant to describe.
func (r *Registry) IncEventsDeleted(count int64) {
	if r == nil || count <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.eventsDeleted += count
}

// snapshotValues holds the copied counter values for one render.
//
// It is a struct rather than a tuple of return values because the renderer needs
// several unrelated numbers, and a positional list of six values is easy to read
// in the wrong order.
type snapshotValues struct {
	eventsReceived    map[string]int64
	deliveries        map[string]int64
	deliveryAttempts  int64
	eventsDeleted     int64
	deliveriesPending int64
	pendingKnown      bool
}

// snapshot copies the current values so rendering happens outside the lock.
func (r *Registry) snapshot() snapshotValues {
	r.mu.Lock()
	defer r.mu.Unlock()

	events := make(map[string]int64, len(r.eventsReceived))
	for key, value := range r.eventsReceived {
		events[key] = value
	}
	deliveries := make(map[string]int64, len(r.deliveries))
	for key, value := range r.deliveries {
		deliveries[key] = value
	}
	return snapshotValues{
		eventsReceived:    events,
		deliveries:        deliveries,
		deliveryAttempts:  r.deliveryAttempts,
		eventsDeleted:     r.eventsDeleted,
		deliveriesPending: r.deliveriesPending,
		pendingKnown:      r.pendingKnown,
	}
}
