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

	"github.com/kubernetes-sigs/kro/api/v1alpha1"
)

func TestSynthesizeCRD(t *testing.T) {
	tests := []struct {
		name                 string
		group                string
		apiVersion           string
		kind                 string
		spec                 extv1.JSONSchemaProps
		status               extv1.JSONSchemaProps
		statusFieldsOverride bool
		schema               *v1alpha1.Schema
		scope                extv1.ResourceScope
		expectedName         string
		expectedGroup        string
		expectedScope        extv1.ResourceScope
		expectedLabels       map[string]string
		expectedAnnotations  map[string]string
		expectedShortNames   []string
		expectedCategories   []string
		expectedPlural       string
		expectedSingular     string
	}{
		{
			name:                 "standard group and kind - namespaced",
			group:                "kro.com",
			apiVersion:           "v1",
			kind:                 "Widget",
			spec:                 extv1.JSONSchemaProps{Type: "object"},
			status:               extv1.JSONSchemaProps{Type: "object"},
			statusFieldsOverride: true,
			schema:               &v1alpha1.Schema{},
			scope:                extv1.NamespaceScoped,
			expectedName:         "widgets.kro.com",
			expectedGroup:        "kro.com",
			expectedScope:        extv1.NamespaceScoped,
		},
		{
			name:                 "mixes case kind - namespaced",
			group:                "kro.com",
			apiVersion:           "v2",
			kind:                 "DataBase",
			spec:                 extv1.JSONSchemaProps{Type: "object"},
			status:               extv1.JSONSchemaProps{Type: "object"},
			statusFieldsOverride: true,
			schema:               &v1alpha1.Schema{},
			scope:                extv1.NamespaceScoped,
			expectedName:         "databases.kro.com",
			expectedGroup:        "kro.com",
			expectedScope:        extv1.NamespaceScoped,
		},
		{
			name:                 "cluster-scoped kind",
			group:                "kro.com",
			apiVersion:           "v1alpha1",
			kind:                 "ClusterPolicy",
			spec:                 extv1.JSONSchemaProps{Type: "object"},
			status:               extv1.JSONSchemaProps{Type: "object"},
			statusFieldsOverride: true,
			schema:               &v1alpha1.Schema{},
			scope:                extv1.ClusterScoped,
			expectedName:         "clusterpolicies.kro.com",
			expectedGroup:        "kro.com",
			expectedScope:        extv1.ClusterScoped,
		},
		{
			name:                 "with labels and annotations",
			group:                "kro.com",
			apiVersion:           "v1",
			kind:                 "Widget",
			spec:                 extv1.JSONSchemaProps{Type: "object"},
			status:               extv1.JSONSchemaProps{Type: "object"},
			statusFieldsOverride: true,
			scope:                extv1.NamespaceScoped,
			schema: &v1alpha1.Schema{
				Metadata: &v1alpha1.CRDMetadata{
					Labels: map[string]string{
						"environment": "test",
					},
					Annotations: map[string]string{
						"description": "Widget CRD",
					},
				},
			},
			expectedName:  "widgets.kro.com",
			expectedGroup: "kro.com",
			expectedScope: extv1.NamespaceScoped,
			expectedLabels: map[string]string{
				"environment": "test",
			},
			expectedAnnotations: map[string]string{
				"description": "Widget CRD",
			},
		},
		{
			name:                 "with empty labels and annotations",
			group:                "kro.com",
			apiVersion:           "v1",
			kind:                 "Widget",
			spec:                 extv1.JSONSchemaProps{Type: "object"},
			status:               extv1.JSONSchemaProps{Type: "object"},
			statusFieldsOverride: true,
			scope:                extv1.NamespaceScoped,
			schema: &v1alpha1.Schema{
				Metadata: &v1alpha1.CRDMetadata{
					Labels:      map[string]string{},
					Annotations: map[string]string{},
				},
			},
			expectedName:  "widgets.kro.com",
			expectedGroup: "kro.com",
			expectedScope: extv1.NamespaceScoped,
		},
		{
			name:                 "with short names and categories",
			group:                "kro.com",
			apiVersion:           "v1",
			kind:                 "WebApplication",
			spec:                 extv1.JSONSchemaProps{Type: "object"},
			status:               extv1.JSONSchemaProps{Type: "object"},
			statusFieldsOverride: true,
			scope:                extv1.NamespaceScoped,
			schema: &v1alpha1.Schema{
				ShortNames: []string{"wa"},
				Categories: []string{"platform"},
			},
			expectedName:       "webapplications.kro.com",
			expectedGroup:      "kro.com",
			expectedScope:      extv1.NamespaceScoped,
			expectedShortNames: []string{"wa"},
			expectedCategories: []string{"platform"},
		},
		{
			name:                 "declared plural overrides the derived one",
			group:                "kro.com",
			apiVersion:           "v1",
			kind:                 "PodInfo",
			spec:                 extv1.JSONSchemaProps{Type: "object"},
			status:               extv1.JSONSchemaProps{Type: "object"},
			statusFieldsOverride: true,
			schema:               &v1alpha1.Schema{Plural: "podinfos"},
			scope:                extv1.NamespaceScoped,
			expectedName:         "podinfos.kro.com",
			expectedGroup:        "kro.com",
			expectedScope:        extv1.NamespaceScoped,
			expectedPlural:       "podinfos",
			expectedSingular:     "podinfo",
		},
		{
			name:                 "derived plural is used when none is declared",
			group:                "kro.com",
			apiVersion:           "v1",
			kind:                 "PodInfo",
			spec:                 extv1.JSONSchemaProps{Type: "object"},
			status:               extv1.JSONSchemaProps{Type: "object"},
			statusFieldsOverride: true,
			schema:               &v1alpha1.Schema{},
			scope:                extv1.NamespaceScoped,
			expectedName:         "podinfoes.kro.com",
			expectedGroup:        "kro.com",
			expectedScope:        extv1.NamespaceScoped,
			expectedPlural:       "podinfoes",
			expectedSingular:     "podinfo",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			crd, err := SynthesizeCRD(tt.group, tt.apiVersion, tt.kind, tt.spec, tt.status, tt.statusFieldsOverride, tt.scope, tt.schema, nil)
			require.NoError(t, err)

			assert.Equal(t, tt.expectedName, crd.Name)
			assert.Equal(t, tt.expectedGroup, crd.Spec.Group)
			assert.Equal(t, tt.kind, crd.Spec.Names.Kind)
			assert.Equal(t, tt.kind+"List", crd.Spec.Names.ListKind)
			assert.Equal(t, tt.expectedShortNames, crd.Spec.Names.ShortNames)
			assert.Equal(t, tt.expectedCategories, crd.Spec.Names.Categories)
			if tt.expectedPlural != "" {
				assert.Equal(t, tt.expectedPlural, crd.Spec.Names.Plural)
				assert.Equal(t, tt.expectedSingular, crd.Spec.Names.Singular)
			}

			require.Len(t, crd.Spec.Versions, 1)
			version := crd.Spec.Versions[0]
			assert.Equal(t, tt.apiVersion, version.Name)
			assert.True(t, version.Served)
			assert.True(t, version.Storage)

			require.NotNil(t, version.Schema)
			require.NotNil(t, version.Schema.OpenAPIV3Schema)

			require.NotNil(t, version.Subresources)
			require.NotNil(t, version.Subresources.Status)

			assert.Equal(t, tt.expectedScope, crd.Spec.Scope)
			assert.Equal(t, defaultAdditionalPrinterColumns, version.AdditionalPrinterColumns)

			if tt.expectedLabels == nil {
				assert.Nil(t, crd.Labels)
			} else {
				require.NotNil(t, crd.Labels)
				assert.Equal(t, tt.expectedLabels, crd.Labels)
			}

			if tt.expectedAnnotations == nil {
				assert.Nil(t, crd.Annotations)
			} else {
				require.NotNil(t, crd.Annotations)
				assert.Equal(t, tt.expectedAnnotations, crd.Annotations)
			}
		})
	}
}

