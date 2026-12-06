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
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	"github.com/kubernetes-sigs/kro/pkg/dag"
	"github.com/kubernetes-sigs/kro/pkg/simpleschema/types"
)

// customType stores the schema and required state for a custom type.
type customType struct {
	Schema   extv1.JSONSchemaProps
	Required bool
	// selectable is true when a value of this type is itself a selectable scalar.
	selectable bool
	// selectablePaths are JSONPaths of selectable scalars under a value of this
	// type. Each path starts with ".".
	selectablePaths []string
}

// selectableInfo describes selectable scalars at or beneath a schema node.
type selectableInfo struct {
	// self is true when this node is a selectable scalar.
	self bool
	// under lists JSONPaths of selectable scalars beneath this node.
	// Each path starts with ".".
	under []string
}

type transformer struct {
	customTypes map[string]customType
}

// newTransformer creates a new transformer with the given custom types.
func newTransformer(customTypes map[string]any) (*transformer, error) {
	t := &transformer{
		customTypes: make(map[string]customType),
	}
	if err := t.loadCustomTypes(customTypes); err != nil {
		return nil, err
	}
	return t, nil
}

// Resolve implements types.Resolver.
func (t *transformer) Resolve(name string) (*extv1.JSONSchemaProps, error) {
	ct, ok := t.customTypes[name]
	if !ok {
		return nil, fmt.Errorf("unknown type: %s", name)
	}
	return ct.Schema.DeepCopy(), nil
}

// IsRequired returns whether a custom type has required=true marker.
// Precondition: name must exist in customTypes (caller ensures this via Schema resolution).
func (t *transformer) IsRequired(name string) bool {
	return t.customTypes[name].Required
}

func (t *transformer) loadCustomTypes(customTypes map[string]any) error {
	if len(customTypes) == 0 {
		return nil
	}

	// Parse types to extract dependencies for DAG ordering
	parsed := make(map[string]types.Type)
	for name, spec := range customTypes {
		typ, err := parseSpec(spec)
		if err != nil {
			return fmt.Errorf("parsing type %s: %w", name, err)
		}
		parsed[name] = typ
	}

	// Build DAG for dependency ordering
	graph := dag.NewDirectedAcyclicGraph[string]()
	for name := range parsed {
		// AddVertex cannot fail here - map keys are unique
		_ = graph.AddVertex(name, 0)
	}
	for name, typ := range parsed {
		if err := graph.AddDependencies(name, typ.Deps()); err != nil {
			if _, ok := errors.AsType[*dag.CycleError[string]](err); ok {
				return fmt.Errorf("cyclic dependency in type %s: %w", name, err)
			}
			return err
		}
	}

	// Build schemas in topological order
	// TopologicalSort cannot fail here - cycles are caught by AddDependencies above
	order, _ := graph.TopologicalSort()

	for _, name := range order {
		spec := customTypes[name]
		schema, required, info, err := t.buildCustomTypeSchema(name, spec)
		if err != nil {
			return fmt.Errorf("building schema for %s: %w", name, err)
		}
		t.customTypes[name] = customType{
			Schema:          *schema,
			Required:        required,
			selectable:      info.self,
			selectablePaths: info.under,
		}
	}

	return nil
}

// buildCustomTypeSchema builds a schema for a custom type definition.
// Returns the schema, whether the type has required=true, and selectable
// fields at or under a value of the type.
// Precondition: spec is string or map[string]interface{} (parseSpec validates this).
func (t *transformer) buildCustomTypeSchema(name string, spec any) (*extv1.JSONSchemaProps, bool, selectableInfo, error) {
	switch val := spec.(type) {
	case string:
		// Type alias: "MyType": "string | default=foo"
		dummyParent := &extv1.JSONSchemaProps{}
		schema, info, err := t.buildFieldFromString(name, val, dummyParent)
		if err != nil {
			return nil, false, selectableInfo{}, err
		}
		required := len(dummyParent.Required) > 0
		return schema, required, info, nil
	default:
		// Struct type: "MyType": { "field": "string" }
		schema, paths, err := t.buildSchema(val.(map[string]any))
		if err != nil {
			return nil, false, selectableInfo{}, err
		}
		return schema, false, selectableInfo{under: paths}, nil
	}
}

func (t *transformer) buildSchema(spec map[string]any) (*extv1.JSONSchemaProps, []string, error) {
	schema := &extv1.JSONSchemaProps{
		Type:       "object",
		Properties: make(map[string]extv1.JSONSchemaProps),
	}

	childHasDefault := false
	var selectable []string

	for fieldName, fieldSpec := range spec {
		fieldSchema, info, err := t.buildFieldSchema(fieldName, fieldSpec, schema)
		if err != nil {
			return nil, nil, fmt.Errorf("field %s: %w", fieldName, err)
		}
		schema.Properties[fieldName] = *fieldSchema

		if fieldSchema.Default != nil {
			childHasDefault = true
		}
		selectable, err = appendSelectable(selectable, fieldName, info)
		if err != nil {
			return nil, nil, fmt.Errorf("field %s: %w", fieldName, err)
		}
	}

	// Only set default if no required fields and a child has defaults.
	// Setting default:{} on an object with required fields would violate
	// the schema since {} doesn't include the required fields.
	if len(schema.Required) == 0 && childHasDefault && schema.Default == nil {
		schema.Default = &extv1.JSON{Raw: []byte("{}")}
	}

	// Field iteration above ranges over a map, so the required list is built in
	// nondeterministic order. Sort it to keep the synthesized CRD stable across
	// builds (avoids spurious server-side-apply diffs on re-reconcile).
	slices.Sort(schema.Required)
	slices.Sort(selectable)
	selectable = slices.Compact(selectable)
	if len(selectable) == 0 {
		selectable = nil
	}

	return schema, selectable, nil
}

