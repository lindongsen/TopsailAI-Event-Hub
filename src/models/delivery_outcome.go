package models

// DeliveryOutcome classifies one action attempt.
//
// It lives in models rather than in the delivery service because two packages
// need it and neither may import the other: the delivery service consumes the
// outcome, and the adaptor driver produces it. A shared domain type is the only
// way to keep that dependency one-directional.
type DeliveryOutcome struct {
	// Delivered reports that the destination accepted the action.
	Delivered bool
	// Retryable reports that another attempt could succeed. It is only
	// meaningful when Delivered is false.
	Retryable bool
	// Reason describes the failure for the stored last_error field. It is
	// bounded and must carry no credential, because it is returned by the API.
	Reason string
	// Result is what the action produced, for example a script's standard
	// output or a destination's reply. It is stored on the delivery row so the
	// outcome stays answerable after the attempt, and it is bounded and carries
	// no credential because the API returns it.
	Result string
}