func TestSynthesizeCRDNameValidation(t *testing.T) {
	for _, tt := range []struct {
		name   string
		schema *v1alpha1.Schema
	}{
		{name: "nil schema"},
		{name: "absent metadata", schema: &v1alpha1.Schema{}},
		{name: "absent validation", schema: &v1alpha1.Schema{Metadata: &v1alpha1.CRDMetadata{}}},
		{name: "empty validation", schema: &v1alpha1.Schema{Metadata: &v1alpha1.CRDMetadata{Validation: v1alpha1.MetadataValidation{}}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			withoutValidation, err := SynthesizeCRD(
				"example.com", "v1", "Widget",
				extv1.JSONSchemaProps{Type: "object"}, extv1.JSONSchemaProps{Type: "object"},
				false, extv1.NamespaceScoped, tt.schema, nil,
			)
			require.NoError(t, err)
			metadataSchema := withoutValidation.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["metadata"]
			assert.Nil(t, metadataSchema.Properties, "absent validation.name must preserve the generated schema")
		})
	}

	validatedSchema := &v1alpha1.Schema{
		Metadata: &v1alpha1.CRDMetadata{
			Validation:  v1alpha1.MetadataValidation{Name: "maxLength=30"},
			Labels:      map[string]string{"environment": "test"},
			Annotations: map[string]string{"description": "Widget CRD"},
		},
	}
	withValidation, err := SynthesizeCRD(
		"example.com", "v1", "Widget",
		extv1.JSONSchemaProps{Type: "object"}, extv1.JSONSchemaProps{Type: "object"},
		false, extv1.ClusterScoped, validatedSchema, nil,
	)
	require.NoError(t, err)
	metadataSchema := withValidation.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["metadata"]
	nameSchema, ok := metadataSchema.Properties["name"]
	require.True(t, ok)
	assert.Equal(t, "string", nameSchema.Type)
	require.NotNil(t, nameSchema.MaxLength)
	assert.EqualValues(t, 30, *nameSchema.MaxLength)
	assert.Equal(t, validatedSchema.Metadata.Labels, withValidation.Labels)
	assert.Equal(t, validatedSchema.Metadata.Annotations, withValidation.Annotations)
	assert.Equal(t, extv1.ClusterScoped, withValidation.Spec.Scope)

	validatedSchema.Metadata.Validation.Name = "required=true"
	_, err = SynthesizeCRD(
		"example.com", "v1", "Widget",
		extv1.JSONSchemaProps{Type: "object"}, extv1.JSONSchemaProps{Type: "object"},
		false, extv1.NamespaceScoped, validatedSchema, nil,
	)
	require.ErrorContains(t, err, "invalid metadata.validation.name")
}

