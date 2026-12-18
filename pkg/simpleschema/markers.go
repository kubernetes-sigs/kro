// Copyright 2025 The Kubernetes Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package simpleschema

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	utiljson "k8s.io/apimachinery/pkg/util/json"
)

// ErrUnknownMarker is returned when an unrecognized marker is encountered.
var ErrUnknownMarker = errors.New("unknown marker")

// This package is used find extra markers in the NeoCRD schema that maps to
// something in OpenAPI schema. For example, the `required` marker in the NeoCRD
// schema maps to the `required` field in the OpenAPI schema, and the `description`
// marker in the NeoCRD schema maps to the `description` field in the OpenAPI schema.
//
// NeoCRDs typically expect the markers to be in the format `marker=value`. For
// example, `required=true` or `description="The name of the resource"`. The `Marker`
// struct is used to represent these markers.
//
// Example:
//
// variables:
//
//	spec:
//	  name: string | required=true description="The name of the resource"
//	  count: int | default=10 description="Some random number"

// MarkerType represents the type of marker that is found in the NeoCRD schema.
type MarkerType string

// OpenAPI schema type constants.
const (
	schemaTypeString  = "string"
	schemaTypeInteger = "integer"
	schemaTypeNumber  = "number"
	schemaTypeBoolean = "boolean"
	schemaTypeArray   = "array"
)

const (
	// MarkerTypeRequired represents the `required` marker.
	MarkerTypeRequired MarkerType = "required"
	// MarkerTypeDefault represents the `default` marker.
	MarkerTypeDefault MarkerType = "default"
	// MarkerTypeDescription represents the `description` marker.
	MarkerTypeDescription MarkerType = "description"
	// MarkerTypeMinimum represents the `minimum` marker.
	MarkerTypeMinimum MarkerType = "minimum"
	// MarkerTypeMaximum represents the `maximum` marker.
	MarkerTypeMaximum MarkerType = "maximum"
	// MarkerTypeValidation represents the `validation` marker.
	MarkerTypeValidation MarkerType = "validation"
	// MarkerTypeEnum represents the `enum` marker.
	MarkerTypeEnum MarkerType = "enum"
	// MarkerTypeImmutable represents the `immutable` marker.
	MarkerTypeImmutable MarkerType = "immutable"
	// MarkerTypePattern represents the `pattern` marker.
	MarkerTypePattern MarkerType = "pattern"
	// MarkerTypeUniqueItems represents the `uniqueItems` marker.
	MarkerTypeUniqueItems MarkerType = "uniqueItems"
	// MarkerTypeMinLength represents the `minLength` marker.
	MarkerTypeMinLength MarkerType = "minLength"
	// MarkerTypeMaxLength represents the `maxLength` marker.
	MarkerTypeMaxLength MarkerType = "maxLength"
	// MarkerTypeMinItems represents the `minItems` marker.
	MarkerTypeMinItems MarkerType = "minItems"
	// MarkerTypeMaxItems represents the `maxItems` marker.
	MarkerTypeMaxItems MarkerType = "maxItems"
	// MarkerTypeListType represents the `listType` marker.
	MarkerTypeListType MarkerType = "listType"
	// MarkerTypeListMapKey represents the `listMapKey` marker.
	MarkerTypeListMapKey MarkerType = "listMapKey"
	// MarkerTypeSelectable represents the `selectable` marker. It does not
	// change the OpenAPI schema; callers record the field's JSONPath on the
	// generated CRD as a selectable field.
	MarkerTypeSelectable MarkerType = "selectable"
)

func markerTypeFromString(s string) (MarkerType, error) {
	switch MarkerType(s) {
	case MarkerTypeRequired, MarkerTypeDefault, MarkerTypeDescription,
		MarkerTypeMinimum, MarkerTypeMaximum, MarkerTypeValidation, MarkerTypeEnum, MarkerTypeImmutable,
		MarkerTypePattern, MarkerTypeUniqueItems, MarkerTypeMinLength, MarkerTypeMaxLength, MarkerTypeMinItems,
		MarkerTypeMaxItems, MarkerTypeListType, MarkerTypeListMapKey, MarkerTypeSelectable:
		return MarkerType(s), nil
	default:
		return "", fmt.Errorf("%w: %s", ErrUnknownMarker, s)
	}
}

// Marker represents a marker found in the NeoCRD schema.
type Marker struct {
	MarkerType MarkerType
	Key        string
	Value      string
}

