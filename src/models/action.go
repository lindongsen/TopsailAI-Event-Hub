package models

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
)

// Channel kinds. The MVP supports one kind on purpose: a channel that cannot be
// verified end to end is a promise the service cannot keep, so email and chat
// channels are excluded until they can be tested against a real endpoint.
const (
	ChannelKindWebhook = "webhook"
)

// ChannelConfigURL is the configuration key holding the destination of a webhook
// channel.
const ChannelConfigURL = "url"

// Channel is a destination an action can be delivered to.
//
// A channel is a separate resource from an action rule because several rules may
// notify the same destination. Embedding the destination in each rule would make
// an address change a multi-row edit and would let two rules disagree about where
// the same action goes.
type Channel struct {
	ID         string            `json:"channel_id"`
	Name       string            `json:"name"`
	Kind       string            `json:"kind"`
	Config     map[string]string `json:"config"`
	Enabled    bool              `json:"enabled"`
	CreateAtMs int64             `json:"create_at_ms"`
	UpdateAtMs int64             `json:"update_at_ms"`
}

// Validate rejects a channel that could not be delivered to.
//
// The destination is checked at configuration time rather than at delivery time,
// because a malformed address discovered during an incident is discovered too
// late: the action that mattered is already lost.
func (c *Channel) Validate() error {
	if strings.TrimSpace(c.Name) == "" {
		return fmt.Errorf("name is required")
	}
	if c.Kind != ChannelKindWebhook {
		return fmt.Errorf("kind must be %q", ChannelKindWebhook)
	}

	destination := strings.TrimSpace(c.Config[ChannelConfigURL])
	if destination == "" {
		return fmt.Errorf("config.%s is required", ChannelConfigURL)
	}
	parsed, err := url.Parse(destination)
	if err != nil {
		return fmt.Errorf("config.%s is not a valid URL: %w", ChannelConfigURL, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("config.%s must use http or https", ChannelConfigURL)
	}
	if strings.TrimSpace(parsed.Host) == "" {
		return fmt.Errorf("config.%s must include a host", ChannelConfigURL)
	}
	return nil
}

// ActionRule decides which channel is notified about an event.
//
// It is the third rule type and the only one that may route on a label. A signal
// rule decides whether an event exists, a label rule describes it, and an action
// rule acts on that description. Keeping them apart is what makes "high risk goes
// to channel A" a configuration change rather than a code change.
type ActionRule struct {
	ID         string      `json:"rule_id"`
	Name       string      `json:"name"`
	Enabled    bool        `json:"enabled"`
	Priority   int         `json:"priority"`
	Conditions []Condition `json:"conditions"`
	ChannelID  string      `json:"channel_id"`
	CreateAtMs int64       `json:"create_at_ms"`
	UpdateAtMs int64       `json:"update_at_ms"`
}

// Validate rejects a rule that could not be evaluated or that names no
// destination.
//
// A rule with no conditions would notify a channel about every event in the
// system, which is almost never what an operator means. A rule with no channel
// would match an event and then have nowhere to send it.
func (r *ActionRule) Validate() error {
	if strings.TrimSpace(r.Name) == "" {
		return fmt.Errorf("name is required")
	}
	if len(r.Conditions) == 0 {
		return fmt.Errorf("at least one condition is required")
	}
	for index := range r.Conditions {
		if err := r.Conditions[index].validate(scopeAction); err != nil {
			return fmt.Errorf("condition %d: %w", index, err)
		}
	}
	if strings.TrimSpace(r.ChannelID) == "" {
		return fmt.Errorf("channel_id is required")
	}
	return nil
}

// Matches reports whether every condition matches the event, including its
// labels. Conditions are combined with AND, so adding a condition can only narrow
// a rule.
func (r *ActionRule) Matches(event *Event) bool {
	if !r.Enabled || event == nil {
		return false
	}

	target := eventTarget(event)
	for index := range r.Conditions {
		if !r.Conditions[index].matches(target) {
			return false
		}
	}
	return true
}

// NewChannelID returns a random identifier for a channel created through the API.
func NewChannelID() string {
	return randomID("chan_")
}

// NewActionRuleID returns a random identifier for an action rule created through
// the API. The prefix keeps the three rule types distinguishable in a log line.
func NewActionRuleID() string {
	return randomID("arule_")
}

// randomID returns a prefixed random identifier, or an empty string when the
// system random source fails. The caller reports the failure rather than storing
// a record with a predictable identifier.
func randomID(prefix string) string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	return prefix + hex.EncodeToString(buf)
}