func TestSynthesizeCRDSpecValidation(t *testing.T) {
	synthesize := func(t *testing.T, rgSchema *v1alpha1.Schema) (*extv1.CustomResourceDefinition, error) {
		t.Helper()
		spec := extv1.JSONSchemaProps{
			Type:       "object",
			Properties: map[string]extv1.JSONSchemaProps{"name": {Type: "string"}},
			Required:   []string{"name"},
		}
		return SynthesizeCRD(
			"example.com", "v1", "Widget",
			spec, extv1.JSONSchemaProps{Type: "object"},
			false, extv1.NamespaceScoped, rgSchema, nil,
		)
	}

	t.Run("without validation.spec the schema is unchanged", func(t *testing.T) {
		crd, err := synthesize(t, &v1alpha1.Schema{})
		require.NoError(t, err)
		root := crd.Spec.Versions[0].Schema.OpenAPIV3Schema
		assert.Empty(t, root.Required)
		assert.Empty(t, root.Properties["spec"].XValidations)
	})

	t.Run("markers apply to spec", func(t *testing.T) {
		crd, err := synthesize(t, &v1alpha1.Schema{
			Validation: v1alpha1.SchemaValidation{Spec: `required=true validation="self.name != 'admin'"`},
		})
		require.NoError(t, err)
		root := crd.Spec.Versions[0].Schema.OpenAPIV3Schema
		assert.Equal(t, []string{"spec"}, root.Required)
		spec := root.Properties["spec"]
		require.Len(t, spec.XValidations, 1)
		assert.Equal(t, "self.name != 'admin'", spec.XValidations[0].Rule)
		// The spec's own fields are kept.
		assert.Equal(t, []string{"name"}, spec.Required)
		assert.Contains(t, spec.Properties, "name")
	})

	t.Run("required drops the default on spec", func(t *testing.T) {
		// spec gets default {} when all its fields are optional and some have
		// defaults. With it, the API server would fill in an omitted spec.
		spec := extv1.JSONSchemaProps{
			Type:       "object",
			Properties: map[string]extv1.JSONSchemaProps{"replicas": {Type: "integer", Default: &extv1.JSON{Raw: []byte("1")}}},
			Default:    &extv1.JSON{Raw: []byte("{}")},
		}
		crd, err := SynthesizeCRD(
			"example.com", "v1", "Widget",
			spec, extv1.JSONSchemaProps{Type: "object"},
			false, extv1.NamespaceScoped,
			&v1alpha1.Schema{Validation: v1alpha1.SchemaValidation{Spec: "required=true"}},
			nil,
		)
		require.NoError(t, err)
		root := crd.Spec.Versions[0].Schema.OpenAPIV3Schema
		assert.Equal(t, []string{"spec"}, root.Required)
		assert.Nil(t, root.Properties["spec"].Default)
		// Field defaults are kept, so an empty spec is still filled in.
		assert.NotNil(t, root.Properties["spec"].Properties["replicas"].Default)
	})

	t.Run("unsupported markers are rejected", func(t *testing.T) {
		_, err := synthesize(t, &v1alpha1.Schema{
			Validation: v1alpha1.SchemaValidation{Spec: "maxLength=3"},
		})
		require.ErrorContains(t, err, "invalid validation.spec")
	})
}

