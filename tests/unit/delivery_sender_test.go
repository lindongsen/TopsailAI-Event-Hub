package unit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/models"
	"event_hub/src/services"
)

// webhookChannel builds a channel pointing at the given destination.
func webhookChannel(destination string) *models.Channel {
	return &models.Channel{
		ID:      "chan_test",
		Name:    "test",
		Kind:    models.ChannelKindWebhook,
		Config:  map[string]string{models.ChannelConfigURL: destination},
		Enabled: true,
	}
}

// samplePayload is a minimal delivery payload for transport tests.
func samplePayload() *models.DeliveryPayload {
	return &models.DeliveryPayload{
		DeliveryID: "dlv_test",
		EventID:    "evt_test",
		Source:     "app-a",
		Type:       "risk.op",
		IntakePath: "direct",
	}
}

// TestSendDeliversOn2xx proves a 2xx response is classified as delivered, because
// that is the only outcome that stops retrying.
func TestSendDeliversOn2xx(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	sender := services.NewWebhookSender(2 * time.Second)
	outcome := sender.Send(context.Background(), webhookChannel(server.URL), samplePayload())

	assert.True(t, outcome.Delivered)
	assert.False(t, outcome.Retryable)
}

// TestSendTreats4xxAsPermanent proves a 4xx response is not retried, because a
// destination that rejects the payload shape will reject it again.
func TestSendTreats4xxAsPermanent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()

	sender := services.NewWebhookSender(2 * time.Second)
	outcome := sender.Send(context.Background(), webhookChannel(server.URL), samplePayload())

	assert.False(t, outcome.Delivered)
	assert.False(t, outcome.Retryable)
	assert.Contains(t, outcome.Reason, "400")
}

// TestSendRetriesOnRequestTimeout proves 408 is retryable even though it is a 4xx,
// because a timeout is a temporary condition rather than a rejected payload.
func TestSendRetriesOnRequestTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusRequestTimeout)
	}))
	defer server.Close()

	sender := services.NewWebhookSender(2 * time.Second)
	outcome := sender.Send(context.Background(), webhookChannel(server.URL), samplePayload())

	assert.False(t, outcome.Delivered)
	assert.True(t, outcome.Retryable)
}

// TestSendRetriesOnTooManyRequests proves 429 is retryable, because a rate limit
// is a temporary condition.
func TestSendRetriesOnTooManyRequests(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()

	sender := services.NewWebhookSender(2 * time.Second)
	outcome := sender.Send(context.Background(), webhookChannel(server.URL), samplePayload())

	assert.False(t, outcome.Delivered)
	assert.True(t, outcome.Retryable)
}

// TestSendRetriesOn5xx proves a 5xx response is retryable, because the destination
// may recover.
func TestSendRetriesOn5xx(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	sender := services.NewWebhookSender(2 * time.Second)
	outcome := sender.Send(context.Background(), webhookChannel(server.URL), samplePayload())

	assert.False(t, outcome.Delivered)
	assert.True(t, outcome.Retryable)
	assert.Contains(t, outcome.Reason, "500")
}

// TestSendRetriesOnTransportFailure proves an unreachable destination is
// retryable, because the network may come back.
func TestSendRetriesOnTransportFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	destination := server.URL
	server.Close()

	sender := services.NewWebhookSender(500 * time.Millisecond)
	outcome := sender.Send(context.Background(), webhookChannel(destination), samplePayload())

	assert.False(t, outcome.Delivered)
	assert.True(t, outcome.Retryable)
}

// TestSendRejectsMissingChannel proves a nil channel is a permanent failure, so a
// delivery pointing at nothing does not consume the whole attempt budget.
func TestSendRejectsMissingChannel(t *testing.T) {
	sender := services.NewWebhookSender(time.Second)
	outcome := sender.Send(context.Background(), nil, samplePayload())

	assert.False(t, outcome.Delivered)
	assert.False(t, outcome.Retryable)
	assert.Contains(t, outcome.Reason, "channel")
}

// TestSendRejectsChannelWithoutDestination proves a channel with no destination is
// a permanent failure, because no retry can invent one.
func TestSendRejectsChannelWithoutDestination(t *testing.T) {
	sender := services.NewWebhookSender(time.Second)
	channel := &models.Channel{ID: "chan_test", Config: map[string]string{}}

	outcome := sender.Send(context.Background(), channel, samplePayload())

	assert.False(t, outcome.Delivered)
	assert.False(t, outcome.Retryable)
	assert.Contains(t, outcome.Reason, "destination")
}

// TestSendPostsJSONWithOriginFields proves the request body carries the origin
// fields, so a receiver can correlate the notification with the stored record.
func TestSendPostsJSONWithOriginFields(t *testing.T) {
	var received string
	var contentType string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType = r.Header.Get("Content-Type")
		buffer := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(buffer)
		received = string(buffer)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	sender := services.NewWebhookSender(2 * time.Second)
	outcome := sender.Send(context.Background(), webhookChannel(server.URL), samplePayload())

	require.True(t, outcome.Delivered)
	assert.Equal(t, "application/json", contentType)
	assert.Contains(t, received, `"source":"app-a"`)
	assert.Contains(t, received, `"intake_path":"direct"`)
}
