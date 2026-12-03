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
		})
	}
}

func TestCompareVersions_ScaleSubresource(t *testing.T) {
	baseSchema := func() *v1.CustomResourceValidation {
		return &v1.CustomResourceValidation{
			OpenAPIV3Schema: &v1.JSONSchemaProps{Type: "object"},
		}
	}
	withStatus := &v1.CustomResourceSubresources{Status: &v1.CustomResourceSubresourceStatus{}}
	withScale := func(spec string) *v1.CustomResourceSubresources {
		return &v1.CustomResourceSubresources{
			Status: &v1.CustomResourceSubresourceStatus{},
			Scale:  &v1.CustomResourceSubresourceScale{SpecReplicasPath: spec, StatusReplicasPath: ".status.replicas"},
		}
	}
	ver := func(sub *v1.CustomResourceSubresources) []v1.CustomResourceDefinitionVersion {
		return []v1.CustomResourceDefinitionVersion{{Name: "v1", Served: true, Schema: baseSchema(), Subresources: sub}}
	}

	t.Run("adding scale is non-breaking", func(t *testing.T) {
		report, err := CompareVersions(ver(withStatus), ver(withScale(".spec.count")))
		require.NoError(t, err)
		assert.False(t, report.HasBreakingChanges())
		assert.True(t, report.HasChanges())
	})
	t.Run("removing scale is breaking", func(t *testing.T) {
		report, err := CompareVersions(ver(withScale(".spec.count")), ver(withStatus))
		require.NoError(t, err)
		assert.True(t, report.HasBreakingChanges())
		assert.Equal(t, "version.subresources.scale", report.BreakingChanges[0].Path)
	})
	t.Run("changing scale path is non-breaking", func(t *testing.T) {
		report, err := CompareVersions(ver(withScale(".spec.count")), ver(withScale(".spec.workers")))
		require.NoError(t, err)
		assert.False(t, report.HasBreakingChanges())
		assert.True(t, report.HasChanges())
	})
}