// ParseMarkers parses a string of markers and returns a slice of Marker structs.
// The marker string should be in the format `marker=value`.
//
//nolint:gocyclo // a single pass over quotes, escapes and brackets is easier to follow in one switch
func ParseMarkers(markers string) ([]*Marker, error) {
	var result []*Marker
	var currentMarker *Marker
	var inQuotes bool
	var bracketCount int
	var buffer strings.Builder
	var escaped bool

	for _, char := range markers {
		switch {
		case char == '=' && currentMarker == nil && !inQuotes && bracketCount == 0:
			key := strings.TrimSpace(buffer.String())
			if key == "" {
				return nil, fmt.Errorf("empty marker key")
			}
			markerType, err := markerTypeFromString(key)
			if err != nil {
				return nil, fmt.Errorf("invalid marker key %q: %w", key, err)
			}
			currentMarker = &Marker{MarkerType: markerType, Key: key}
			buffer.Reset()
		case char == '"' && !escaped:
			inQuotes = !inQuotes
			buffer.WriteRune(char)
		case char == '\\' && inQuotes && !escaped:
			escaped = true
			buffer.WriteRune(char)
		case (char == '{' || char == '[') && !inQuotes:
			bracketCount++
			buffer.WriteRune(char)
		case (char == '}' || char == ']') && !inQuotes:
			bracketCount--
			buffer.WriteRune(char)
			if bracketCount < 0 {
				return nil, fmt.Errorf("unmatched closing bracket/brace")
			}
		case unicode.IsSpace(char) && !inQuotes && bracketCount == 0:
			if currentMarker != nil {
				value, err := processValue(currentMarker.MarkerType, buffer.String())
				if err != nil {
					return nil, err
				}
				currentMarker.Value = value
				result = append(result, currentMarker)
				currentMarker = nil
				buffer.Reset()
			}
		default:
			if escaped && inQuotes {
				escaped = false
			}
			buffer.WriteRune(char)
		}
	}

	if currentMarker != nil {
		value, err := processValue(currentMarker.MarkerType, buffer.String())
		if err != nil {
			return nil, err
		}
		currentMarker.Value = value
		result = append(result, currentMarker)
	} else {
		// If we end with a nil currentMarker, that's an error because it means we had a marker key without a value(i.e. no "=")
		return nil, fmt.Errorf("marker key '%s' without a value", buffer.String())
	}

	if inQuotes {
		return nil, fmt.Errorf("unclosed quote")
	}
	if bracketCount > 0 {
		return nil, fmt.Errorf("unclosed bracket/brace")
	}

	return result, nil
}

func processValue(markerType MarkerType, value string) (string, error) {
	if len(value) >= 2 && strings.HasPrefix(value, "\"") && strings.HasSuffix(value, "\"") {
		// A quoted default becomes a JSON string in the CRD, so it has to be a
		// valid one. Unescaping it like the other markers instead would keep
		// "\n" as two characters in "\d\n" but turn it into a newline in "a\nb".
		if markerType == MarkerTypeDefault {
			var decoded string
			if err := json.Unmarshal([]byte(value), &decoded); err != nil {
				return "", fmt.Errorf("default value %s is not a valid JSON string: %w", value, err)
			}
			return decoded, nil
		}

		// remove surrounding quotes and unescape the string
		unquoted := value[1 : len(value)-1]
		return unescapeString(unquoted), nil
	}
	return strings.TrimSpace(value), nil
}

// unescapeString unescapes a string that is surrounded by quotes.
// For example `\"foo\"` becomes `foo`
func unescapeString(s string) string {
	// i heard a few of people say strings.Builder isn't the best choice for this
	// but i don't know what is a better choice :shrung:
	var result strings.Builder
	escaped := false
	for _, char := range s {
		// If the character is escaped, write it to the buffer and reset the escaped
		// flag. If the character is a backslash, set the escaped flag to true. Otherwise,
		// write the character to the buffer.
		if escaped {
			if char != '"' && char != '\\' {
				result.WriteRune('\\')
			}
			result.WriteRune(char)
			escaped = false
		} else if char == '\\' {
			escaped = true
		} else {
			// If the character is not escaped, write it to the buffer
			result.WriteRune(char)
		}
	}
	return result.String()
}

// applyMarkers applies markers to a schema.
func applyMarkers(schema *extv1.JSONSchemaProps, markers []*Marker, key string, parentSchema *extv1.JSONSchemaProps) error {
	for _, marker := range markers {
		if err := applyMarker(schema, marker, key, parentSchema); err != nil {
			return err
		}
	}

	if err := fieldLevelValidation(schema); err != nil {
		return err
	}

	return nil
}

