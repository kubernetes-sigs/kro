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

package compat

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	"github.com/kubernetes-sigs/kro/pkg/features"
)

func TestCompareVersionsConservativeComparisonOption(t *testing.T) {
	oldVersions := []v1.CustomResourceDefinitionVersion{{
		Name: "v1",
		Schema: &v1.CustomResourceValidation{OpenAPIV3Schema: &v1.JSONSchemaProps{
			Type: "integer", Format: "int32",
		}},
	}}
	newVersions := []v1.CustomResourceDefinitionVersion{{
		Name: "v1",
		Schema: &v1.CustomResourceValidation{OpenAPIV3Schema: &v1.JSONSchemaProps{
			Type: "integer", Format: "int64",
		}},
	}}

	for _, tc := range []struct {
		name         string
		gateEnabled  bool
		conservative bool
	}{
		{name: "enable with gate off", gateEnabled: false, conservative: true},
		{name: "disable with gate on", gateEnabled: true, conservative: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setFeatureGate(t, features.ConservativeCRDComparison, tc.gateEnabled)

			got, err := CompareVersions(oldVersions, newVersions, WithConservativeComparison(tc.conservative))
			require.NoError(t, err)
			want := Compare(oldVersions[0].Schema.OpenAPIV3Schema, newVersions[0].Schema.OpenAPIV3Schema,
				WithConservativeComparison(tc.conservative))
			assert.Equal(t, want, got)
			assert.Equal(t, tc.conservative, got.HasBreakingChanges())
		})
	}
}

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		name              string
		oldVersions       []v1.CustomResourceDefinitionVersion
		newVersions       []v1.CustomResourceDefinitionVersion
		expectError       bool
		errorMessage      string
		expectBreaking    bool
		breakingCount     int
		nonBreakingCount  int
		checkBreakingType ChangeType
	}{
		{
			name: "identical versions",
			oldVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{
							Type: "object",
							Properties: map[string]v1.JSONSchemaProps{
								"spec": {
									Type: "object",
									Properties: map[string]v1.JSONSchemaProps{
										"replicas": {Type: "integer"},
									},
								},
							},
						},
					},
				},
			},
			newVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{
							Type: "object",
							Properties: map[string]v1.JSONSchemaProps{
								"spec": {
									Type: "object",
									Properties: map[string]v1.JSONSchemaProps{
										"replicas": {Type: "integer"},
									},
								},
							},
						},
					},
				},
			},
			expectError:    false,
			expectBreaking: false,
		},
		{
			name: "too many versions",
			oldVersions: []v1.CustomResourceDefinitionVersion{
				{Name: "v1"},
				{Name: "v2"},
			},
			newVersions: []v1.CustomResourceDefinitionVersion{
				{Name: "v1"},
			},
			expectError:  true,
			errorMessage: "expected exactly one version",
		},
		{
			name: "missing schema in old version",
			oldVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
				},
			},
			newVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{Type: "object"},
					},
				},
			},
			expectError:  true,
			errorMessage: "has no schema",
		},
		{
			name: "missing schema in new version",
			oldVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{Type: "object"},
					},
				},
			},
			newVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
				},
			},
			expectError:  true,
			errorMessage: "has no schema",
		},
		{
			name: "breaking change - property removed",
			oldVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{
							Type: "object",
							Properties: map[string]v1.JSONSchemaProps{
								"spec": {
									Type: "object",
									Properties: map[string]v1.JSONSchemaProps{
										"replicas": {Type: "integer"},
										"selector": {Type: "object"},
									},
								},
							},
						},
					},
				},
			},
			newVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{
							Type: "object",
							Properties: map[string]v1.JSONSchemaProps{
								"spec": {
									Type: "object",
									Properties: map[string]v1.JSONSchemaProps{
										"replicas": {Type: "integer"},
									},
								},
							},
						},
					},
				},
			},
			expectError:       false,
			expectBreaking:    true,
			breakingCount:     1,
			checkBreakingType: PropertyRemoved,
		},
		{
			name: "non-breaking change - added optional property",
			oldVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{
							Type: "object",
							Properties: map[string]v1.JSONSchemaProps{
								"spec": {
									Type: "object",
									Properties: map[string]v1.JSONSchemaProps{
										"replicas": {Type: "integer"},
									},
								},
							},
						},
					},
				},
			},
			newVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{
							Type: "object",
							Properties: map[string]v1.JSONSchemaProps{
								"spec": {
									Type: "object",
									Properties: map[string]v1.JSONSchemaProps{
										"replicas": {Type: "integer"},
										"selector": {Type: "object"},
									},
								},
							},
						},
					},
				},
			},
			expectError:      false,
			expectBreaking:   false,
			nonBreakingCount: 1,
		},
		{
			name: "non-breaking change - additional printer columns changed",
			oldVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{Type: "object"},
					},
					AdditionalPrinterColumns: []v1.CustomResourceColumnDefinition{
						{Name: "Replicas", Type: "integer", JSONPath: ".spec.replicas"},
					},
				},
			},
			newVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{Type: "object"},
					},
					AdditionalPrinterColumns: []v1.CustomResourceColumnDefinition{
						{Name: "Replicas", Type: "integer", JSONPath: ".spec.replicas"},
						{Name: "Age", Type: "date", JSONPath: ".metadata.creationTimestamp"},
					},
				},
			},
			expectError:      false,
			expectBreaking:   false,
			nonBreakingCount: 1,
		},
		{
			name: "non-breaking change - selectable fields changed",
			oldVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{Type: "object"},
					},
					SelectableFields: []v1.SelectableField{{JSONPath: ".spec.environment"}},
				},
			},
			newVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{Type: "object"},
					},
					SelectableFields: []v1.SelectableField{
						{JSONPath: ".spec.environment"},
						{JSONPath: ".spec.region"},
					},
				},
			},
			expectError:      false,
			expectBreaking:   false,
			nonBreakingCount: 1,
		},
		{
			name: "no change - identical selectable fields",
			oldVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{Type: "object"},
					},
					SelectableFields: []v1.SelectableField{{JSONPath: ".spec.environment"}},
				},
			},
			newVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{Type: "object"},
					},
					SelectableFields: []v1.SelectableField{{JSONPath: ".spec.environment"}},
				},
			},
			expectError:      false,
			expectBreaking:   false,
			nonBreakingCount: 0,
		},
		{
			name: "breaking change - selectable field removed",
			oldVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{Type: "object"},
					},
					SelectableFields: []v1.SelectableField{
						{JSONPath: ".spec.environment"},
						{JSONPath: ".spec.region"},
					},
				},
			},
			newVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{Type: "object"},
					},
					SelectableFields: []v1.SelectableField{{JSONPath: ".spec.environment"}},
				},
			},
			expectError:       false,
			expectBreaking:    true,
			breakingCount:     1,
			checkBreakingType: SelectableFieldRemoved,
		},
		{
			name: "no change - selectable fields reordered",
			oldVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{Type: "object"},
					},
					SelectableFields: []v1.SelectableField{
						{JSONPath: ".spec.environment"},
						{JSONPath: ".spec.region"},
					},
				},
			},
			newVersions: []v1.CustomResourceDefinitionVersion{
				{
					Name: "v1",
					Schema: &v1.CustomResourceValidation{
						OpenAPIV3Schema: &v1.JSONSchemaProps{Type: "object"},
					},
					SelectableFields: []v1.SelectableField{
						{JSONPath: ".spec.region"},
						{JSONPath: ".spec.environment"},
					},
				},
			},
			expectError:    false,
			expectBreaking: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := CompareVersions(tt.oldVersions, tt.newVersions)

			if tt.expectError {
				require.Error(t, err)
				if tt.errorMessage != "" {
					assert.Contains(t, err.Error(), tt.errorMessage)
				}
				return
			}

			require.NoError(t, err)

			if tt.expectBreaking {
				assert.False(t, result.IsCompatible(), "Expected incompatible (breaking changes)")
				assert.Equal(t, tt.breakingCount, len(result.BreakingChanges), "Unexpected number of breaking changes")

				if tt.checkBreakingType != "" && len(result.BreakingChanges) > 0 {
					assert.Equal(t, tt.checkBreakingType, result.BreakingChanges[0].ChangeType,
						"Unexpected breaking change type")
				}
			} else {
				assert.True(t, result.IsCompatible(), "Expected compatible (no breaking changes)")
			}

			if tt.nonBreakingCount > 0 {
				assert.Equal(t, tt.nonBreakingCount, len(result.NonBreakingChanges),
					"Unexpected number of non-breaking changes")
			}
			if tt.name == "no change - identical selectable fields" || tt.name == "no change - selectable fields reordered" {
				assert.Empty(t, result.NonBreakingChanges)
				assert.Empty(t, result.BreakingChanges)
			}
			if tt.name == "breaking change - selectable field removed" {
				assert.Empty(t, result.NonBreakingChanges)
				assert.Equal(t, ".spec.region", result.BreakingChanges[0].OldValue)
			}
			if tt.name == "non-breaking change - selectable fields changed" {
				require.NotEmpty(t, result.NonBreakingChanges)
				assert.Equal(t, SelectableFieldsChanged, result.NonBreakingChanges[0].ChangeType)
			}
		})
	}
}