func TestNewCRD(t *testing.T) {
	tests := []struct {
		name                   string
		group                  string
		apiVersion             string
		kind                   string
		scope                  extv1.ResourceScope
		printerColumns         []extv1.CustomResourceColumnDefinition
		shortNames             []string
		categories             []string
		expectedName           string
		expectedKind           string
		expectedPlural         string
		expectedSingular       string
		expectedScope          extv1.ResourceScope
		expectedPrinterColumns []extv1.CustomResourceColumnDefinition
		expectedShortNames     []string
		expectedCategories     []string
	}{
		{
			name:                   "basic example - namespaced",
			group:                  "kro.com",
			apiVersion:             "v1",
			kind:                   "Test",
			scope:                  extv1.NamespaceScoped,
			expectedName:           "tests.kro.com",
			expectedKind:           "Test",
			expectedPlural:         "tests",
			expectedSingular:       "test",
			expectedScope:          extv1.NamespaceScoped,
			expectedPrinterColumns: defaultAdditionalPrinterColumns,
		},
		{
			name:                   "cluster-scoped kind",
			group:                  "kro.com",
			apiVersion:             "v1",
			kind:                   "ClusterPolicy",
			scope:                  extv1.ClusterScoped,
			expectedName:           "clusterpolicies.kro.com",
			expectedKind:           "ClusterPolicy",
			expectedPlural:         "clusterpolicies",
			expectedSingular:       "clusterpolicy",
			expectedScope:          extv1.ClusterScoped,
			expectedPrinterColumns: defaultAdditionalPrinterColumns,
		},
		{
			name:                   "uppercase kind",
			group:                  "kro.com",
			apiVersion:             "v2beta1",
			kind:                   "CONFIG",
			scope:                  extv1.NamespaceScoped,
			expectedName:           "configs.kro.com",
			expectedKind:           "CONFIG",
			expectedPlural:         "configs",
			expectedSingular:       "config",
			expectedScope:          extv1.NamespaceScoped,
			expectedPrinterColumns: defaultAdditionalPrinterColumns,
		},
		{
			name:                   "mixed case kind",
			group:                  "kro.com",
			apiVersion:             "v2beta1",
			kind:                   "WebHook",
			scope:                  extv1.NamespaceScoped,
			expectedName:           "webhooks.kro.com",
			expectedKind:           "WebHook",
			expectedPlural:         "webhooks",
			expectedSingular:       "webhook",
			expectedScope:          extv1.NamespaceScoped,
			expectedPrinterColumns: defaultAdditionalPrinterColumns,
		},
		{
			name:                   "non nil empty printer columns",
			group:                  "kro.com",
			apiVersion:             "v2beta1",
			kind:                   "WebHook",
			scope:                  extv1.NamespaceScoped,
			printerColumns:         []extv1.CustomResourceColumnDefinition{},
			expectedName:           "webhooks.kro.com",
			expectedKind:           "WebHook",
			expectedPlural:         "webhooks",
			expectedSingular:       "webhook",
			expectedScope:          extv1.NamespaceScoped,
			expectedPrinterColumns: defaultAdditionalPrinterColumns,
		},
		{
			name:       "custom printer columns",
			group:      "kro.com",
			apiVersion: "v2beta1",
			kind:       "WebHook",
			scope:      extv1.NamespaceScoped,
			printerColumns: []extv1.CustomResourceColumnDefinition{
				{
					Name:     "Available replicas",
					Type:     "integer",
					JSONPath: ".status.availableReplicas",
				},
				{
					Name:     "Image",
					Type:     "string",
					JSONPath: ".spec.image",
				},
			},
			expectedName:     "webhooks.kro.com",
			expectedKind:     "WebHook",
			expectedPlural:   "webhooks",
			expectedSingular: "webhook",
			expectedScope:    extv1.NamespaceScoped,
			expectedPrinterColumns: []extv1.CustomResourceColumnDefinition{
				{
					Name:     "Available replicas",
					Type:     "integer",
					JSONPath: ".status.availableReplicas",
				},
				{
					Name:     "Image",
					Type:     "string",
					JSONPath: ".spec.image",
				},
			},
		},
		{
			name:                   "short names",
			group:                  "kro.com",
			apiVersion:             "v1",
			kind:                   "WebApplication",
			scope:                  extv1.NamespaceScoped,
			shortNames:             []string{"wa", "webapp"},
			expectedName:           "webapplications.kro.com",
			expectedKind:           "WebApplication",
			expectedPlural:         "webapplications",
			expectedSingular:       "webapplication",
			expectedScope:          extv1.NamespaceScoped,
			expectedPrinterColumns: defaultAdditionalPrinterColumns,
			expectedShortNames:     []string{"wa", "webapp"},
		},
		{
			name:                   "categories",
			group:                  "kro.com",
			apiVersion:             "v1",
			kind:                   "WebApplication",
			scope:                  extv1.NamespaceScoped,
			categories:             []string{"all", "kro"},
			expectedName:           "webapplications.kro.com",
			expectedKind:           "WebApplication",
			expectedPlural:         "webapplications",
			expectedSingular:       "webapplication",
			expectedScope:          extv1.NamespaceScoped,
			expectedPrinterColumns: defaultAdditionalPrinterColumns,
			expectedCategories:     []string{"all", "kro"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			schema := &extv1.JSONSchemaProps{Type: "object"}
			crd := newCRD(tt.group, tt.apiVersion, tt.kind, schema, tt.scope, &v1alpha1.Schema{
				AdditionalPrinterColumns: tt.printerColumns,
				ShortNames:               tt.shortNames,
				Categories:               tt.categories,
			}, nil)

			assert.Equal(t, tt.expectedName, crd.Name)
			assert.Equal(t, tt.group, crd.Spec.Group)
			assert.Equal(t, tt.expectedKind, crd.Spec.Names.Kind)
			assert.Equal(t, tt.expectedKind+"List", crd.Spec.Names.ListKind)
			assert.Equal(t, tt.expectedPlural, crd.Spec.Names.Plural)
			assert.Equal(t, tt.expectedSingular, crd.Spec.Names.Singular)
			assert.Equal(t, tt.expectedShortNames, crd.Spec.Names.ShortNames)
			assert.Equal(t, tt.expectedCategories, crd.Spec.Names.Categories)

			assert.Equal(t, tt.expectedScope, crd.Spec.Scope)

			require.Len(t, crd.Spec.Versions, 1)
			assert.Equal(t, tt.apiVersion, crd.Spec.Versions[0].Name)
			assert.Equal(t, schema, crd.Spec.Versions[0].Schema.OpenAPIV3Schema)
			assert.Equal(t, tt.expectedPrinterColumns, crd.Spec.Versions[0].AdditionalPrinterColumns)
			assert.Nil(t, crd.Spec.Versions[0].SelectableFields)

			assert.Nil(t, crd.OwnerReferences)
		})
	}
}