// apply validations that need to check the interaction between markers.
func fieldLevelValidation(schema *extv1.JSONSchemaProps) error {
	if len(schema.XListMapKeys) > 0 {
		if schema.XListType == nil {
			return fmt.Errorf("listMapKey set while listType is unset, listType must be set to map")
		}
		if *schema.XListType != "map" {
			return fmt.Errorf(
				"listMapKey set while listType is set to %s, listType must be set to map", *schema.XListType)
		}
	}

	return nil
}

// applyMarker applies a single marker to a schema.
//
//nolint:gocyclo // switch over marker types is inherently complex but straightforward
func applyMarker(schema *extv1.JSONSchemaProps, marker *Marker, key string, parentSchema *extv1.JSONSchemaProps) error {
	switch marker.MarkerType {
	case MarkerTypeRequired:
		return applyRequiredMarker(marker, key, parentSchema)
	case MarkerTypeDefault:
		return applyDefaultMarker(schema, marker)
	case MarkerTypeDescription:
		schema.Description = marker.Value
	case MarkerTypeMinimum:
		return applyMinimumMarker(schema, marker)
	case MarkerTypeMaximum:
		return applyMaximumMarker(schema, marker)
	case MarkerTypeValidation:
		return applyValidationMarker(schema, marker)
	case MarkerTypeImmutable:
		return applyImmutableMarker(schema, marker)
	case MarkerTypeEnum:
		return applyEnumMarker(schema, marker)
	case MarkerTypeMinLength:
		return applyMinLengthMarker(schema, marker)
	case MarkerTypeMaxLength:
		return applyMaxLengthMarker(schema, marker)
	case MarkerTypePattern:
		return applyPatternMarker(schema, marker)
	case MarkerTypeUniqueItems:
		return applyUniqueItemsMarker(schema, marker)
	case MarkerTypeMinItems:
		return applyMinItemsMarker(schema, marker)
	case MarkerTypeMaxItems:
		return applyMaxItemsMarker(schema, marker)
	case MarkerTypeListType:
		return applyListTypeMarker(schema, marker)
	case MarkerTypeListMapKey:
		return applyListMapKeyMarker(schema, marker)
	case MarkerTypeSelectable:
		return applySelectableMarker(schema, marker)
	default:
		return fmt.Errorf("%w: %s", ErrUnknownMarker, marker.MarkerType)
	}
	return nil
}

func applyListTypeMarker(schema *extv1.JSONSchemaProps, marker *Marker) error {
	if schema.Type != schemaTypeArray {
		return fmt.Errorf("listType marker only applies to array types")
	}
	if marker.Value != "atomic" && marker.Value != "set" && marker.Value != "map" {
		return fmt.Errorf(
			"unsupported value for listType %s, needs to be one of atomic, set, or map", marker.Value)
	}

	// Setting unique=true sets XListType to "set", don't overwrite another listType.
	if schema.XListType != nil && *schema.XListType != marker.Value {
		return fmt.Errorf("listType attempting to overwrite set type of %s, "+
			"this can happen if you set contradictory markers like unique=true | listType=map", *schema.XListType)
	}
	schema.XListType = &marker.Value

	return nil
}

func applyListMapKeyMarker(schema *extv1.JSONSchemaProps, marker *Marker) error {
	if schema.Type != schemaTypeArray {
		return fmt.Errorf("listMapKey marker only applies to array types")
	}

	if slices.Contains(schema.XListMapKeys, marker.Value) {
		return fmt.Errorf("duplicate listMapKey marker, value %s", marker.Value)
	}
	schema.XListMapKeys = append(schema.XListMapKeys, marker.Value)

	// Intentionally leaving some validations to Kubernetes for simplicity
	// 1. that the fields specified exist and are not nested
	// 2. that the fields are set either to required or have a default value
	return nil
}

func applyRequiredMarker(marker *Marker, key string, parentSchema *extv1.JSONSchemaProps) error {
	isRequired, err := strconv.ParseBool(marker.Value)
	if err != nil {
		return fmt.Errorf("failed to parse required marker value: %w", err)
	}
	if isRequired {
		parentSchema.Required = append(parentSchema.Required, key)
	}
	return nil
}

