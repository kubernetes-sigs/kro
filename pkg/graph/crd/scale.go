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

package crd

import (
	"fmt"
	"strings"

	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

// resolveScaleLeaf walks a dot-path (e.g. ".spec.count") through the given CRD
// schema's Properties and returns the leaf field's schema. ok is false if the
// path cannot be resolved (missing segment or nil Properties along the way).
// Path SYNTAX is enforced upstream by the kubebuilder marker and the apiserver;
// this only resolves schema facts kro uniquely knows.
func resolveScaleLeaf(schema *extv1.JSONSchemaProps, dotPath string) (leaf extv1.JSONSchemaProps, ok bool) {
	if schema == nil {
		return extv1.JSONSchemaProps{}, false
	}
	segments := strings.Split(strings.TrimPrefix(dotPath, "."), ".")
	cur := schema
	for i, seg := range segments {
		if cur.Properties == nil {
			return extv1.JSONSchemaProps{}, false
		}
		next, found := cur.Properties[seg]
		if !found {
			return extv1.JSONSchemaProps{}, false
		}
		if i == len(segments)-1 {
			return next, true
		}
		copied := next
		cur = &copied
	}
	return extv1.JSONSchemaProps{}, false
}

// ValidateScaleField returns an error if the leaf field at dotPath does not exist
// or its OpenAPI type is not wantType.
func ValidateScaleField(schema *extv1.JSONSchemaProps, dotPath, wantType string) error {
	if schema == nil {
		return fmt.Errorf("scale path %q: schema is nil", dotPath)
	}
	leaf, ok := resolveScaleLeaf(schema, dotPath)
	if !ok {
		return fmt.Errorf("scale path %q: field not found", dotPath)
	}
	if leaf.Type != wantType {
		return fmt.Errorf("scale path %q: field must be type %q, got %q", dotPath, wantType, leaf.Type)
	}
	return nil
}

// ScaleFieldIsImmutable reports whether the field at dotPath carries an
// immutability validation rule (self == oldSelf), which makes the scale
// subresource unusable because /scale writes to that field would be rejected.
func ScaleFieldIsImmutable(schema *extv1.JSONSchemaProps, dotPath string) bool {
	leaf, ok := resolveScaleLeaf(schema, dotPath)
	if !ok {
		return false
	}
	for _, rule := range leaf.XValidations {
		if rule.Rule == "self == oldSelf" {
			return true
		}
	}
	return false
}
