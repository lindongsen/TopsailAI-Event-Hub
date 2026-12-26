// Command event-hub-adaptor-webhook delivers an action to an HTTP endpoint.
//
// It is an independent program. Event Hub never links it and never runs a
// caller-supplied script: the deployment manifest names this binary, and Event
// Hub starts it once per action, writes one JSON request to its stdin, and reads
// one JSON response from its stdout.
//
// The adaptor owns everything kind-specific. It decides which configuration keys
// a webhook channel needs, how the URL is checked, which response statuses mean
// success, and which failures are worth retrying. Event Hub owns only the child
// lifecycle, the timeout, and the outcome classification.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"eventhub/adaptorprotocol/protocol"
)

// ConfigKeyURL is the channel configuration key holding the destination.
//
// The key is part of the contract between the operator and this adaptor. Event
// Hub stores the config map as opaque strings and never interprets it, so a
// rename here is a change to this project alone.
const ConfigKeyURL = "url"

// ConfigKeyTimeoutSeconds names an optional per-channel override of the request
// timeout.
//
// The override exists because one destination may legitimately need a longer
// budget than another, and the deployment-wide timeout is the wrong knob for it.
// It can never exceed the budget Event Hub allows, because a deadline the parent
// enforces independently is the one that decides when the attempt ends.
const ConfigKeyTimeoutSeconds = "timeout_seconds"

// ConfigKeyMaxResponseBytes bounds how much of the destination's reply is read.
const ConfigKeyMaxResponseBytes = "max_response_bytes"

// defaultMaxResponseBytes is how much of a reply is retained for diagnostics.
const defaultMaxResponseBytes = 4096

// defaultTimeout is the request timeout when the channel names none.
const defaultTimeout = 10 * time.Second

// maxTimeout is the largest per-channel timeout this adaptor will honour.
//
// The bound is what stops one channel from holding a worker slot for an hour. It
// is deliberately far above any reasonable destination so it only rejects a
// configuration that is obviously wrong.
const maxTimeout = 5 * time.Minute

// main reads one request, performs one attempt, and writes one response.
//
// Every exit path writes a response. A process that exits without answering
// leaves Event Hub with a broken-adaptor failure and no explanation, so the
// failure is always reported through the protocol instead.
func main() {
	request, err := protocol.ReadRequest()
	if err != nil {
		// Without a request there is no request identifier to echo, so the
		// failure can only be reported on stderr. Event Hub attaches the stderr
		// tail to the reason it stores, so this is still diagnosable.
		fmt.Fprintf(os.Stderr, "webhook adaptor: %v\n", err)
		os.Exit(1)
	}

	response := handle(request)
	if err := protocol.WriteResponse(response); err != nil {
		fmt.Fprintf(os.Stderr, "webhook adaptor: %v\n", err)
		os.Exit(1)
	}
}

// handle performs the action the request names.
func handle(request *protocol.Request) *protocol.Response {
	switch request.Action {
	case protocol.ActionValidate:
		return validate(request)
	case protocol.ActionExecute:
		return execute(request)
	default:
		// An unknown action is a permanent failure. Retrying cannot make the
		// service ask a different question, and answering ok would claim an
		// action that never happened.
		return protocol.Fail(request.RequestID, fmt.Sprintf("unsupported action %q", request.Action), false)
	}
}

// validate checks that the channel configuration can produce a working request.
//
// It runs at channel create and update, so a malformed destination is caught
// while an operator is looking at the configuration rather than during an
// incident when the action that mattered is already lost.
func validate(request *protocol.Request) *protocol.Response {
	destination, err := destinationURL(request.Channel)
	if err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	if _, err := requestTimeout(request.Channel); err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	if _, err := maxResponseBytes(request.Channel); err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}

	// The scheme and host are checked without a network call. A DNS lookup here
	// would make channel creation depend on the resolver and on the destination
	// being up, which is not what a configuration check is for.
	if destination.Scheme != "http" && destination.Scheme != "https" {
		return protocol.Fail(request.RequestID,
			fmt.Sprintf("config.%s must use http or https", ConfigKeyURL), false)
	}
	if strings.TrimSpace(destination.Host) == "" {
		return protocol.Fail(request.RequestID,
			fmt.Sprintf("config.%s must include a host", ConfigKeyURL), false)
	}
	return protocol.Ok(request.RequestID)
}

