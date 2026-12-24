package models

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// Intake path values record which entry point accepted a record. They exist so a
// risk operation and an error log produced by the same source stay
// distinguishable after storage.
const (
	IntakePathDirect = "direct"
	IntakePathSignal = "signal"
)

// CloudEvent is the inbound envelope for a directly submitted event. Only the
// four CloudEvents attributes are required; every other attribute is optional
// and additive.
type CloudEvent struct {
	ID          string          `json:"id"`
	Source      string          `json:"source"`
	SpecVersion string          `json:"specversion"`
	Type        string          `json:"type"`
	Subject     string          `json:"subject"`
	Data        json.RawMessage `json:"data"`
}

// Validate reports the first missing required attribute by name, so a producer
// can correct the payload without guessing which field was rejected.
func (e *CloudEvent) Validate() error {
	if strings.TrimSpace(e.ID) == "" {
		return fmt.Errorf("id is required")
	}
	if strings.TrimSpace(e.Source) == "" {
		return fmt.Errorf("source is required")
	}
	if strings.TrimSpace(e.SpecVersion) == "" {
		return fmt.Errorf("specversion is required")
	}
	if strings.TrimSpace(e.Type) == "" {
		return fmt.Errorf("type is required")
	}
	return nil
}

// Event is a stored record. It carries origin fields and no identity field:
// origin answers where the data came from, identity answers who may read it.
//
// Labels are part of the record, not a separate resource: they are written in the
// same transaction as the event row, so a stored event always carries the labels
// its rules produced at creation time.
type Event struct {
	ID           string  `json:"event_id"`
	CloudEventID string  `json:"cloud_event_id"`
	Source       string  `json:"source"`
	Type         string  `json:"type"`
	IntakePath   string  `json:"intake_path"`
	SignalRuleID string  `json:"signal_rule_id"`
	Subject      string  `json:"subject"`
	Data         string  `json:"data"`
	Labels       []Label `json:"labels"`
	CreateAtMs   int64   `json:"create_at_ms"`
	UpdateAtMs   int64   `json:"update_at_ms"`

	// Deliveries holds the delivery rows the intake path decided this event
	// requires. It is excluded from JSON because a delivery is its own resource
	// with its own endpoint; embedding it in the event response would duplicate
	// the record and let the two copies disagree.
	//
	// The field exists so the repository can write the event, its labels, and its
	// delivery intent in one transaction. Writing the rows afterwards would leave
	// a window where a committed event has no delivery row, which is a silently
	// lost action.
	Deliveries []Delivery `json:"-"`
}

// DeriveEventID returns the stable identifier for a producer event. It is a
// deterministic function of (source, id), so a retried submission resolves to the
// same record without a lookup and without a race between concurrent retries.
func DeriveEventID(source, cloudEventID string) string {
	sum := sha256.Sum256([]byte(source + "\x00" + cloudEventID))
	return "evt_" + hex.EncodeToString(sum[:])[:24]
}

// ListFilter holds the supported query dimensions for stored events. An empty
// string or a non-positive timestamp means the dimension is not filtered.
//
// Labels are combined with AND: an event must carry every requested key-value
// pair to match. A caller that wants either of two labels issues two queries,
// because a single query cannot express "or" without a second filter shape.
type ListFilter struct {
	Type       string
	Source     string
	IntakePath string
	Labels     []Label
	StartMs    int64
	EndMs      int64
	Offset     int
	Limit      int
}

// EventFacets holds the distinct filter values present in stored events. It
// exists so a client can offer dropdowns instead of free-text filters without
// reading the database itself.
//
// Each list is bounded and ordered, so the response is stable across calls and
// a deployment with many distinct values cannot turn one request into an
// unbounded read.
type EventFacets struct {
	Sources []string `json:"sources"`
	Types   []string `json:"types"`
	Labels  []Label  `json:"labels"`
}
