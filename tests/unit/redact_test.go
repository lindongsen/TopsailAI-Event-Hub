package unit

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/utils"
)

// decodeRedacted unmarshals a redacted payload so a test can assert on the
// resulting structure instead of on byte order.
func decodeRedacted(t *testing.T, raw []byte) map[string]any {
	t.Helper()

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	return decoded
}

// TestRedactPayloadMasksEveryDefaultField proves the built-in list is complete:
// each name is masked at the top level, so a name added to the list without a
// matching test cannot silently stop working.
func TestRedactPayloadMasksEveryDefaultField(t *testing.T) {
	for _, name := range utils.DefaultRedactFields {
		t.Run(name, func(t *testing.T) {
			raw := []byte(`{"` + name + `":"hunter2","keep":"visible"}`)

			decoded := decodeRedacted(t, utils.RedactPayload(raw, nil))

			assert.Equal(t, utils.RedactionMarker, decoded[name])
			assert.Equal(t, "visible", decoded["keep"])
		})
	}
}

// TestRedactPayloadIsCaseInsensitive proves a producer that spells the field
// differently still gets masked, because a case-sensitive match would leak the
// value for "Password" while masking "password".
func TestRedactPayloadIsCaseInsensitive(t *testing.T) {
	raw := []byte(`{"Password":"hunter2","TOKEN":"abc","Api_Key":"k"}`)

	decoded := decodeRedacted(t, utils.RedactPayload(raw, nil))

	assert.Equal(t, utils.RedactionMarker, decoded["Password"])
	assert.Equal(t, utils.RedactionMarker, decoded["TOKEN"])
	assert.Equal(t, utils.RedactionMarker, decoded["Api_Key"])
}

// TestRedactPayloadMasksNestedObject proves a sensitive field one level down is
// masked, because payloads commonly nest credentials under a context object.
func TestRedactPayloadMasksNestedObject(t *testing.T) {
	raw := []byte(`{"context":{"user":{"password":"hunter2","name":"alice"}}}`)

	decoded := decodeRedacted(t, utils.RedactPayload(raw, nil))

	context := decoded["context"].(map[string]any)
	user := context["user"].(map[string]any)
	assert.Equal(t, utils.RedactionMarker, user["password"])
	assert.Equal(t, "alice", user["name"])
}

// TestRedactPayloadMasksArrayElements proves an array is traversed, because a
// traversal that only walks objects would leak {"items":[{"password":"x"}]}.
func TestRedactPayloadMasksArrayElements(t *testing.T) {
	raw := []byte(`{"items":[{"password":"hunter2"},{"token":"abc"}]}`)

	decoded := decodeRedacted(t, utils.RedactPayload(raw, nil))

	items := decoded["items"].([]any)
	require.Len(t, items, 2)
	first := items[0].(map[string]any)
	second := items[1].(map[string]any)
	assert.Equal(t, utils.RedactionMarker, first["password"])
	assert.Equal(t, utils.RedactionMarker, second["token"])
}

// TestRedactPayloadMasksDeeplyNestedArrayOfObjects proves the traversal keeps
// descending through alternating arrays and objects, because a fixed-depth walk
// leaves the deepest secret in place.
func TestRedactPayloadMasksDeeplyNestedArrayOfObjects(t *testing.T) {
	raw := []byte(`{"a":[{"b":[{"c":{"secret":"hunter2"}}]}]}`)

	decoded := decodeRedacted(t, utils.RedactPayload(raw, nil))

	a := decoded["a"].([]any)
	b := a[0].(map[string]any)["b"].([]any)
	c := b[0].(map[string]any)["c"].(map[string]any)
	assert.Equal(t, utils.RedactionMarker, c["secret"])
}

// TestRedactPayloadMasksNonStringValues proves a numeric or boolean secret is
// masked too, because a PIN or a numeric token is as sensitive as a string.
func TestRedactPayloadMasksNonStringValues(t *testing.T) {
	raw := []byte(`{"password":123456,"token":true}`)

	decoded := decodeRedacted(t, utils.RedactPayload(raw, nil))

	assert.Equal(t, utils.RedactionMarker, decoded["password"])
	assert.Equal(t, utils.RedactionMarker, decoded["token"])
}

