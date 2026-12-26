// Tests for the webhook adaptor.
//
// The adaptor reports what the destination answered as the delivery result, so
// these tests assert the reply reaches the protocol response on both the success
// and the failure path, and that the reply is bounded.
package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"eventhub/adaptorprotocol/protocol"
)

// channelFor returns a webhook channel pointing at the given URL.
func channelFor(url string) protocol.ChannelRef {
	return protocol.ChannelRef{
		Kind:   "webhook",
		Config: map[string]string{ConfigKeyURL: url},
	}
}

// TestExecuteReportsTheDestinationReplyAsTheResult asserts a 2xx reply is
// reported as the result, because it is what the destination said about the
// action.
func TestExecuteReportsTheDestinationReplyAsTheResult(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ticket":"INC-4711"}`))
	}))
	defer server.Close()

	response := execute(&protocol.Request{
		RequestID: "req-1",
		Channel:   channelFor(server.URL),
		Payload:   json.RawMessage(`{"event_id":"evt_1"}`),
		TimeoutMs: 5000,
	})

	if !response.Ok {
		t.Fatalf("execute() ok = false, want true (reason %q)", response.Reason)
	}
	if response.Result != `{"ticket":"INC-4711"}` {
		t.Fatalf("execute() result = %q, want the destination reply", response.Result)
	}
}

// TestExecuteReportsTheReplyOnAFailure asserts a non-2xx reply is still reported
// as the result, because the destination's explanation is the evidence an
// operator needs.
func TestExecuteReportsTheReplyOnAFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("payload rejected: missing field"))
	}))
	defer server.Close()

	response := execute(&protocol.Request{
		RequestID: "req-2",
		Channel:   channelFor(server.URL),
		Payload:   json.RawMessage(`{"event_id":"evt_1"}`),
		TimeoutMs: 5000,
	})

	if response.Ok {
		t.Fatal("execute() ok = true, want false for a 400 reply")
	}
	if response.Retryable {
		t.Fatalf("execute() retryable = true, want false for a 400 reply")
	}
	if response.Result != "payload rejected: missing field" {
		t.Fatalf("execute() result = %q, want the destination reply", response.Result)
	}
}

// TestExecuteReportsAnEmptyResultForASilentDestination asserts a destination
// that answers with no body yields an empty result rather than a diagnostic
// phrase, because the result field answers what the action produced.
func TestExecuteReportsAnEmptyResultForASilentDestination(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	response := execute(&protocol.Request{
		RequestID: "req-3",
		Channel:   channelFor(server.URL),
		Payload:   json.RawMessage(`{"event_id":"evt_1"}`),
		TimeoutMs: 5000,
	})

	if !response.Ok {
		t.Fatalf("execute() ok = false, want true (reason %q)", response.Reason)
	}
	if response.Result != "" {
		t.Fatalf("execute() result = %q, want an empty result", response.Result)
	}
}

// TestReadReplyIsBounded asserts a reply larger than the bound is cut to the
// bound rather than read whole, so a chatty destination cannot grow the
// adaptor's memory without limit.
func TestReadReplyIsBounded(t *testing.T) {
	reply, err := readReply(strings.NewReader(strings.Repeat("x", 100)), 10)
	if err != nil {
		t.Fatalf("readReply() failed: %v", err)
	}
	if len(reply) != 10 {
		t.Fatalf("readReply() returned %d bytes, want 10", len(reply))
	}
}

// TestReadReplyCapsAtTheProtocolResultBound asserts a channel asking for a
// larger limit than the protocol allows is capped, because the service would
// truncate the value anyway.
func TestReadReplyCapsAtTheProtocolResultBound(t *testing.T) {
	reply, err := readReply(strings.NewReader(strings.Repeat("x", protocol.MaxResultBytes+100)), protocol.MaxResultBytes*2)
	if err != nil {
		t.Fatalf("readReply() failed: %v", err)
	}
	if len(reply) != protocol.MaxResultBytes {
		t.Fatalf("readReply() returned %d bytes, want %d", len(reply), protocol.MaxResultBytes)
	}
}
