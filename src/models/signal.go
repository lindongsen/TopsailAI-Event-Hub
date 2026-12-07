package models

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Signal operators. A rule condition compares one signal field against one
// value. The set is deliberately small: every operator here is unambiguous and
// testable, and an operator that cannot be explained in one sentence does not
// belong in a configuration surface.
const (
	OperatorEquals   = "eq"
	OperatorNotEqual = "ne"
	OperatorContains = "contains"
	OperatorPrefix   = "prefix"
	OperatorExists   = "exists"
)

// Matchable condition fields. A condition names one of these, a data key
// prefixed with "data.", or a label key prefixed with "label.".
//
// The label scope exists because an action rule routes on classification: "risk is
// high, so notify channel A" is a condition on a label, not on the payload. A
// signal rule and a label rule reject that scope, because a signal carries no
// labels and a label rule would be reading the value it is about to compute.
const (
	FieldSource = "source"
	FieldType   = "type"
	DataPrefix  = "data."
	LabelPrefix = "label."
)

// Signal is a raw observation from a log pipeline. It is not an event: it only
// becomes one when an enabled signal rule matches it.
type Signal struct {
	ID     string          `json:"id"`
	Source string          `json:"source"`
	Type   string          `json:"type"`
	Data   json.RawMessage `json:"data"`
}

// Validate reports the first missing required attribute by name.
func (s *Signal) Validate() error {
	if strings.TrimSpace(s.ID) == "" {
		return fmt.Errorf("id is required")
	}
	if strings.TrimSpace(s.Source) == "" {
		return fmt.Errorf("source is required")
	}
	if strings.TrimSpace(s.Type) == "" {
		return fmt.Errorf("type is required")
	}
	return nil
}

// Condition is one field-operator-value comparison inside a rule.
type Condition struct {
	Field    string `json:"field"`
	Operator string `json:"operator"`
	Value    string `json:"value"`
}

// conditionScope names the field scopes a rule type may reference. A signal rule
// and a label rule see no labels, so they reject the label scope instead of
// storing a condition that could never be true.
type conditionScope struct {
	allowLabels bool
}

// scopeSignal is the scope of a signal rule: a raw signal carries no labels.
var scopeSignal = conditionScope{allowLabels: false}

// scopeLabel is the scope of a label rule. It rejects the label scope on purpose:
// a label rule computes labels, so reading a label would make the outcome depend
// on the order in which rules happen to run.
var scopeLabel = conditionScope{allowLabels: false}

// scopeAction is the scope of an action rule. It is the only rule type that may
// route on a label, because routing on classification is the whole point of
// separating action rules from label rules.
var scopeAction = conditionScope{allowLabels: true}

// Validate rejects a condition that could never be evaluated, so a stored rule
// is always executable. It applies the signal scope, which is the narrowest one.
func (c *Condition) Validate() error {
	return c.validate(scopeSignal)
}

// validate rejects a condition that could never be evaluated under the given
// scope, so a stored rule is always executable.
func (c *Condition) validate(scope conditionScope) error {
	field := strings.TrimSpace(c.Field)
	if field == "" {
		return fmt.Errorf("condition field is required")
	}
	if err := validateField(field, scope); err != nil {
		return err
	}

	switch c.Operator {
	case OperatorEquals, OperatorNotEqual, OperatorContains, OperatorPrefix:
		if strings.TrimSpace(c.Value) == "" {
			return fmt.Errorf("condition value is required for operator %q", c.Operator)
		}
	case OperatorExists:
		// "exists" asks whether the field is present, so a value would be
		// meaningless and is rejected rather than silently ignored.
		if strings.TrimSpace(c.Value) != "" {
			return fmt.Errorf("condition value must be empty for operator %q", OperatorExists)
		}
	default:
		return fmt.Errorf("condition operator must be one of %q, %q, %q, %q, %q",
			OperatorEquals, OperatorNotEqual, OperatorContains, OperatorPrefix, OperatorExists)
	}
	return nil
}

// validateField rejects a field name that the scope cannot resolve.
func validateField(field string, scope conditionScope) error {
	if strings.HasPrefix(field, LabelPrefix) {
		if !scope.allowLabels {
			return fmt.Errorf("condition field %q is not available to this rule type", field)
		}
		if strings.TrimSpace(strings.TrimPrefix(field, LabelPrefix)) == "" {
			return fmt.Errorf("condition field %q needs a label key", field)
		}
		return nil
	}

	if field != FieldSource && field != FieldType && !strings.HasPrefix(field, DataPrefix) {
		if scope.allowLabels {
			return fmt.Errorf("condition field must be %q, %q, %q<key>, or %q<key>",
				FieldSource, FieldType, DataPrefix, LabelPrefix)
		}
		return fmt.Errorf("condition field must be %q, %q, or %q<key>", FieldSource, FieldType, DataPrefix)
	}
	if strings.HasPrefix(field, DataPrefix) && strings.TrimSpace(strings.TrimPrefix(field, DataPrefix)) == "" {
		return fmt.Errorf("condition field %q needs a data key", field)
	}
	return nil
}

