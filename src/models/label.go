package models

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Label is one key-value pair attached to a stored event. The vocabulary belongs
// to the operator: the service never hardcodes a key or a value, because a
// classification scheme that the service invents cannot describe a business it
// does not know.
type Label struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// LabelRule attaches labels to an event whose attributes match its conditions.
//
// It is a separate rule type from a signal rule on purpose. A signal rule decides
// whether an event exists at all; a label rule only describes an event that
// already exists. Merging the two would make "was this recorded" and "how is this
// classified" the same question, and neither could be answered independently.
type LabelRule struct {
	ID         string            `json:"rule_id"`
	Name       string            `json:"name"`
	Enabled    bool              `json:"enabled"`
	Priority   int               `json:"priority"`
	Conditions []Condition       `json:"conditions"`
	Labels     map[string]string `json:"labels"`
	CreateAtMs int64             `json:"create_at_ms"`
	UpdateAtMs int64             `json:"update_at_ms"`
}

// Validate rejects a rule that could not be evaluated or that would attach
// nothing. A rule with no conditions would label every event in the system, and a
// rule with no labels would match events without changing them; both are almost
// never what an operator means.
func (r *LabelRule) Validate() error {
	if strings.TrimSpace(r.Name) == "" {
		return fmt.Errorf("name is required")
	}
	if len(r.Conditions) == 0 {
		return fmt.Errorf("at least one condition is required")
	}
	for index := range r.Conditions {
		if err := r.Conditions[index].validate(scopeLabel); err != nil {
			return fmt.Errorf("condition %d: %w", index, err)
		}
	}
	if len(r.Labels) == 0 {
		return fmt.Errorf("at least one label is required")
	}
	for key := range r.Labels {
		// An empty key cannot be queried or displayed, so it is rejected. The
		// value is deliberately unrestricted: an empty value is a legitimate way
		// to record that a label is present without carrying a payload.
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("label key must not be empty")
		}
	}
	return nil
}

// Matches reports whether every condition matches the event. Conditions are
// combined with AND, so adding a condition can only narrow a rule.
//
// The evaluation reuses the same condition semantics as a signal rule by probing
// with the event's origin fields and payload. Sharing the evaluator is what keeps
// the rule types from drifting apart in how they read a condition. The probe
// deliberately omits labels: a label rule computes labels, so reading one would
// make the outcome depend on the order in which rules happen to run.
func (r *LabelRule) Matches(event *Event) bool {
	if !r.Enabled || event == nil {
		return false
	}

	target := &matchTarget{
		Source: event.Source,
		Type:   event.Type,
		Data:   json.RawMessage(event.Data),
	}
	for index := range r.Conditions {
		if !r.Conditions[index].matches(target) {
			return false
		}
	}
	return true
}

// ResolveLabels applies every matching rule in priority order and returns the
// labels the event must carry.
//
// When two rules assign the same key, the higher-priority rule wins. The result is
// therefore deterministic: the same event and the same rule set always produce the
// same labels, so a repeated submission cannot change an event's classification.
func ResolveLabels(rules []LabelRule, event *Event) map[string]string {
	resolved := make(map[string]string)
	if event == nil {
		return resolved
	}

	// Rules arrive ordered by priority descending, so the first assignment of a
	// key is the winning one and a later rule cannot overwrite it.
	for index := range rules {
		if !rules[index].Matches(event) {
			continue
		}
		for key, value := range rules[index].Labels {
			if _, taken := resolved[key]; taken {
				continue
			}
			resolved[key] = value
		}
	}
	return resolved
}

// SortedLabels renders a label set as a stable slice. A map has no order, so a
// response built directly from it would change shape between identical requests
// and make a diff of two responses meaningless.
func SortedLabels(labels map[string]string) []Label {
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	ordered := make([]Label, 0, len(keys))
	for _, key := range keys {
		ordered = append(ordered, Label{Key: key, Value: labels[key]})
	}
	return ordered
}

// NewLabelRuleID returns a random identifier for a label rule created through the
// API. The prefix keeps the three rule types distinguishable in a log line.
func NewLabelRuleID() string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	return "lrule_" + hex.EncodeToString(buf)
}
