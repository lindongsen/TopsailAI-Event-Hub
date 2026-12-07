package utils

import (
	"bytes"
	"encoding/json"
	"strings"
)

// RedactionMarker replaces a sensitive value. A fixed marker is visibly a mask;
// an empty string would be indistinguishable from a genuinely empty field.
const RedactionMarker = "***"

// DefaultRedactFields is the built-in list of sensitive payload field names.
//
// The list is matched case-insensitively at any depth inside a payload. It is
// extended by configuration and never replaced, so a deployment cannot silently
// remove a baseline name and weaken the guarantee.
var DefaultRedactFields = []string{
	"password",
	"passwd",
	"secret",
	"client_secret",
	"token",
	"access_token",
	"refresh_token",
	"api_key",
	"apikey",
	"authorization",
	"cookie",
	"set-cookie",
	"private_key",
	"credential",
	"credentials",
	"session_key",
}

// RedactPayload masks sensitive fields inside a JSON payload and returns the
// rewritten bytes.
//
// The stored record keeps the original value; this function is a read-path
// presentation step and must never be applied before a write. An audit trail
// that has been rewritten is not an audit trail.
//
// A payload that cannot be parsed is returned unchanged and the failure is
// logged. Redaction must not turn a readable response into an error: refusing to
// answer is worse than answering without masking, and the log makes the gap
// visible instead of hiding it.
func RedactPayload(raw []byte, extra []string) []byte {
	if len(raw) == 0 {
		return raw
	}

	// Numbers are decoded as json.Number rather than float64. A float64 round
	// trip silently rewrites values the caller never asked to change: a 20-digit
	// identifier loses its low digits and 1.50 becomes 1.5. Redaction must mask
	// the sensitive fields and leave every other byte of meaning intact.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()

	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		Warn("payload redaction skipped, payload is not valid JSON", map[string]any{
			"error": err.Error(),
		})
		return raw
	}

	names := redactFieldSet(extra)
	redacted := redactValue(decoded, names)

	encoded, err := json.Marshal(redacted)
	if err != nil {
		Warn("payload redaction skipped, payload could not be re-encoded", map[string]any{
			"error": err.Error(),
		})
		return raw
	}
	return encoded
}

// redactFieldSet builds the lookup set from the built-in names plus the
// configured additions.
//
// The additions are merged rather than substituted: an operator can add a field
// name but cannot remove a default one.
func redactFieldSet(extra []string) map[string]struct{} {
	names := make(map[string]struct{}, len(DefaultRedactFields)+len(extra))
	for _, name := range DefaultRedactFields {
		names[strings.ToLower(name)] = struct{}{}
	}
	for _, name := range extra {
		trimmed := strings.ToLower(strings.TrimSpace(name))
		if trimmed == "" {
			continue
		}
		names[trimmed] = struct{}{}
	}
	return names
}

// redactValue walks a decoded JSON value and masks every matched field.
//
// Arrays are traversed because a sensitive key inside an array element is as
// sensitive as one at the top level; a traversal that only walks objects would
// leak {"items":[{"password":"x"}]}.
func redactValue(value any, names map[string]struct{}) any {
	switch typed := value.(type) {
	case map[string]any:
		for key, nested := range typed {
			if _, sensitive := names[strings.ToLower(key)]; sensitive {
				typed[key] = RedactionMarker
				continue
			}
			typed[key] = redactValue(nested, names)
		}
		return typed
	case []any:
		for index, nested := range typed {
			typed[index] = redactValue(nested, names)
		}
		return typed
	default:
		return value
	}
}
