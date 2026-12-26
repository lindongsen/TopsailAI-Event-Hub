package models

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

// Channel kinds.
//
// The kind is the name of an action adaptor, not a behaviour the service
// implements. Event Hub ships four, `webhook`, `local_notify`, `script`, and
// `email`, and the manifest can register any other kind, so adding a fifth is a
// deployment change rather than a code change.
//
// The service deliberately hardcodes no kind-specific rule. A kind whose binary
// is missing is rejected at channel creation, which is what keeps the list open
// without letting a channel be stored that could never deliver.
const (
	ChannelKindWebhook     = "webhook"
	ChannelKindLocalNotify = "local_notify"
	ChannelKindScript      = "script"
	ChannelKindEmail       = "email"
)

// ChannelConfigURL is the configuration key holding the destination of a webhook
// channel.
//
// It is a webhook-specific key. The service does not validate it: the webhook
// adaptor owns that rule, so a kind-specific requirement never has to be added to
// the service.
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

// Validate rejects a channel that is not shaped like a channel.
//
// It checks only what every kind has in common: a name and a kind. The
// kind-specific rules belong to the adaptor that owns the kind, and the service
// asks the adaptor through the router at channel create and update.
//
// Keeping the kind-specific rules out of the service is what makes the kind list
// open. A service that hardcoded "webhook needs a URL" could not accept a new
// kind without a code change, which is exactly the coupling this seam removes.
func (c *Channel) Validate() error {
	if strings.TrimSpace(c.Name) == "" {
		return fmt.Errorf("name is required")
	}
	if strings.TrimSpace(c.Kind) == "" {
		return fmt.Errorf("kind is required")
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
