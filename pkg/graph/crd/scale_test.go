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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

func objSchema(props map[string]extv1.JSONSchemaProps) *extv1.JSONSchemaProps {
	return &extv1.JSONSchemaProps{Type: "object", Properties: props}
}

func TestValidateScaleField(t *testing.T) {
	root := objSchema(map[string]extv1.JSONSchemaProps{
		"spec": *objSchema(map[string]extv1.JSONSchemaProps{
			"count": {Type: "integer"},
		}),
		"status": *objSchema(map[string]extv1.JSONSchemaProps{
			"replicas": {Type: "integer"},
			"selector": {Type: "string"},
		}),
	})

	t.Run("integer spec field ok", func(t *testing.T) {
		require.NoError(t, ValidateScaleField(root, ".spec.count", "integer"))
	})
	t.Run("integer status field ok", func(t *testing.T) {
		require.NoError(t, ValidateScaleField(root, ".status.replicas", "integer"))
	})
	t.Run("string selector ok", func(t *testing.T) {
		require.NoError(t, ValidateScaleField(root, ".status.selector", "string"))
	})
	t.Run("missing field", func(t *testing.T) {
		err := ValidateScaleField(root, ".spec.missing", "integer")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
	t.Run("wrong type", func(t *testing.T) {
		err := ValidateScaleField(root, ".status.selector", "integer")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "integer")
	})
	t.Run("nil schema", func(t *testing.T) {
		require.Error(t, ValidateScaleField(nil, ".spec.count", "integer"))
	})
}

func TestScaleFieldIsImmutable(t *testing.T) {
	root := objSchema(map[string]extv1.JSONSchemaProps{
		"spec": *objSchema(map[string]extv1.JSONSchemaProps{
			"count": {
				Type: "integer",
				XValidations: extv1.ValidationRules{
					{Rule: "self == oldSelf", Message: "field is immutable"},
				},
			},
			"mutable": {Type: "integer"},
		}),
	})

	t.Run("immutable field returns true", func(t *testing.T) {
		assert.True(t, ScaleFieldIsImmutable(root, ".spec.count"))
	})
	t.Run("mutable field returns false", func(t *testing.T) {
		assert.False(t, ScaleFieldIsImmutable(root, ".spec.mutable"))
	})
	t.Run("unresolvable path returns false", func(t *testing.T) {
		assert.False(t, ScaleFieldIsImmutable(root, ".spec.missing"))
	})
}