// SignalRule decides whether a raw signal becomes an event. It never attaches
// labels and never selects a channel; those are separate rule types.
type SignalRule struct {
	ID         string      `json:"rule_id"`
	Name       string      `json:"name"`
	Enabled    bool        `json:"enabled"`
	Priority   int         `json:"priority"`
	Conditions []Condition `json:"conditions"`
	CreateAtMs int64       `json:"create_at_ms"`
	UpdateAtMs int64       `json:"update_at_ms"`
}

// Validate rejects a rule that could not be evaluated or that would match
// everything. A rule with no conditions is refused because it would promote
// every signal in the system, which is almost never what an operator means.
func (r *SignalRule) Validate() error {
	if strings.TrimSpace(r.Name) == "" {
		return fmt.Errorf("name is required")
	}
	if len(r.Conditions) == 0 {
		return fmt.Errorf("at least one condition is required")
	}
	for index := range r.Conditions {
		if err := r.Conditions[index].Validate(); err != nil {
			return fmt.Errorf("condition %d: %w", index, err)
		}
	}
	return nil
}

// Matches reports whether every condition matches the signal. Conditions are
// combined with AND, so adding a condition can only narrow a rule.
func (r *SignalRule) Matches(signal *Signal) bool {
	if !r.Enabled || signal == nil {
		return false
	}
	target := signalTarget(signal)
	for index := range r.Conditions {
		if !r.Conditions[index].matches(target) {
			return false
		}
	}
	return true
}

// matchTarget is the resolved view a condition is evaluated against. It carries
// the origin fields, the payload, and the labels of the record being classified,
// so one evaluator serves every rule type instead of each type reimplementing
// comparison semantics.
type matchTarget struct {
	Source string
	Type   string
	Data   json.RawMessage
	Labels map[string]string
}

// signalTarget builds the evaluation view of a raw signal. A signal carries no
// labels, so the label scope resolves to absent.
func signalTarget(signal *Signal) *matchTarget {
	return &matchTarget{Source: signal.Source, Type: signal.Type, Data: signal.Data}
}

// eventTarget builds the evaluation view of a stored event, including the labels
// it carries. Action rules read this view to route on classification.
func eventTarget(event *Event) *matchTarget {
	labels := make(map[string]string, len(event.Labels))
	for _, label := range event.Labels {
		labels[label.Key] = label.Value
	}
	return &matchTarget{
		Source: event.Source,
		Type:   event.Type,
		Data:   json.RawMessage(event.Data),
		Labels: labels,
	}
}

// matches evaluates one condition against the target.
func (c *Condition) matches(target *matchTarget) bool {
	actual, present := targetField(target, c.Field)

	if c.Operator == OperatorExists {
		return present
	}
	if !present {
		// A missing field cannot satisfy a comparison. Treating it as an empty
		// string would make "ne" match every record that lacks the field, which
		// is the opposite of what an operator expects.
		return false
	}

	switch c.Operator {
	case OperatorEquals:
		return actual == c.Value
	case OperatorNotEqual:
		return actual != c.Value
	case OperatorContains:
		return strings.Contains(actual, c.Value)
	case OperatorPrefix:
		return strings.HasPrefix(actual, c.Value)
	}
	return false
}

// targetField resolves a condition field to its value and whether it is present.
func targetField(target *matchTarget, field string) (string, bool) {
	if target == nil {
		return "", false
	}

	switch field {
	case FieldSource:
		return target.Source, strings.TrimSpace(target.Source) != ""
	case FieldType:
		return target.Type, strings.TrimSpace(target.Type) != ""
	}

	if strings.HasPrefix(field, LabelPrefix) {
		key := strings.TrimPrefix(field, LabelPrefix)
		value, ok := target.Labels[key]
		if !ok {
			return "", false
		}
		// A label with an empty value is present but carries no payload, so it
		// satisfies "exists" while comparing equal to the empty string.
		return value, true
	}

	key := strings.TrimPrefix(field, DataPrefix)
	raw := strings.TrimSpace(string(target.Data))
	if raw == "" || raw == "null" {
		return "", false
	}

	var payload map[string]any
	if err := json.Unmarshal(target.Data, &payload); err != nil {
		return "", false
	}
	value, ok := payload[key]
	if !ok || value == nil {
		return "", false
	}
	return renderValue(value), true
}

// renderValue converts a JSON value to the string form used for comparison.
// Numbers keep their literal spelling so "500" matches a numeric 500.
func renderValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return ""
		}
		return string(encoded)
	}
}

// DeriveSignalID returns the stable identifier for a producer signal. It is a
// deterministic function of (source, id), so a retried signal resolves to the
// same record without a lookup.
func DeriveSignalID(source, signalID string) string {
	sum := sha256.Sum256([]byte(source + "\x00" + signalID))
	return "sig_" + hex.EncodeToString(sum[:])[:24]
}

// DeriveSignalEventID returns the identifier of the event a signal produces.
//
// The intake path is part of the derivation on purpose. A risk operation and an
// error log can share the same source and the same producer id, and both must
// remain distinct records; deriving from (source, id) alone would collapse them
// into one row and silently lose one of the two entry points.
func DeriveSignalEventID(source, signalID string) string {
	sum := sha256.Sum256([]byte(source + "\x00signal\x00" + signalID))
	return "evt_" + hex.EncodeToString(sum[:])[:24]
}

// NewRuleID returns a random identifier for a rule created through the API.
func NewRuleID() string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	return "rule_" + hex.EncodeToString(buf)
}
