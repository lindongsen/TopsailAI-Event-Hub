// Package protocol is the wire contract between Event Hub and an action adaptor.
//
// It is duplicated into every adaptor project on purpose. An adaptor is an
// independent program that may live in its own repository, so it cannot import a
// package from the Event Hub module. The two copies are kept identical by a
// comparison test, which is what makes the duplication safe: a drift between the
// contract the service speaks and the contract an adaptor answers is caught by a
// test rather than by a delivery that fails in production.
//
// The contract is deliberately one JSON object per line over stdin and stdout.
// stdout is the protocol channel and stderr is diagnostics, so an adaptor may
// write logs freely without corrupting the answer.
package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// ProtocolVersion is the wire contract version.
//
// Both sides state it on every message and the driver rejects a mismatch, so an
// adaptor built against a different contract fails loudly instead of silently
// answering a question it did not understand.
const ProtocolVersion = "event_hub.action.v1"

// Action names the two things Event Hub asks an adaptor to do.
const (
	// ActionValidate asks whether a channel configuration is usable. It runs at
	// channel create and update, so a malformed destination is caught when the
	// operator configures it rather than during an incident.
	ActionValidate = "validate"

	// ActionExecute asks the adaptor to perform one delivery attempt.
	ActionExecute = "execute"
)

// MaxResponseBytes bounds one response line.
const MaxResponseBytes = 64 * 1024

// MaxReasonBytes bounds the reason an adaptor reports.
//
// The reason is stored in deliveries.last_error and returned by the API, so an
// unbounded or credential-bearing reason would leak into every response that
// lists a delivery.
const MaxReasonBytes = 512

// MaxResultBytes bounds the result an adaptor reports.
//
// The result is stored in deliveries.result and returned by the API, so it is
// bounded for the same reason as the reason: an unbounded value would grow the
// stored row and every response that lists a delivery. It is larger than the
// reason because a result is the evidence of what the action did, not a summary
// of why it failed.
const MaxResultBytes = 4096

// ChannelRef is the channel an action is performed for.
//
// It carries the kind, the name, and the config map, and nothing else. The
// channel identifier is not included because an adaptor has no use for it and
// the narrower the request, the less an adaptor can infer about the system.
type ChannelRef struct {
	Kind   string            `json:"kind"`
	Name   string            `json:"name"`
	Config map[string]string `json:"config"`
}

// Request is the single JSON object an adaptor reads from stdin.
//
// TimeoutMs is the budget Event Hub allows for this action. The adaptor may use
// it to bound its own work, but Event Hub enforces it independently: a deadline
// the child is free to ignore is not a deadline.
type Request struct {
	Protocol  string          `json:"protocol"`
	Action    string          `json:"action"`
	RequestID string          `json:"request_id"`
	Channel   ChannelRef      `json:"channel"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	TimeoutMs int64           `json:"timeout_ms,omitempty"`
}

// Response is the single JSON object an adaptor writes to stdout.
//
// Ok reports whether the action happened. Retryable reports whether another
// attempt could succeed and is only meaningful when Ok is false. Reason
// describes the failure and must carry no credential.
type Response struct {
	Protocol  string `json:"protocol"`
	RequestID string `json:"request_id"`
	Ok        bool   `json:"ok"`
	Retryable bool   `json:"retryable"`
	Reason    string `json:"reason"`
	Result    string `json:"result,omitempty"`
}

// EncodeRequest renders one request as a single newline-terminated line.
func EncodeRequest(request *Request) ([]byte, error) {
	if request == nil {
		return nil, fmt.Errorf("request is missing")
	}
	if strings.TrimSpace(request.Protocol) == "" {
		request.Protocol = ProtocolVersion
	}

	encoded, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("encode request: %w", err)
	}
	return append(encoded, '\n'), nil
}

// DecodeResponse parses and validates one response line.
//
// Validation is strict on purpose. A response that does not state the protocol,
// does not echo the request identifier, or is not a JSON object is treated as a
// broken adaptor rather than as a successful action, because guessing the
// meaning of an ambiguous answer would turn a delivery failure into a delivery
// success.
func DecodeResponse(line []byte, wantRequestID string) (*Response, error) {
	trimmed := strings.TrimSpace(string(line))
	if trimmed == "" {
		return nil, fmt.Errorf("adaptor returned no response")
	}

	var response Response
	if err := json.Unmarshal([]byte(trimmed), &response); err != nil {
		return nil, fmt.Errorf("adaptor response is not valid JSON: %w", err)
	}

	if got := strings.TrimSpace(response.Protocol); got != ProtocolVersion {
		return nil, fmt.Errorf("adaptor protocol is %q, want %q", got, ProtocolVersion)
	}
	if got := strings.TrimSpace(response.RequestID); got != wantRequestID {
		return nil, fmt.Errorf("adaptor echoed request_id %q, want %q", got, wantRequestID)
	}

	// A reason longer than the bound is truncated rather than rejected. The
	// failure it describes is still worth recording, and rejecting the response
	// would discard a real outcome in favour of a less useful one.
	if len(response.Reason) > MaxReasonBytes {
		response.Reason = response.Reason[:MaxReasonBytes]
	}
	// A result may be binary: a script's stdout or a destination's reply is not
	// guaranteed to be text. The stored column is text and PostgreSQL refuses
	// invalid UTF-8, so invalid bytes are replaced before the value is bounded.
	response.Result = strings.ToValidUTF8(response.Result, "\uFFFD")
	// The result is bounded the same way. Truncation is rune-safe because the
	// stored column is text: a cut inside a multi-byte character would leave
	// invalid UTF-8 that PostgreSQL refuses to store, turning a recorded outcome
	// into a failed write.
	if len(response.Result) > MaxResultBytes {
		response.Result = truncateUTF8(response.Result, MaxResultBytes)
	}
	return &response, nil
}

// truncateUTF8 cuts a string to at most limit bytes without splitting a
// multi-byte character.
func truncateUTF8(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}

// WriteResponse renders one response as a single newline-terminated line.
func WriteResponse(response *Response) error {
	if response == nil {
		return fmt.Errorf("response is missing")
	}
	if strings.TrimSpace(response.Protocol) == "" {
		response.Protocol = ProtocolVersion
	}

	encoded, err := json.Marshal(response)
	if err != nil {
		return fmt.Errorf("encode response: %w", err)
	}
	encoded = append(encoded, '\n')

	if _, err := stdoutWriter.Write(encoded); err != nil {
		return fmt.Errorf("write response: %w", err)
	}
	return nil
}

// Ok builds a successful response for a request.
func Ok(requestID string) *Response {
	return &Response{Protocol: ProtocolVersion, RequestID: requestID, Ok: true}
}

// Fail builds a failed response for a request.
func Fail(requestID, reason string, retryable bool) *Response {
	if len(reason) > MaxReasonBytes {
		reason = reason[:MaxReasonBytes]
	}
	return &Response{
		Protocol:  ProtocolVersion,
		RequestID: requestID,
		Ok:        false,
		Retryable: retryable,
		Reason:    reason,
	}
}
