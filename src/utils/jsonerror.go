package utils

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
)

// DescribeJSONDecodeError turns a json.Unmarshal failure into a message that
// names the offending field in JSON vocabulary.
//
// The decoder's own error already names the field, but it also names the Go type
// it could not fill, such as map[string]string or services.labelRuleRequest.
// Those names are internal: a caller sends JSON and cannot act on a Go type, and
// publishing them would tie the response to the current struct layout. The field
// name and the JSON kind the caller actually sent are both actionable, so they
// are kept and the Go type is dropped.
//
// A body that is not an object and a body whose field has the wrong type are
// different failures, and the message must say which one happened. Reporting a
// single fixed sentence for both sends a caller who sent the wrong field type to
// fix the body shape, which is already correct.
func DescribeJSONDecodeError(err error) string {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		if typeErr.Field == "" {
			return fmt.Sprintf("body must be a JSON object, not a JSON %s", typeErr.Value)
		}
		return fmt.Sprintf("field %q must be a JSON %s, not a JSON %s",
			typeErr.Field, jsonKindOf(typeErr.Type), typeErr.Value)
	}
	return fmt.Sprintf("body is not valid JSON: %s", err.Error())
}

// jsonKindOf names the JSON kind a Go type decodes from.
//
// The mapping is deliberately coarse: it answers what the caller should have
// sent, not how the value is stored. The decoder reports the pointed-to type
// already, so an optional field arrives here as its element type and needs no
// dereference.
func jsonKindOf(target reflect.Type) string {
	switch target.Kind() {
	case reflect.Map, reflect.Struct:
		return "object"
	case reflect.Slice, reflect.Array:
		return "array"
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return "number"
	default:
		return "value"
	}
}
