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
	// selectablePaths are selectable JSONPaths relative to a value of this type.
	// An empty string means the value itself is a selectable scalar. Every other
	// entry starts with ".".
	selectablePaths []string
}

type transformer struct {
	customTypes map[string]customType
	// path is the field stack of the object currently being built.
	path []string
	// selectable are JSONPaths recorded while building. An empty string means
	// the value itself; every other entry starts with ".".
	selectable []string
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
		start := len(t.selectable)
		schema, required, err := t.buildCustomTypeSchema(name, spec)
		if err != nil {
			return fmt.Errorf("building schema for %s: %w", name, err)
		}
		rel := append([]string{}, t.selectable[start:]...)
		t.selectable = t.selectable[:start]
		t.customTypes[name] = customType{
			Schema:          *schema,
			Required:        required,
			selectablePaths: rel,
		}
	}

	return nil
}

// buildCustomTypeSchema builds a schema for a custom type definition.
// Returns the schema and whether the type has required=true.
// Selectable paths are recorded on the transformer.
// Precondition: spec is string or map[string]interface{} (parseSpec validates this).
func (t *transformer) buildCustomTypeSchema(name string, spec any) (*extv1.JSONSchemaProps, bool, error) {
	switch val := spec.(type) {
	case string:
		// Type alias: "MyType": "string | default=foo"
		dummyParent := &extv1.JSONSchemaProps{}
		schema, err := t.buildFieldFromString(name, val, dummyParent)
		if err != nil {
			return nil, false, err
		}
		return schema, len(dummyParent.Required) > 0, nil
	default:
		// Struct type: "MyType": { "field": "string" }
		schema, err := t.buildSchema(val.(map[string]any))
		if err != nil {
			return nil, false, err
		}
		return schema, false, nil
	}
}

func (t *transformer) buildSchema(spec map[string]any) (*extv1.JSONSchemaProps, error) {
	schema := &extv1.JSONSchemaProps{
		Type:       "object",
		Properties: make(map[string]extv1.JSONSchemaProps),
	}

	childHasDefault := false

	for fieldName, fieldSpec := range spec {
		t.path = append(t.path, fieldName)
		fieldSchema, err := t.buildFieldSchema(fieldName, fieldSpec, schema)
		t.path = t.path[:len(t.path)-1]
		if err != nil {
			return nil, fmt.Errorf("field %s: %w", fieldName, err)
		}
		schema.Properties[fieldName] = *fieldSchema

		if fieldSchema.Default != nil {
			childHasDefault = true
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

	return schema, nil
}

func (t *transformer) buildFieldSchema(name string, spec any, parent *extv1.JSONSchemaProps) (*extv1.JSONSchemaProps, error) {
	switch val := spec.(type) {
	case string:
		return t.buildFieldFromString(name, val, parent)
	case map[string]any:
		return t.buildSchema(val)
	default:
		return nil, fmt.Errorf("unexpected type: %T", spec)
	}
}

func (t *transformer) buildFieldFromString(name, fieldValue string, parent *extv1.JSONSchemaProps) (*extv1.JSONSchemaProps, error) {
	typ, markers, err := ParseField(fieldValue)
	if err != nil {
		return nil, err
	}

	schema, err := typ.Schema(t)
	if err != nil {
		return nil, err
	}

	// Check if this is a custom type that has required=true
	if custom, ok := typ.(types.Custom); ok {
		if t.IsRequired(string(custom)) {
			parent.Required = append(parent.Required, name)
		}
	}

	if err := applyMarkers(schema, markers, name, parent); err != nil {
		return nil, err
	}

	paths, err := t.fieldSelectable(typ, markers)
	if err != nil {
		return nil, err
	}
	if err := t.recordFieldSelectable(paths); err != nil {
		return nil, err
	}
	return schema, nil
}

// fieldSelectable reports selectable paths for a field. An empty string means
// the field itself. A selectable=false marker on the use site drops that entry
// but keeps nested paths: the marker is about this field, not the fields inside it.
func (t *transformer) fieldSelectable(typ types.Type, markers []*Marker) ([]string, error) {
	on, set, err := selectableMarker(markers)
	if err != nil {
		return nil, err
	}
	inherited, err := t.typeSelectable(typ)
	if err != nil {
		return nil, err
	}
	self := false
	var under []string
	for _, path := range inherited {
		if path == "" {
			self = true
			continue
		}
		under = append(under, path)
	}
	if set {
		self = on
	}
	if !self {
		return under, nil
	}
	return append([]string{""}, under...), nil
}

// recordFieldSelectable appends paths for the field currently on the stack.
// An empty path means this value itself. A type alias is built with an empty
// stack, so its paths are stored relative to the type ("" or ".field").
//
// CRD selectableFields JSONPaths are dot-separated, and the apiserver rejects
// bracket notation, so a property name containing ".", "[", or "]" cannot be
// addressed. Every segment is checked, not only the leaf: a parent named
// "a.b" with a selectable child would otherwise be emitted as ".a.b.child",
// which Kubernetes reads as the fields a, b, child.
func (t *transformer) recordFieldSelectable(paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	if len(t.path) == 0 {
		t.selectable = append(t.selectable, paths...)
		return nil
	}
	for _, name := range t.path {
		if name == "" || strings.ContainsAny(name, ".[]") {
			return fmt.Errorf("field name %q cannot be used in a selectable field JSONPath", name)
		}
	}
	base := t.joinedPath()
	for _, path := range paths {
		if path == "" {
			t.selectable = append(t.selectable, base)
			continue
		}
		t.selectable = append(t.selectable, base+path)
	}
	return nil
}

func (t *transformer) joinedPath() string {
	return "." + strings.Join(t.path, ".")
}

// selectablePaths returns the recorded JSONPaths, sorted and de-duplicated.
func (t *transformer) selectablePaths() []string {
	if len(t.selectable) == 0 {
		return nil
	}
	out := slices.Clone(t.selectable)
	slices.Sort(out)
	return slices.Compact(out)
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

// typeSelectable reports selectable paths inherited from typ. An empty string
// means the value itself. Arrays and maps have no JSONPath Kubernetes will
// accept for a nested scalar, so any selectable path under one is rejected.
func (t *transformer) typeSelectable(typ types.Type) ([]string, error) {
	switch v := typ.(type) {
	case types.Custom:
		ct, ok := t.customTypes[string(v)]
		if !ok {
			return nil, fmt.Errorf("unknown type: %s", v)
		}
		return ct.selectablePaths, nil
	case types.Slice:
		paths, err := t.typeSelectable(v.Elem)
		if err != nil {
			return nil, err
		}
		if len(paths) > 0 {
			return nil, fmt.Errorf("selectable fields cannot be nested under an array")
		}
		return nil, nil
	case types.Map:
		paths, err := t.typeSelectable(v.Value)
		if err != nil {
			return nil, err
		}
		if len(paths) > 0 {
			return nil, fmt.Errorf("selectable fields cannot be nested under a map")
		}
		return nil, nil
	default:
		return nil, nil
	}
}