// execute performs one delivery attempt.
//
// The classification follows the destination's answer: a 2xx is success, a 4xx is
// permanent except for a timeout or a rate limit, and a 5xx or a transport
// failure is retryable because the destination may recover.
func execute(request *protocol.Request) *protocol.Response {
	destination, err := destinationURL(request.Channel)
	if err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}

	timeout, err := requestTimeout(request.Channel)
	if err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	limit, err := maxResponseBytes(request.Channel)
	if err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}

	// The per-channel timeout is capped by the budget Event Hub allows, because
	// that budget is what decides when the attempt ends. A channel asking for
	// longer would only be killed mid-request.
	if budget := time.Duration(request.TimeoutMs) * time.Millisecond; budget > 0 && timeout > budget {
		timeout = budget
	}

	body, err := json.Marshal(request.Payload)
	if err != nil {
		return protocol.Fail(request.RequestID, fmt.Sprintf("encode payload: %v", err), false)
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, destination.String(), bytes.NewReader(body))
	if err != nil {
		return protocol.Fail(request.RequestID, fmt.Sprintf("build request: %v", err), false)
	}
	httpRequest.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: timeout}
	httpResponse, err := client.Do(httpRequest)
	if err != nil {
		// A transport failure is retryable: the destination was never reached,
		// so the attempt says nothing about the payload.
		return protocol.Fail(request.RequestID, fmt.Sprintf("send request: %v", err), true)
	}
	// The reply is read before the body is closed, because it is the result of
	// the action: a destination that answers with a ticket number or a job
	// identifier is telling the operator what happened, and discarding it would
	// leave the delivery with no evidence beyond the status code.
	reply, readErr := readReply(httpResponse.Body, limit)
	_ = httpResponse.Body.Close()
	if readErr != nil {
		// A reply that could not be read is still a completed request: the
		// status code already says whether the destination accepted the
		// payload, so the failure is reported as a missing result rather than
		// as a failed delivery.
		reply = ""
	}

	if httpResponse.StatusCode >= 200 && httpResponse.StatusCode < 300 {
		response := protocol.Ok(request.RequestID)
		response.Result = reply
		return response
	}

	reason := fmt.Sprintf("destination returned status %d", httpResponse.StatusCode)
	var response *protocol.Response
	switch {
	case httpResponse.StatusCode == http.StatusRequestTimeout ||
		httpResponse.StatusCode == http.StatusTooManyRequests:
		response = protocol.Fail(request.RequestID, reason, true)
	case httpResponse.StatusCode >= 400 && httpResponse.StatusCode < 500:
		response = protocol.Fail(request.RequestID, reason, false)
	default:
		response = protocol.Fail(request.RequestID, reason, true)
	}
	response.Result = reply
	return response
}

// readReply reads at most limit bytes of the destination's reply.
//
// The bound is the channel's configured limit, capped by the protocol's result
// bound, because a reply larger than the result bound would be truncated by the
// service anyway and reading it would only grow the adaptor's memory. The reply
// is trimmed of surrounding whitespace so a trailing newline does not become the
// whole result.
func readReply(body io.Reader, limit int64) (string, error) {
	if limit <= 0 || limit > protocol.MaxResultBytes {
		limit = protocol.MaxResultBytes
	}
	raw, err := io.ReadAll(io.LimitReader(body, limit))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

// destinationURL reads and checks the destination from the channel config.
func destinationURL(channel protocol.ChannelRef) (*url.URL, error) {
	raw := strings.TrimSpace(channel.Config[ConfigKeyURL])
	if raw == "" {
		return nil, fmt.Errorf("config.%s is required", ConfigKeyURL)
	}

	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("config.%s is not a valid URL: %w", ConfigKeyURL, err)
	}
	return parsed, nil
}

// requestTimeout returns the per-attempt timeout for the channel.
func requestTimeout(channel protocol.ChannelRef) (time.Duration, error) {
	raw := strings.TrimSpace(channel.Config[ConfigKeyTimeoutSeconds])
	if raw == "" {
		return defaultTimeout, nil
	}

	var seconds int64
	if _, err := fmt.Sscanf(raw, "%d", &seconds); err != nil {
		return 0, fmt.Errorf("config.%s must be a whole number of seconds", ConfigKeyTimeoutSeconds)
	}
	if seconds <= 0 {
		return 0, fmt.Errorf("config.%s must be greater than zero", ConfigKeyTimeoutSeconds)
	}

	timeout := time.Duration(seconds) * time.Second
	if timeout > maxTimeout {
		return 0, fmt.Errorf("config.%s must not exceed %s", ConfigKeyTimeoutSeconds, maxTimeout)
	}
	return timeout, nil
}

// maxResponseBytes returns how much of a reply is retained for diagnostics.
func maxResponseBytes(channel protocol.ChannelRef) (int64, error) {
	raw := strings.TrimSpace(channel.Config[ConfigKeyMaxResponseBytes])
	if raw == "" {
		return defaultMaxResponseBytes, nil
	}

	var limit int64
	if _, err := fmt.Sscanf(raw, "%d", &limit); err != nil {
		return 0, fmt.Errorf("config.%s must be a whole number of bytes", ConfigKeyMaxResponseBytes)
	}
	if limit <= 0 {
		return 0, fmt.Errorf("config.%s must be greater than zero", ConfigKeyMaxResponseBytes)
	}
	return limit, nil
}
