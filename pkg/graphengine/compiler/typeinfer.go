// Copyright 2026 The Kubernetes Authors.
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

package compiler

import (
	"slices"
	"strings"

	"k8s.io/kube-openapi/pkg/validation/spec"
)

// inferDefSchema walks the rendered def payload (post-parse, so CEL
// fragments are still string-shaped at their site) and produces an
// OpenAPI schema describing the def's runtime shape. This lets the
// typed CEL environment narrow def-sourced expressions so a typo like
// `${naming.colr}` (vs `color`) fails at compile time instead of at
// apply time.
//
// Rules:
//   - bool literal             → {type: boolean}
//   - integer literal          → {type: integer}
//   - float literal            → {type: number}
//   - string literal           → {type: string}
//   - string containing `${`   → empty schema (dyn — runtime decides)
//   - top-level / heterogeneous map → {type: object, properties: { recurse }}
//   - nested homogeneous map   → {type: object, additionalProperties: { infer }}
//   - array                    → {type: array, items: { infer from first }}
//   - empty array              → {type: array} (items unspecified)
//   - nil / other              → empty schema (dyn)
//
// Empty schemas survive the round-trip through SchemaDeclTypeWithMetadata
// as DynType, which is what we want for fields whose runtime type we
// can't know statically.
func inferDefSchema(payload map[string]any) *spec.Schema {
	props := make(map[string]spec.Schema, len(payload))
	for k, child := range payload {
		props[k] = *inferSchemaFromValue(child)
	}
	return &spec.Schema{SchemaProps: spec.SchemaProps{
		Type:       []string{"object"},
		Properties: props,
	}}
}

func inferSchemaFromValue(v any) *spec.Schema {
	switch val := v.(type) {
	case bool:
		return scalar("boolean")
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, uintptr:
		return scalar("integer")
	case float32, float64:
		return scalar("number")
	case string:
		// A def field whose literal value is a CEL fragment can resolve
		// to any type at runtime — leave it as dyn so downstream
		// expressions aren't held to the literal-string type.
		if strings.Contains(val, "${") {
			return dynSchema()
		}
		return scalar("string")
	case map[string]any:
		// A nested map whose values all share the same inferred schema is
		// represented with additionalProperties so CEL types it as map(string, T)
		// and map operations such as merge() type-check.
		if len(val) > 0 {
			var valueSchema *spec.Schema
			homogeneous := true
			for _, child := range val {
				childSchema := inferSchemaFromValue(child)
				if valueSchema == nil {
					valueSchema = childSchema
					continue
				}
				if !schemasEqual(valueSchema, childSchema) {
					homogeneous = false
					break
				}
			}
			if homogeneous {
				return &spec.Schema{SchemaProps: spec.SchemaProps{
					Type: []string{"object"},
					AdditionalProperties: &spec.SchemaOrBool{
						Allows: true,
						Schema: valueSchema,
					},
				}}
			}
		}
		props := make(map[string]spec.Schema, len(val))
		for k, child := range val {
			props[k] = *inferSchemaFromValue(child)
		}
		return &spec.Schema{SchemaProps: spec.SchemaProps{
			Type:       []string{"object"},
			Properties: props,
		}}
	case []any:
		// Items must be set or SchemaDeclTypeWithMetadata drops the field.
		// Empty arrays infer to list<dyn>; non-empty arrays compare per-element
		// schemas and fall back to dyn if elements mismatch.
		if len(val) == 0 {
			return &spec.Schema{SchemaProps: spec.SchemaProps{
				Type:  []string{"array"},
				Items: &spec.SchemaOrArray{Schema: dynSchema()},
			}}
		}
		first := inferSchemaFromValue(val[0])
		mismatch := false
		for _, elem := range val[1:] {
			elemSchema := inferSchemaFromValue(elem)
			if !schemasEqual(first, elemSchema) {
				mismatch = true
				break
			}
		}
		items := first
		if mismatch {
			items = dynSchema()
		}
		return &spec.Schema{SchemaProps: spec.SchemaProps{
			Type:  []string{"array"},
			Items: &spec.SchemaOrArray{Schema: items},
		}}
	case nil:
		return dynSchema()
	default:
		// Unknown Go type (rare via yaml.UnmarshalStrict + JSON path).
		// Fall back to dyn rather than rejecting outright.
		return dynSchema()
	}
}

func scalar(t string) *spec.Schema {
	return &spec.Schema{SchemaProps: spec.SchemaProps{Type: []string{t}}}
}

// dynSchema returns a schema that the CEL DeclType converter maps to
// DynType. SchemaDeclTypeWithMetadata returns nil for a fully empty
// schema (which would silently drop the field from its parent's
// properties), so we set x-kubernetes-int-or-string to take its
// IsXIntOrString fast path which returns DynType. The actual value can
// be any type at runtime — int-or-string is just the marker.
func dynSchema() *spec.Schema {
	s := &spec.Schema{}
	s.AddExtension("x-kubernetes-int-or-string", true)
	return s
}

func schemasEqual(a, b *spec.Schema) bool {
	if a == nil || b == nil {
		return a == b
	}
	if !slices.Equal(a.Type, b.Type) {
		return false
	}
	if len(a.Properties) != len(b.Properties) {
		return false
	}
	for k, propA := range a.Properties {
		propB, ok := b.Properties[k]
		if !ok || !schemasEqual(&propA, &propB) {
			return false
		}
	}
	if (a.AdditionalProperties == nil) != (b.AdditionalProperties == nil) {
		return false
	}
	if a.AdditionalProperties != nil && b.AdditionalProperties != nil {
		if a.AdditionalProperties.Allows != b.AdditionalProperties.Allows {
			return false
		}
		if !schemasEqual(a.AdditionalProperties.Schema, b.AdditionalProperties.Schema) {
			return false
		}
	}
	if (a.Items == nil) != (b.Items == nil) {
		return false
	}
	if a.Items != nil && b.Items != nil {
		if (a.Items.Schema == nil) != (b.Items.Schema == nil) {
			return false
		}
		if a.Items.Schema != nil && b.Items.Schema != nil && !schemasEqual(a.Items.Schema, b.Items.Schema) {
			return false
		}
	}
	return true
}