func TestNewCRDSchema(t *testing.T) {
	tests := []struct {
		name                    string
		spec                    extv1.JSONSchemaProps
		status                  extv1.JSONSchemaProps
		statusFieldsOverride    bool
		expectedStateField      bool
		expectedConditionsField bool
	}{
		{
			name:                    "with override enabled and empty status",
			spec:                    extv1.JSONSchemaProps{Type: "object"},
			status:                  extv1.JSONSchemaProps{Type: "object"},
			statusFieldsOverride:    true,
			expectedStateField:      true,
			expectedConditionsField: true,
		},
		{
			name:                    "with override disabled",
			spec:                    extv1.JSONSchemaProps{Type: "object"},
			status:                  extv1.JSONSchemaProps{Type: "object"},
			statusFieldsOverride:    false,
			expectedStateField:      false,
			expectedConditionsField: false,
		},
		{
			name: "with existing status properties and override enabled",
			spec: extv1.JSONSchemaProps{Type: "object"},
			status: extv1.JSONSchemaProps{Type: "object", Properties: map[string]extv1.JSONSchemaProps{
				"state": {
					Type:        "string",
					Description: "Custom state filed",
				},
				"customField": {Type: "string"},
			}},
			statusFieldsOverride:    true,
			expectedStateField:      true,
			expectedConditionsField: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			schema := newCRDSchema(tt.spec, tt.status, tt.statusFieldsOverride, nil)

			assert.Equal(t, "object", schema.Type)
			require.NotNil(t, schema.Properties)

			assert.Contains(t, schema.Properties, "apiVersion")
			assert.Contains(t, schema.Properties, "kind")
			assert.Contains(t, schema.Properties, "metadata")
			assert.Contains(t, schema.Properties, "spec")
			assert.Contains(t, schema.Properties, "status")

			assert.Equal(t, tt.spec, schema.Properties["spec"])

			statusProps := schema.Properties["status"]
			require.NotNil(t, statusProps.Properties)

			if tt.expectedStateField {
				assert.Contains(t, statusProps.Properties, "state")
				assert.Equal(t, defaultConditionsType, statusProps.Properties["conditions"])
			}

			if tt.status.Properties != nil {
				if customField, exists := tt.status.Properties["customField"]; exists {
					assert.Contains(t, statusProps.Properties, "customField")
					assert.Equal(t, customField, statusProps.Properties["customField"])
				}
			}

		})
	}
}

