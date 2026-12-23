package metrics

import (
	"fmt"
	"strings"
)

// Render writes the registry in the Prometheus text exposition format.
//
// Series are emitted in a fixed order: the intake path values and the delivery
// status values follow the declared slices, and the unlabelled metrics come
// last. Two scrapes of an unchanged service therefore produce identical bytes, so
// a diff between scrapes shows change rather than reordering.
//
// A nil registry renders an empty document instead of panicking. The endpoint
// stays reachable so an operator sees an empty scrape rather than a failed one.
func (r *Registry) Render() string {
	if r == nil {
		return ""
	}
	values := r.snapshot()

	var builder strings.Builder

	builder.WriteString("# HELP " + NameEventsReceived + " Events stored, by intake path.\n")
	builder.WriteString("# TYPE " + NameEventsReceived + " counter\n")
	for _, intakePath := range IntakePathValues {
		fmt.Fprintf(&builder, "%s{intake_path=%q} %d\n", NameEventsReceived, intakePath, values.eventsReceived[intakePath])
	}

	builder.WriteString("# HELP " + NameEventsDeleted + " Events removed by the retention sweep.\n")
	builder.WriteString("# TYPE " + NameEventsDeleted + " counter\n")
	fmt.Fprintf(&builder, "%s %d\n", NameEventsDeleted, values.eventsDeleted)

	builder.WriteString("# HELP " + NameDeliveriesTotal + " Deliveries that reached a terminal status.\n")
	builder.WriteString("# TYPE " + NameDeliveriesTotal + " counter\n")
	for _, status := range DeliveryStatusValues {
		fmt.Fprintf(&builder, "%s{status=%q} %d\n", NameDeliveriesTotal, status, values.deliveries[status])
	}

	builder.WriteString("# HELP " + NameDeliveryAttempts + " Webhook delivery attempts, successful or not.\n")
	builder.WriteString("# TYPE " + NameDeliveryAttempts + " counter\n")
	fmt.Fprintf(&builder, "%s %d\n", NameDeliveryAttempts, values.deliveryAttempts)

	// The gauge is omitted until it has been computed once. Reporting zero before
	// the first query would claim an empty backlog when the truth is that nobody
	// looked yet.
	if values.pendingKnown {
		builder.WriteString("# HELP " + NameDeliveriesPending + " Deliveries still waiting for a successful attempt.\n")
		builder.WriteString("# TYPE " + NameDeliveriesPending + " gauge\n")
		fmt.Fprintf(&builder, "%s %d\n", NameDeliveriesPending, values.deliveriesPending)
	}

	return builder.String()
}
