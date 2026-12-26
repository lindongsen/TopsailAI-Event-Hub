package models

import (
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"strings"
)

// Delivery status values.
//
// A delivery is pending until an attempt succeeds or the attempt budget is
// exhausted. There is no "retrying" state: a retryable failure leaves the row
// pending and increments attempts, so the row count of pending deliveries is the
// backlog an operator can act on.
const (
	DeliveryStatusPending   = "pending"
	DeliveryStatusDelivered = "delivered"
	DeliveryStatusDead      = "dead"
)

// Delivery result status values.
//
// Status answers whether the attempt series is finished; result_status answers
// what the last attempt actually did. They are separate fields because a
// retryable failure leaves the row pending while the attempt itself already
// failed, and an operator asking "did the trigger work" needs the second answer
// without reading the first.
//
// An empty value means no attempt has run yet. It is not a third outcome: a
// delivery that was never attempted has no result to report, and reporting
// either success or failure for it would be a claim the service cannot support.
const (
	DeliveryResultSuccess = "success"
	DeliveryResultFailure = "failure"
)

// MaskedValue replaces a secret part of a channel destination in every response.
// A fixed marker makes the masking visible; an empty string would be
// indistinguishable from a genuinely empty field.
const MaskedValue = "***"

// Delivery records one attempt series to notify a channel about an event.
//
// It is a separate record from the event because delivery can fail, retry, and
// eventually give up while the event itself stays intact and queryable. Coupling
// the two would make a broken webhook look like a lost audit record.
type Delivery struct {
	ID           string `json:"delivery_id"`
	EventID      string `json:"event_id"`
	ActionRuleID string `json:"action_rule_id"`
	ChannelID    string `json:"channel_id"`
	Status       string `json:"status"`
	Attempts     int    `json:"attempts"`
	LastError    string `json:"last_error"`
	CreateAtMs   int64  `json:"create_at_ms"`
	UpdateAtMs   int64  `json:"update_at_ms"`

	// ResultStatus is the outcome of the most recent attempt: success, failure,
	// or empty when no attempt has run yet.
	ResultStatus string `json:"result_status"`

	// Result is what the action produced, for example a script's standard
	// output or a destination's reply. It is bounded and carries no credential,
	// because it is returned by the API.
	Result string `json:"result"`

	// NextAttemptAtMs is the earliest time this row may be claimed again.
	//
	// Retry backoff needs a future timestamp, and update_at_ms cannot carry it:
	// that field records when the row last changed, which an audit record must
	// keep truthful. A value of zero means the row is eligible immediately, which
	// is the correct state for a delivery that has never failed.
	NextAttemptAtMs int64 `json:"next_attempt_at_ms"`
}

// DeliveryFilter narrows a delivery listing.
//
// It lives in models so the service and the repository share one definition.
// Two identical copies would drift the moment one side gains a field, and the
// interface between them would stop matching.
type DeliveryFilter struct {
	EventID      string
	ChannelID    string
	ActionRuleID string
	Status       string
	ResultStatus string
	Offset       int
	Limit        int
}

// DeliveryPayload is the body posted to a webhook channel.
//
// It carries the event content plus the delivery context, so a receiver can
// correlate the notification with the stored record and with the rule that
// selected it. It carries no caller identity, because identity is a permission
// input and never a data attribute.
type DeliveryPayload struct {
	DeliveryID   string  `json:"delivery_id"`
	EventID      string  `json:"event_id"`
	ActionRuleID string  `json:"action_rule_id"`
	ChannelID    string  `json:"channel_id"`
	Attempt      int     `json:"attempt"`
	Source       string  `json:"source"`
	Type         string  `json:"type"`
	IntakePath   string  `json:"intake_path"`
	Subject      string  `json:"subject"`
	Data         string  `json:"data"`
	Labels       []Label `json:"labels"`
	CreateAtMs   int64   `json:"create_at_ms"`
}

// NewDeliveryID returns a random identifier for a delivery row.
func NewDeliveryID() string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	return "dlv_" + hex.EncodeToString(buf)
}

// MaskChannelURL hides the secret-bearing parts of a channel destination.
//
// A webhook URL commonly embeds a token in its userinfo or its query string, so
// echoing the stored value would leak a credential to every caller that lists
// channels and to every log line that records one. The scheme, host, and path are
// kept because they identify the destination without revealing the secret.
//
// The stored value is never masked: delivery needs the real address. Masking
// happens only on the way out.
func MaskChannelURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		// An unparseable destination cannot be masked field by field. Returning a
		// bare marker is safer than returning the original, which may hold a
		// secret in a form this function cannot recognise.
		return MaskedValue
	}

	if parsed.User != nil {
		parsed.User = url.User(MaskedValue)
	}
	if parsed.RawQuery != "" {
		parsed.RawQuery = MaskedValue
	}
	if parsed.Fragment != "" {
		parsed.Fragment = MaskedValue
	}

	// Go escapes "*" inside userinfo, so the marker would render as %2A%2A%2A.
	// A mask a reader cannot recognise looks like corrupted data rather than a
	// deliberate redaction, so the escaped form is turned back into the marker.
	return strings.ReplaceAll(parsed.String(), url.QueryEscape(MaskedValue), MaskedValue)
}

// Public returns a copy of the channel safe to return in a response.
//
// The copy keeps every field except the destination, which is masked. The stored
// record is untouched, so delivery still reaches the real address.
func (c *Channel) Public() *Channel {
	if c == nil {
		return nil
	}

	masked := *c
	if c.Config != nil {
		masked.Config = make(map[string]string, len(c.Config))
		for key, value := range c.Config {
			masked.Config[key] = value
		}
		if destination, ok := masked.Config[ChannelConfigURL]; ok {
			masked.Config[ChannelConfigURL] = MaskChannelURL(destination)
		}
	}
	return &masked
}