func TestSynthesizeCRDSelectableFields(t *testing.T) {
	spec := extv1.JSONSchemaProps{Type: "object"}
	status := extv1.JSONSchemaProps{Type: "object"}
	synthesize := func(t *testing.T, paths []string) (*extv1.CustomResourceDefinition, error) {
		t.Helper()
		return SynthesizeCRD(
			"example.com", "v1alpha1", "Application",
			spec, status, false, extv1.NamespaceScoped, &v1alpha1.Schema{},
			paths,
		)
	}

	t.Run("spec paths are prefixed", func(t *testing.T) {
		got, err := synthesize(t, []string{".region", ".environment", ".placement.zone"})
		require.NoError(t, err)
		assert.Equal(t, []extv1.SelectableField{
			{JSONPath: ".spec.region"},
			{JSONPath: ".spec.environment"},
			{JSONPath: ".spec.placement.zone"},
		}, got.Spec.Versions[0].SelectableFields)
	})

	t.Run("no paths leaves selectableFields unset", func(t *testing.T) {
		got, err := synthesize(t, nil)
		require.NoError(t, err)
		assert.Nil(t, got.Spec.Versions[0].SelectableFields)
	})

	t.Run("duplicate paths collapse", func(t *testing.T) {
		got, err := synthesize(t, []string{".environment", ".environment"})
		require.NoError(t, err)
		assert.Equal(t, []extv1.SelectableField{
			{JSONPath: ".spec.environment"},
		}, got.Spec.Versions[0].SelectableFields)
	})

	t.Run("more than 8 paths is rejected", func(t *testing.T) {
		_, err := synthesize(t, []string{".a", ".b", ".c", ".d", ".e", ".f", ".g", ".h", ".i"})
		require.ErrorContains(t, err, "at most 8 selectable fields are allowed, found 9")
	})

	t.Run("a path without a leading dot is rejected", func(t *testing.T) {
		_, err := synthesize(t, []string{"environment"})
		require.ErrorContains(t, err, `invalid selectable field path "environment"`)
	})

	t.Run("array notation is rejected", func(t *testing.T) {
		_, err := synthesize(t, []string{".items[0].name"})
		require.ErrorContains(t, err, "invalid selectable field path")
	})
}
