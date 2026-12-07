package services

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"event_hub/src/models"
)

// DeliveryOutcome classifies one delivery attempt.
type DeliveryOutcome struct {
	// Delivered reports that the destination accepted the payload.
	Delivered bool
	// Retryable reports that another attempt could succeed. It is only meaningful
	// when Delivered is false.
	Retryable bool
	// Reason describes the failure for the stored last_error field.
	Reason string
}

// DeliverySender performs one HTTP attempt against a webhook channel.
//
// It is an interface so the retry policy can be verified without a live
// destination, and so the worker never depends on the concrete transport.
type DeliverySender interface {
	Send(ctx context.Context, channel *models.Channel, payload *models.DeliveryPayload) DeliveryOutcome
}

// WebhookSender posts a delivery payload to a webhook destination.
type WebhookSender struct {
	client *http.Client
}

// NewWebhookSender builds a sender with a bounded per-attempt timeout.
//
// The timeout is mandatory: a destination that accepts the connection and never
// answers would otherwise hold a worker slot forever, and the backlog would grow
// while nothing is delivered.
func NewWebhookSender(timeout time.Duration) *WebhookSender {
	return &WebhookSender{
		client: &http.Client{Timeout: timeout},
	}
}

// Send performs one attempt and classifies the result.
//
// A 2xx response is success. A 4xx response is treated as permanent except for
// 408 and 429, because a destination that rejects the payload shape will reject it
// again, while a timeout or a rate limit is a temporary condition. A 5xx response
// and a transport failure are retryable, because the destination may recover.
//
// The classification decides whether the attempt budget is spent on a retry that
// could plausibly succeed, so a permanent rejection does not consume every
// remaining attempt before the delivery is marked dead.
func (s *WebhookSender) Send(ctx context.Context, channel *models.Channel, payload *models.DeliveryPayload) DeliveryOutcome {
	if channel == nil {
		return DeliveryOutcome{Retryable: false, Reason: "channel is missing"}
	}

	destination := strings.TrimSpace(channel.Config[models.ChannelConfigURL])
	if destination == "" {
		return DeliveryOutcome{Retryable: false, Reason: "channel has no destination"}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return DeliveryOutcome{Retryable: false, Reason: fmt.Sprintf("encode payload: %v", err)}
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, destination, bytes.NewReader(body))
	if err != nil {
		return DeliveryOutcome{Retryable: false, Reason: fmt.Sprintf("build request: %v", err)}
	}
	request.Header.Set("Content-Type", "application/json")

	response, err := s.client.Do(request)
	if err != nil {
		return DeliveryOutcome{Retryable: true, Reason: fmt.Sprintf("send request: %v", err)}
	}
	defer func() {
		// The body must be drained and closed so the connection can be reused.
		// Leaving it open would leak a connection per attempt.
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		_ = response.Body.Close()
	}()

	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return DeliveryOutcome{Delivered: true}
	}

	reason := fmt.Sprintf("destination returned status %d", response.StatusCode)
	switch {
	case response.StatusCode == http.StatusRequestTimeout || response.StatusCode == http.StatusTooManyRequests:
		return DeliveryOutcome{Retryable: true, Reason: reason}
	case response.StatusCode >= 400 && response.StatusCode < 500:
		return DeliveryOutcome{Retryable: false, Reason: reason}
	default:
		return DeliveryOutcome{Retryable: true, Reason: reason}
	}
}