func (t *transformer) buildFieldSchema(name string, spec any, parent *extv1.JSONSchemaProps) (*extv1.JSONSchemaProps, selectableInfo, error) {
	switch val := spec.(type) {
	case string:
		return t.buildFieldFromString(name, val, parent)
	case map[string]any:
		schema, paths, err := t.buildSchema(val)
		if err != nil {
			return nil, selectableInfo{}, err
		}
		return schema, selectableInfo{under: paths}, nil
	default:
		return nil, selectableInfo{}, fmt.Errorf("unexpected type: %T", spec)
	}
}

func (t *transformer) buildFieldFromString(name, fieldValue string, parent *extv1.JSONSchemaProps) (*extv1.JSONSchemaProps, selectableInfo, error) {
	typ, markers, err := ParseField(fieldValue)
	if err != nil {
		return nil, selectableInfo{}, err
	}

	schema, err := typ.Schema(t)
	if err != nil {
		return nil, selectableInfo{}, err
	}

	// Check if this is a custom type that has required=true
	if custom, ok := typ.(types.Custom); ok {
		if t.IsRequired(string(custom)) {
			parent.Required = append(parent.Required, name)
		}
	}

	if err := applyMarkers(schema, markers, name, parent); err != nil {
		return nil, selectableInfo{}, err
	}

	info, err := t.fieldSelectable(typ, markers)
	if err != nil {
		return nil, selectableInfo{}, err
	}
	return schema, info, nil
}

// fieldSelectable reports selectable scalars for a field. A selectable=false
// marker on the use site clears a type-alias default of selectable=true.
// Nested paths from a struct type are kept either way: the marker is about
// this field, not the fields inside it.
func (t *transformer) fieldSelectable(typ types.Type, markers []*Marker) (selectableInfo, error) {
	on, set, err := selectableMarker(markers)
	if err != nil {
		return selectableInfo{}, err
	}
	inherited, under, err := t.typeSelectable(typ)
	if err != nil {
		return selectableInfo{}, err
	}
	self := inherited
	if set {
		self = on
	}
	return selectableInfo{self: self, under: under}, nil
}

// selectableMarker returns the last selectable marker. set is false when the
// field does not mention the marker.
func selectableMarker(markers []*Marker) (on, set bool, err error) {
	for _, marker := range markers {
		if marker.MarkerType != MarkerTypeSelectable {
			continue
		}
		on, err = strconv.ParseBool(marker.Value)
		if err != nil {
			return false, false, fmt.Errorf("failed to parse selectable marker value: %w", err)
		}
		set = true
	}
	return on, set, nil
}

// typeSelectable reports selectable state inherited from typ. Arrays and maps
// have no JSONPath Kubernetes will accept for a nested scalar, so a selectable
// field under one is rejected.
func (t *transformer) typeSelectable(typ types.Type) (bool, []string, error) {
	switch v := typ.(type) {
	case types.Custom:
		ct, ok := t.customTypes[string(v)]
		if !ok {
			return false, nil, fmt.Errorf("unknown type: %s", v)
		}
		return ct.selectable, ct.selectablePaths, nil
	case types.Slice:
		sel, paths, err := t.typeSelectable(v.Elem)
		if err != nil {
			return false, nil, err
		}
		if sel || len(paths) > 0 {
			return false, nil, fmt.Errorf("selectable fields cannot be nested under an array")
		}
		return false, nil, nil
	case types.Map:
		sel, paths, err := t.typeSelectable(v.Value)
		if err != nil {
			return false, nil, err
		}
		if sel || len(paths) > 0 {
			return false, nil, fmt.Errorf("selectable fields cannot be nested under a map")
		}
		return false, nil, nil
	default:
		return false, nil, nil
	}
}

// appendSelectable adds fieldName's selectable paths to paths.
// JSONPath segments use dot notation, which cannot express empty names or
// names containing ".", "[", or "]".
func appendSelectable(paths []string, fieldName string, info selectableInfo) ([]string, error) {
	if !info.self && len(info.under) == 0 {
		return paths, nil
	}
	if fieldName == "" || strings.ContainsAny(fieldName, ".[]") {
		return nil, fmt.Errorf("field name %q cannot be used in a selectable field JSONPath", fieldName)
	}
	if info.self {
		paths = append(paths, "."+fieldName)
	}
	for _, child := range info.under {
		paths = append(paths, "."+fieldName+child)
	}
	return paths, nil
}
