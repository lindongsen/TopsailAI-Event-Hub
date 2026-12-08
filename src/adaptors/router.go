package adaptors

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"event_hub/src/models"
)

// Router dispatches one action to the adaptor registered for the channel kind.
//
// It is the single place where a channel kind becomes a process. Keeping the
// dispatch here means the delivery service never learns that an adaptor exists:
// it asks for an action and receives an outcome, which is what lets the transport
// change without touching the retry policy.
//
// The router satisfies services.DeliverySender structurally. That interface is
// declared in the package that consumes it, so the dependency stays one
// directional and the service never imports the process driver.
type Router struct {
	manifest *Manifest
	timeout  time.Duration
}

// NewRouter builds a router over a manifest.
//
// The timeout bounds one action. It is a router-wide value rather than a
// per-channel one because the budget belongs to the deployment: an operator who
// needs a different budget for one destination configures a different kind.
func NewRouter(manifest *Manifest, timeout time.Duration) *Router {
	return &Router{manifest: manifest, timeout: timeout}
}

// Kinds returns the kinds this router can serve.
func (r *Router) Kinds() []string {
	if r == nil {
		return nil
	}
	return r.manifest.Kinds()
}

// Supports reports whether an adaptor is registered for the kind.
//
// It is consulted at channel creation so a kind with no binary is rejected when
// the operator configures it, rather than at delivery time when the action that
// mattered is already lost.
func (r *Router) Supports(kind string) bool {
	if r == nil {
		return false
	}
	_, ok := r.manifest.Binary(kind)
	return ok
}

// Send performs one delivery attempt through the kind's adaptor.
//
// A missing adaptor is a permanent failure. It is a deployment error rather than
// a transient one: retrying cannot make a binary appear, and marking the
// delivery dead is what tells an operator that the configuration is wrong.
func (r *Router) Send(ctx context.Context, channel *models.Channel, payload *models.DeliveryPayload) models.DeliveryOutcome {
	if channel == nil {
		return models.DeliveryOutcome{Retryable: false, Reason: "channel is missing"}
	}
	if r == nil {
		return models.DeliveryOutcome{Retryable: false, Reason: "no adaptor router is configured"}
	}

	binary, ok := r.manifest.Binary(channel.Kind)
	if !ok {
		return models.DeliveryOutcome{
			Retryable: false,
			Reason:    fmt.Sprintf("no adaptor is registered for channel kind %q", channel.Kind),
		}
	}

	encoded, err := encodePayload(payload)
	if err != nil {
		return models.DeliveryOutcome{Retryable: false, Reason: err.Error()}
	}

	request := &Request{
		Protocol:  ProtocolVersion,
		Action:    ActionExecute,
		RequestID: payload.DeliveryID,
		Channel: ChannelRef{
			Kind:   channel.Kind,
			Name:   channel.Name,
			Config: channel.Config,
		},
		Payload:   encoded,
		TimeoutMs: r.timeout.Milliseconds(),
	}

	return NewProcess(binary, r.timeout).Run(ctx, request)
}

// Validate asks the kind's adaptor whether a channel configuration is usable.
//
// It runs at channel create and update. A destination that cannot work is
// discovered then, while an operator is looking at the configuration, rather than
// during an incident when the action that mattered is already lost.
//
// A kind with no registered adaptor is rejected here for the same reason: the
// channel would be stored and then never deliver.
func (r *Router) Validate(channel *models.Channel) error {
	if channel == nil {
		return fmt.Errorf("channel is missing")
	}
	if r == nil {
		return fmt.Errorf("no adaptor router is configured")
	}

	binary, ok := r.manifest.Binary(channel.Kind)
	if !ok {
		return fmt.Errorf("no adaptor is registered for channel kind %q", channel.Kind)
	}

	request := &Request{
		Protocol:  ProtocolVersion,
		Action:    ActionValidate,
		RequestID: channel.ID,
		Channel: ChannelRef{
			Kind:   channel.Kind,
			Name:   channel.Name,
			Config: channel.Config,
		},
		TimeoutMs: r.timeout.Milliseconds(),
	}

	outcome := NewProcess(binary, r.timeout).Run(context.Background(), request)
	if outcome.Delivered {
		return nil
	}
	if outcome.Reason == "" {
		return fmt.Errorf("channel kind %q rejected the configuration", channel.Kind)
	}
	return fmt.Errorf("channel kind %q rejected the configuration: %s", channel.Kind, outcome.Reason)
}

// encodePayload renders the delivery payload for the wire.
//
// The payload is passed through as raw JSON rather than re-encoded through a
// struct, so an adaptor receives exactly the fields the delivery service built
// and no field is silently dropped by a second definition of the same shape.
func encodePayload(payload *models.DeliveryPayload) (json.RawMessage, error) {
	if payload == nil {
		return json.RawMessage("{}"), nil
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode delivery payload: %w", err)
	}
	return encoded, nil
}
