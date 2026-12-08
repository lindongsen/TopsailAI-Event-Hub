package services

import (
	"context"

	"event_hub/src/models"
)

// DeliverySender performs one action attempt for a delivery.
//
// The interface is declared here, where it is consumed, rather than in the
// adaptor package, so the delivery service depends on the capability it needs
// and not on the mechanism that provides it. The adaptor router satisfies it
// structurally, and a test can supply a fake without starting a process.
//
// Every path returns an outcome rather than an error. A failure to reach the
// destination is a delivery failure with a classification, not a programming
// error in the caller: the service must be able to record it, retry it, or give
// up on it exactly as it would a destination that refused the payload.
type DeliverySender interface {
	Send(ctx context.Context, channel *models.Channel, payload *models.DeliveryPayload) models.DeliveryOutcome
}
