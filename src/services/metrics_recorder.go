package services

import (
	"event_hub/src/utils"
)

// MetricsRecorder receives the counts the services produce.
//
// It is an interface declared here rather than a concrete registry so the
// services do not depend on the metrics package, and so a test can record what
// was counted without building a registry. A nil recorder is valid and means
// nothing is counted: losing a counter is recoverable, while refusing an audit
// event because a metric broke is not.
type MetricsRecorder interface {
	// IncEventsReceived counts one stored event on the given intake path. It is
	// called after the write commits, never when a request arrives, because a
	// duplicate submission stores no row and the table is the audit record.
	IncEventsReceived(intakePath string) error

	// IncDeliveries counts one delivery that reached a terminal status.
	IncDeliveries(status string) error

	// IncDeliveryAttempts counts one HTTP attempt, successful or not.
	IncDeliveryAttempts()
}

// recordEventCount reports a stored event to the recorder when one is wired.
//
// A recorder error is logged and swallowed. The event is already committed, so
// failing the submission now would tell the caller their audit record was lost
// when it was not.
func recordEventCount(recorder MetricsRecorder, intakePath string) {
	if recorder == nil {
		return
	}
	if err := recorder.IncEventsReceived(intakePath); err != nil {
		logMetricFailure("events_received", err)
	}
}

// recordDeliveryCount reports a delivery that reached a terminal status.
func recordDeliveryCount(recorder MetricsRecorder, status string) {
	if recorder == nil {
		return
	}
	if err := recorder.IncDeliveries(status); err != nil {
		logMetricFailure("deliveries_total", err)
	}
}

// recordDeliveryAttempt reports one HTTP attempt against a destination.
func recordDeliveryAttempt(recorder MetricsRecorder) {
	if recorder == nil {
		return
	}
	recorder.IncDeliveryAttempts()
}

// logMetricFailure reports a rejected count at WARN level.
//
// The metric is already lost, so this is not an error the caller can act on. It
// is logged rather than ignored because a counter that silently stops counting
// is worse than one that never existed: an operator would trust a number that
// stopped being true.
func logMetricFailure(metric string, err error) {
	utils.Warn("metric count rejected", map[string]any{
		"metric": metric,
		"error":  err.Error(),
	})
}
