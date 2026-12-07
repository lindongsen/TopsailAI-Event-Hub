package unit

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/utils"
)

// decodeProbe is a local struct so the test does not depend on a service's
// private request type. It mirrors the shapes the services decode: a map field,
// a slice field, a scalar field, and an optional pointer field.
type decodeProbe struct {
	Name       string            `json:"name"`
	Enabled    *bool             `json:"enabled"`
	Priority   int               `json:"priority"`
	Conditions []decodeCondition `json:"conditions"`
	Labels     map[string]string `json:"labels"`
}

type decodeCondition struct {
	Field    string `json:"field"`
	Operator string `json:"operator"`
	Value    string `json:"value"`
}

// describe runs the decoder and returns the message the helper produces.
func describe(t *testing.T, body string) string {
	t.Helper()

	var probe decodeProbe
	err := json.Unmarshal([]byte(body), &probe)
	require.Error(t, err, "the body must fail to decode")
	return utils.DescribeJSONDecodeError(err)
}

// TestDescribeJSONDecodeErrorNamesTheField proves a wrong field type is reported
// as a field problem, not as a body-shape problem.
//
// This is the defect the helper exists to prevent: a caller who sent a
// well-formed object with one wrong field type was told the body was not an
// object, so the caller kept rewriting a body that was already correct.
func TestDescribeJSONDecodeErrorNamesTheField(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		field string
		want  string
	}{
		{
			name:  "map field sent as string",
			body:  `{"name":"p","labels":"risk=high","conditions":[]}`,
			field: "labels",
			want:  "object",
		},
		{
			name:  "map field sent as array",
			body:  `{"name":"p","labels":["risk=high"],"conditions":[]}`,
			field: "labels",
			want:  "object",
		},
		{
			name:  "slice field sent as string",
			body:  `{"name":"p","conditions":"nope"}`,
			field: "conditions",
			want:  "array",
		},
		{
			name:  "number field sent as string",
			body:  `{"name":"p","priority":"high","conditions":[]}`,
			field: "priority",
			want:  "number",
		},
		{
			name:  "boolean field sent as string",
			body:  `{"name":"p","enabled":"yes","conditions":[]}`,
			field: "enabled",
			want:  "boolean",
		},
		{
			name:  "nested field sent as number",
			body:  `{"name":"p","conditions":[{"field":1}]}`,
			field: "conditions.field",
			want:  "string",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			message := describe(t, testCase.body)

			assert.Contains(t, message, testCase.field,
				"the message must name the offending field")
			assert.Contains(t, message, testCase.want,
				"the message must name the JSON kind the field expects")
			assert.NotContains(t, message, "body must be a JSON object",
				"a field type error must not be reported as a body-shape error")
		})
	}
}

// TestDescribeJSONDecodeErrorReportsTheSentKind proves the message names what the
// caller actually sent, so the caller can see the mismatch without guessing.
func TestDescribeJSONDecodeErrorReportsTheSentKind(t *testing.T) {
	message := describe(t, `{"name":"p","labels":"risk=high","conditions":[]}`)

	assert.Contains(t, message, "not a JSON string", "the sent kind must be named")
	assert.Contains(t, message, "must be a JSON object", "the expected kind must be named")
}

// TestDescribeJSONDecodeErrorKeepsBodyShapeMessage proves a body that is not an
// object still reports a body-shape problem, because that failure is real.
func TestDescribeJSONDecodeErrorKeepsBodyShapeMessage(t *testing.T) {
	cases := []struct {
		name string
		body string
		kind string
	}{
		{name: "array body", body: `[]`, kind: "array"},
		{name: "string body", body: `"text"`, kind: "string"},
		{name: "number body", body: `42`, kind: "number"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			message := describe(t, testCase.body)

			assert.Contains(t, message, "body must be a JSON object",
				"a non-object body must be reported as a body-shape problem")
			assert.Contains(t, message, testCase.kind,
				"the message must name the kind that was sent")
			assert.NotContains(t, message, "field",
				"a body-shape error must not claim a field is at fault")
		})
	}
}

// TestDescribeJSONDecodeErrorReportsSyntaxError proves a body that is not JSON at
// all is reported as a syntax problem, not as a field or shape problem.
func TestDescribeJSONDecodeErrorReportsSyntaxError(t *testing.T) {
	message := describe(t, `not json`)

	assert.Contains(t, message, "not valid JSON")
	assert.NotContains(t, message, "body must be a JSON object")
	assert.NotContains(t, message, "field")
}

// TestDescribeJSONDecodeErrorHidesGoTypeNames proves the message never publishes
// an internal Go type name.
//
// The decoder's own error names the Go type it could not fill, such as
// map[string]string or unit.decodeProbe. A caller sends JSON and cannot act on a
// Go type, so publishing one would leak the internal struct layout into the
// public response.
func TestDescribeJSONDecodeErrorHidesGoTypeNames(t *testing.T) {
	bodies := []string{
		`[]`,
		`not json`,
		`{"name":"p","labels":"risk=high","conditions":[]}`,
		`{"name":"p","conditions":"nope"}`,
		`{"name":"p","priority":"high","conditions":[]}`,
		`{"name":"p","conditions":[{"field":1}]}`,
	}

	for _, body := range bodies {
		message := describe(t, body)

		assert.NotContains(t, message, "map[string]string", body)
		assert.NotContains(t, message, "decodeProbe", body)
		assert.NotContains(t, message, "decodeCondition", body)
		assert.NotContains(t, message, "Go struct field", body)
		assert.NotContains(t, message, "Go value of type", body)
	}
}

// unsupportedKindProbe holds a field whose Go kind has no JSON counterpart, so
// the kind mapping falls through to its fallback.
type unsupportedKindProbe struct {
	Channel chan int `json:"channel"`
}

// TestDescribeJSONDecodeErrorFallsBackForAnUnmappedKind proves the kind mapping
// still produces a message when the target type has no JSON counterpart.
//
// No request struct in this service has such a field, so the branch is
// defensive. It is exercised because a fallback that panics or returns an empty
// string would turn a decode failure into a server error instead of a 400.
func TestDescribeJSONDecodeErrorFallsBackForAnUnmappedKind(t *testing.T) {
	var probe unsupportedKindProbe
	err := json.Unmarshal([]byte(`{"channel":1}`), &probe)
	require.Error(t, err, "the body must fail to decode")

	message := utils.DescribeJSONDecodeError(err)

	assert.Contains(t, message, "channel", "the message must name the offending field")
	assert.Contains(t, message, "not a JSON number", "the sent kind must be named")
	assert.NotEmpty(t, message, "the fallback must not return an empty message")
}