func applyDefaultMarker(schema *extv1.JSONSchemaProps, marker *Marker) error {
	var defaultValue []byte
	switch schema.Type {
	case schemaTypeString:
		encoded, err := json.Marshal(marker.Value)
		if err != nil {
			return fmt.Errorf("failed to encode default value: %w", err)
		}
		defaultValue = encoded
	case schemaTypeInteger:
		val, err := strconv.ParseInt(marker.Value, 10, 64)
		if err != nil {
			return fmt.Errorf("default value must be a valid integer, got: %s", marker.Value)
		}
		defaultValue = strconv.AppendInt(nil, val, 10)
	case schemaTypeNumber:
		val, err := strconv.ParseFloat(marker.Value, 64)
		if err != nil || math.IsInf(val, 0) || math.IsNaN(val) {
			return fmt.Errorf("default value must be a valid number, got: %s", marker.Value)
		}
		defaultValue = []byte(marker.Value)
		// ParseFloat accepts spellings that JSON does not, such as .5. Valid JSON
		// is kept as it is, so whole numbers above 2^53 don't lose precision.
		if !json.Valid(defaultValue) {
			if defaultValue, err = json.Marshal(val); err != nil {
				return fmt.Errorf("failed to encode default value: %w", err)
			}
		}
	case schemaTypeBoolean:
		val, err := strconv.ParseBool(marker.Value)
		if err != nil {
			return fmt.Errorf("default value must be a valid boolean, got: %s", marker.Value)
		}
		defaultValue = strconv.AppendBool(nil, val)
	default:
		defaultValue = []byte(marker.Value)
	}
	if schema.Type != schemaTypeString {
		defaultValue = canonicalJSON(defaultValue)
	}
	schema.Default = &extv1.JSON{Raw: defaultValue}
	return nil
}

// canonicalJSON re-encodes raw the way the API server stores a CRD default
// (1.0 becomes 1). Input that is not valid JSON is returned unchanged.
func canonicalJSON(raw []byte) []byte {
	var v any
	if err := utiljson.Unmarshal(raw, &v); err != nil {
		return raw
	}
	out, err := utiljson.Marshal(v)
	if err != nil {
		return raw
	}
	return out
}

// applyFloat64Marker parses marker.Value as a float64 and passes it to assign.
// errLabel is used to build the parse-error message, matching each call site's
// original wording (e.g. "minimum" -> "failed to parse minimum enum value: %w").
func applyFloat64Marker(marker *Marker, errLabel string, assign func(*float64)) error {
	val, err := strconv.ParseFloat(marker.Value, 64)
	if err != nil {
		return fmt.Errorf("failed to parse %s enum value: %w", errLabel, err)
	}
	assign(&val)
	return nil
}

// applyNumericBoundMarker sets minimum or maximum. The API server only checks
// those keywords on integer and number fields and ignores them elsewhere, so
// any other type is rejected instead of producing a bound that does nothing.
func applyNumericBoundMarker(schema *extv1.JSONSchemaProps, marker *Marker, markerName string, assign func(*float64)) error {
	if schema.Type != schemaTypeInteger && schema.Type != schemaTypeNumber {
		return fmt.Errorf("%s marker is only valid for integer and number types, got type: %s", markerName, schema.Type)
	}
	return applyFloat64Marker(marker, markerName, assign)
}

func applyMinimumMarker(schema *extv1.JSONSchemaProps, marker *Marker) error {
	return applyNumericBoundMarker(schema, marker, "minimum", func(v *float64) { schema.Minimum = v })
}

func applyMaximumMarker(schema *extv1.JSONSchemaProps, marker *Marker) error {
	return applyNumericBoundMarker(schema, marker, "maximum", func(v *float64) { schema.Maximum = v })
}

func applyValidationMarker(schema *extv1.JSONSchemaProps, marker *Marker) error {
	if strings.TrimSpace(marker.Value) == "" {
		return fmt.Errorf("validation failed")
	}
	schema.XValidations = append(schema.XValidations, extv1.ValidationRule{
		Rule: marker.Value,
	})
	return nil
}

func applyImmutableMarker(schema *extv1.JSONSchemaProps, marker *Marker) error {
	isImmutable, err := strconv.ParseBool(marker.Value)
	if err != nil {
		return fmt.Errorf("failed to parse immutable marker value: %w", err)
	}
	if isImmutable {
		schema.XValidations = append(schema.XValidations, extv1.ValidationRule{
			Rule:    "self == oldSelf",
			Message: "field is immutable",
		})
	}
	return nil
}

