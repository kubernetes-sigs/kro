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

// ValidateScaleField walks a dot-path (e.g. ".spec.count") through the given CRD
// schema's Properties and returns an error if the leaf field does not exist or its
// OpenAPI type is not wantType. Path SYNTAX is enforced upstream by the kubebuilder
// marker and the apiserver; this only checks schema facts kro uniquely knows.
func ValidateScaleField(schema *extv1.JSONSchemaProps, dotPath, wantType string) error {
	if schema == nil {
		return fmt.Errorf("scale path %q: schema is nil", dotPath)
	}
	segments := strings.Split(strings.TrimPrefix(dotPath, "."), ".")
	cur := schema
	for i, seg := range segments {
		if cur.Properties == nil {
			return fmt.Errorf("scale path %q: field %q not found", dotPath, seg)
		}
		next, ok := cur.Properties[seg]
		if !ok {
			return fmt.Errorf("scale path %q: field %q not found", dotPath, seg)
		}
		if i == len(segments)-1 {
			if next.Type != wantType {
				return fmt.Errorf("scale path %q: field %q must be type %q, got %q", dotPath, seg, wantType, next.Type)
			}
			return nil
		}
		copied := next
		cur = &copied
	}
	return fmt.Errorf("scale path %q: empty path", dotPath)
}

// ScaleFieldIsImmutable reports whether the field at dotPath in schema carries
// an immutability validation rule (self == oldSelf), which makes the scale
// subresource unusable because /scale writes to that field would be rejected.
func ScaleFieldIsImmutable(schema *extv1.JSONSchemaProps, dotPath string) bool {
	if schema == nil {
		return false
	}
	segments := strings.Split(strings.TrimPrefix(dotPath, "."), ".")
	cur := schema
	for i, seg := range segments {
		if cur.Properties == nil {
			return false
		}
		next, ok := cur.Properties[seg]
		if !ok {
			return false
		}
		if i == len(segments)-1 {
			for _, rule := range next.XValidations {
				if rule.Rule == "self == oldSelf" {
					return true
				}
			}
			return false
		}
		copied := next
		cur = &copied
	}
	return false
}
