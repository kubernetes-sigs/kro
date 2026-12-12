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
	"fmt"
	"slices"

	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

// ToOpenAPISpec converts a SimpleSchema object to an OpenAPI schema.
//
// The first input obj is a map[string]interface{} where the key is the field
// name and the value is the field type.
//
// The second input customTypes is a map[string]interface{} where the key is
// the type name and the value its specification. These custom types will be
// available as predefined types in the transformer.
//
// Selectable-field JSONPaths are discarded. Use BuildOpenAPISchema when the
// caller also needs them.
func ToOpenAPISpec(obj map[string]any, customTypes map[string]any) (*extv1.JSONSchemaProps, error) {
	schema, _, err := BuildOpenAPISchema(obj, customTypes)
	return schema, err
}

// BuildOpenAPISchema converts a SimpleSchema object to an OpenAPI schema and
// returns the JSONPaths of fields marked selectable=true. Paths are relative
// to the returned schema, start with ".", and are sorted. The slice is nil
// when no field is selectable.
func BuildOpenAPISchema(obj map[string]any, customTypes map[string]any) (*extv1.JSONSchemaProps, []string, error) {
	t, err := newTransformer(customTypes)
	if err != nil {
		return nil, nil, err
	}
	schema, err := t.buildSchema(obj)
	if err != nil {
		return nil, nil, err
	}
	return schema, t.selectablePaths(), nil
}

// ApplyObjectMarkers applies marker-only SimpleSchema syntax to an object
// schema that the caller has already built, such as the instance spec. key is
// the object's name in parent; the required marker adds it to parent.Required.
// A required object keeps no default: the API server would otherwise fill it
// in before validation, so an omitted object would still be accepted.
func ApplyObjectMarkers(value, key string, schema, parent *extv1.JSONSchemaProps) error {
	markers, err := ParseMarkers(value)
	if err != nil {
		return err
	}

	for _, marker := range markers {
		switch marker.MarkerType {
		case MarkerTypeRequired, MarkerTypeDescription, MarkerTypeValidation,
			MarkerTypeImmutable:
		default:
			return fmt.Errorf("marker %q is not supported for object validation", marker.Key)
		}
	}

	if err := applyMarkers(schema, markers, key, parent); err != nil {
		return err
	}
	if slices.Contains(parent.Required, key) {
		schema.Default = nil
	}
	return nil
}

// StringSchemaFromMarkers converts marker-only SimpleSchema syntax into an
// OpenAPI string schema. It is intended for fields whose type is fixed by the
// caller, such as metadata.name.
func StringSchemaFromMarkers(value string) (*extv1.JSONSchemaProps, error) {
	markers, err := ParseMarkers(value)
	if err != nil {
		return nil, err
	}

	for _, marker := range markers {
		switch marker.MarkerType {
		case MarkerTypeMinLength, MarkerTypeMaxLength, MarkerTypePattern,
			MarkerTypeEnum, MarkerTypeValidation:
		default:
			return nil, fmt.Errorf("marker %q is not supported for metadata.name validation", marker.Key)
		}
	}

	rootSchema, err := ToOpenAPISpec(map[string]any{
		"name": "string | " + value,
	}, nil)
	if err != nil {
		return nil, err
	}
	schema := rootSchema.Properties["name"]
	if schema.MinLength != nil && *schema.MinLength < 0 {
		return nil, fmt.Errorf("minLength must not be negative")
	}
	if schema.MaxLength != nil && *schema.MaxLength < 0 {
		return nil, fmt.Errorf("maxLength must not be negative")
	}
	if schema.MinLength != nil && schema.MaxLength != nil && *schema.MinLength > *schema.MaxLength {
		return nil, fmt.Errorf("minLength must not exceed maxLength")
	}
	return &schema, nil
}