// TestRedactPayloadLeavesNonSensitiveFields proves ordinary fields survive, so
// redaction does not destroy the payload it is supposed to present.
func TestRedactPayloadLeavesNonSensitiveFields(t *testing.T) {
	raw := []byte(`{"source":"ci","type":"deploy","count":3,"ok":true,"tags":["a","b"]}`)

	decoded := decodeRedacted(t, utils.RedactPayload(raw, nil))

	assert.Equal(t, "ci", decoded["source"])
	assert.Equal(t, "deploy", decoded["type"])
	assert.Equal(t, float64(3), decoded["count"])
	assert.Equal(t, true, decoded["ok"])
	assert.Equal(t, []any{"a", "b"}, decoded["tags"])
}

// TestRedactPayloadExtendsWithoutReplacingDefaults proves a configured name is
// added while every built-in name still applies, because a deployment must not
// be able to weaken the baseline by supplying its own list.
func TestRedactPayloadExtendsWithoutReplacingDefaults(t *testing.T) {
	raw := []byte(`{"password":"hunter2","pin":"9999","keep":"visible"}`)

	decoded := decodeRedacted(t, utils.RedactPayload(raw, []string{"pin"}))

	assert.Equal(t, utils.RedactionMarker, decoded["pin"])
	assert.Equal(t, utils.RedactionMarker, decoded["password"])
	assert.Equal(t, "visible", decoded["keep"])
}

// TestRedactPayloadIgnoresBlankExtensionNames proves a trailing comma in the
// configured list does not inject an empty field name, because an empty name
// would match a key that happens to be the empty string.
func TestRedactPayloadIgnoresBlankExtensionNames(t *testing.T) {
	raw := []byte(`{"":"empty-key","keep":"visible"}`)

	decoded := decodeRedacted(t, utils.RedactPayload(raw, []string{"", "  "}))

	assert.Equal(t, "empty-key", decoded[""])
	assert.Equal(t, "visible", decoded["keep"])
}

// TestRedactPayloadReturnsMalformedJSONUnchanged proves an unparseable payload
// is passed through, because refusing to answer is worse than answering without
// masking, and the warning log makes the gap visible.
func TestRedactPayloadReturnsMalformedJSONUnchanged(t *testing.T) {
	raw := []byte(`{"password":"hunter2"`)

	assert.Equal(t, raw, utils.RedactPayload(raw, nil))
}

// TestRedactPayloadReturnsEmptyPayloadUnchanged proves an absent payload stays
// absent, because an empty body must not become the four bytes of "null".
func TestRedactPayloadReturnsEmptyPayloadUnchanged(t *testing.T) {
	assert.Empty(t, utils.RedactPayload(nil, nil))
	assert.Empty(t, utils.RedactPayload([]byte{}, nil))
}

// TestRedactPayloadDoesNotMutateInput proves the caller's bytes are untouched,
// because the same buffer may still be needed for the stored value.
func TestRedactPayloadDoesNotMutateInput(t *testing.T) {
	raw := []byte(`{"password":"hunter2"}`)
	original := string(raw)

	utils.RedactPayload(raw, nil)

	assert.Equal(t, original, string(raw))
}

// TestRedactPayloadKeepsJSONShape proves the redacted output is still valid
// JSON with the same keys, because a client parses the response and a broken
// document would turn a masked answer into a failure.
func TestRedactPayloadKeepsJSONShape(t *testing.T) {
	raw := []byte(`{"password":"hunter2","nested":{"token":"abc"},"list":[1,2]}`)

	redacted := utils.RedactPayload(raw, nil)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(redacted, &decoded))
	assert.Len(t, decoded, 3)
	assert.Contains(t, decoded, "password")
	assert.Contains(t, decoded, "nested")
	assert.Contains(t, decoded, "list")
}

// TestRedactPayloadPreservesNumericPrecision proves a number the caller never
// asked to change keeps its exact digits, because decoding into float64 silently
// rewrites a 20-digit identifier and turns 1.50 into 1.5.
func TestRedactPayloadPreservesNumericPrecision(t *testing.T) {
	raw := []byte(`{"order_id":12345678901234567890,"ratio":1.50,"password":"hunter2"}`)

	redacted := string(utils.RedactPayload(raw, nil))

	assert.Contains(t, redacted, "12345678901234567890")
	assert.Contains(t, redacted, "1.50")
	assert.NotContains(t, redacted, "hunter2")
}