func applyEnumMarker(schema *extv1.JSONSchemaProps, marker *Marker) error {
	enumValues := strings.Split(marker.Value, ",")
	enumJSONValues := make([]extv1.JSON, 0, len(enumValues))
	for _, val := range enumValues {
		val = strings.TrimSpace(val)
		if val == "" {
			return fmt.Errorf("empty enum values are not allowed")
		}
		var rawValue []byte
		switch schema.Type {
		case schemaTypeString:
			rawValue = []byte(fmt.Sprintf("%q", val))
		case schemaTypeInteger:
			parsed, err := strconv.ParseInt(val, 10, 64)
			if err != nil {
				return fmt.Errorf("failed to parse integer enum value: %w", err)
			}
			rawValue = strconv.AppendInt(nil, parsed, 10)
		default:
			return fmt.Errorf("enum values only supported for string and integer types, got type: %s", schema.Type)
		}
		enumJSONValues = append(enumJSONValues, extv1.JSON{Raw: rawValue})
	}
	if len(enumJSONValues) > 0 {
		schema.Enum = enumJSONValues
	}
	return nil
}

// applyInt64Marker validates schema.Type == requiredType, parses marker.Value as
// an int64, and passes it to assign. markerName is used to build both the
// type-mismatch and parse-error messages, matching each call site's original wording.
func applyInt64Marker(schema *extv1.JSONSchemaProps, marker *Marker, markerName, requiredType string, assign func(*int64)) error {
	if schema.Type != requiredType {
		return fmt.Errorf("%s marker is only valid for %s types, got type: %s", markerName, requiredType, schema.Type)
	}
	val, err := strconv.ParseInt(marker.Value, 10, 64)
	if err != nil {
		return fmt.Errorf("failed to parse %s value: %w", markerName, err)
	}
	assign(&val)
	return nil
}

func applyMinLengthMarker(schema *extv1.JSONSchemaProps, marker *Marker) error {
	return applyInt64Marker(schema, marker, "minLength", schemaTypeString, func(v *int64) { schema.MinLength = v })
}

func applyMaxLengthMarker(schema *extv1.JSONSchemaProps, marker *Marker) error {
	return applyInt64Marker(schema, marker, "maxLength", schemaTypeString, func(v *int64) { schema.MaxLength = v })
}

func applyPatternMarker(schema *extv1.JSONSchemaProps, marker *Marker) error {
	if marker.Value == "" {
		return fmt.Errorf("pattern marker value cannot be empty")
	}
	if schema.Type != schemaTypeString {
		return fmt.Errorf("pattern marker is only valid for string types, got type: %s", schema.Type)
	}
	if _, err := regexp.Compile(marker.Value); err != nil {
		return fmt.Errorf("invalid pattern regex: %w", err)
	}
	schema.Pattern = marker.Value
	return nil
}

func applyUniqueItemsMarker(schema *extv1.JSONSchemaProps, marker *Marker) error {
	isUnique, err := strconv.ParseBool(marker.Value)
	if err != nil {
		return fmt.Errorf("failed to parse uniqueItems marker value: %w", err)
	}
	if schema.Type != schemaTypeArray {
		return fmt.Errorf("uniqueItems marker is only valid for array types, got type: %s", schema.Type)
	}
	if isUnique {
		if schema.XListType != nil && *schema.XListType != "set" {
			return fmt.Errorf("cannot set unique when listType is set to %s", *schema.XListType)
		}
		// Always set x-kubernetes-list-type to "set" when uniqueItems is true
		// https://kubernetes.io/docs/tasks/extend-kubernetes/custom-resources/custom-resource-definitions
		schema.XListType = new("set")
	}
	return nil
}

func applyMinItemsMarker(schema *extv1.JSONSchemaProps, marker *Marker) error {
	return applyInt64Marker(schema, marker, "minItems", schemaTypeArray, func(v *int64) { schema.MinItems = v })
}

func applySelectableMarker(schema *extv1.JSONSchemaProps, marker *Marker) error {
	on, err := strconv.ParseBool(marker.Value)
	if err != nil {
		return fmt.Errorf("failed to parse selectable marker value: %w", err)
	}
	if !on {
		return nil
	}
	return validateSelectableType(schema)
}

// validateSelectableType reports whether schema may appear in a CRD
// selectableFields entry. Kubernetes allows only string, boolean, and integer
// scalars, which includes enums of those types. Numbers, objects, and arrays
// are rejected.
func validateSelectableType(schema *extv1.JSONSchemaProps) error {
	switch schema.Type {
	case schemaTypeString, schemaTypeInteger, schemaTypeBoolean:
		return nil
	default:
		got := schema.Type
		if got == "" {
			got = "unknown"
		}
		return fmt.Errorf("selectable marker is only valid for string, integer, and boolean fields, got type: %s", got)
	}
}

func applyMaxItemsMarker(schema *extv1.JSONSchemaProps, marker *Marker) error {
	return applyInt64Marker(schema, marker, "maxItems", schemaTypeArray, func(v *int64) { schema.MaxItems = v })
}
