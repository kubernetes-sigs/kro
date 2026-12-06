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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kubernetes-sigs/kro/api/v1alpha1"
	"github.com/kubernetes-sigs/kro/pkg/metadata"
	"github.com/kubernetes-sigs/kro/pkg/simpleschema"
)

// maxSelectableFields is the Kubernetes limit on
// spec.versions[].selectableFields (apiextensions validation.MaxSelectableFields).
const maxSelectableFields = 8

// SynthesizeCRD generates a CustomResourceDefinition for a given API version and kind
// with the provided spec and status schemas.
// scope must be either extv1.NamespaceScoped or extv1.ClusterScoped; defaults to NamespaceScoped.
// selectablePaths are JSONPaths relative to spec (".environment", ".placement.zone")
// for fields marked selectable=true. They are written to the version's selectableFields.
func SynthesizeCRD(group, apiVersion, kind string, spec, status extv1.JSONSchemaProps, statusFieldsOverride bool, scope extv1.ResourceScope, rgSchema *v1alpha1.Schema, selectablePaths []string) (*extv1.CustomResourceDefinition, error) {
	var nameSchema *extv1.JSONSchemaProps
	if rgSchema != nil && rgSchema.Metadata != nil && rgSchema.Metadata.Validation.Name != "" {
		var err error
		nameSchema, err = simpleschema.StringSchemaFromMarkers(rgSchema.Metadata.Validation.Name)
		if err != nil {
			return nil, fmt.Errorf("invalid metadata.validation.name: %w", err)
		}
	}
	schema := newCRDSchema(spec, status, statusFieldsOverride, nameSchema)
	if rgSchema != nil && rgSchema.Validation.Spec != "" {
		specSchema := schema.Properties["spec"]
		if err := simpleschema.ApplyObjectMarkers(rgSchema.Validation.Spec, "spec", &specSchema, schema); err != nil {
			return nil, fmt.Errorf("invalid validation.spec: %w", err)
		}
		schema.Properties["spec"] = specSchema
	}
	selectable, err := specSelectableFields(selectablePaths)
	if err != nil {
		return nil, err
	}
	return newCRD(group, apiVersion, kind, schema, scope, rgSchema, selectable), nil
}

func newCRD(group, apiVersion, kind string, schema *extv1.JSONSchemaProps, scope extv1.ResourceScope, rgSchema *v1alpha1.Schema, selectable []extv1.SelectableField) *extv1.CustomResourceDefinition {
	if scope == "" {
		scope = extv1.NamespaceScoped
	}

	var emptySchema v1alpha1.Schema
	if rgSchema == nil {
		rgSchema = &emptySchema
	}

	pluralKind := metadata.ResolvePlural(kind, rgSchema.Plural)

	objectMeta := metav1.ObjectMeta{
		Name:            fmt.Sprintf("%s.%s", pluralKind, group),
		OwnerReferences: nil, // Injecting owner references is the responsibility of the caller.
	}
	if rgSchema.Metadata != nil {
		if len(rgSchema.Metadata.Labels) > 0 {
			objectMeta.Labels = rgSchema.Metadata.Labels
		}
		if len(rgSchema.Metadata.Annotations) > 0 {
			objectMeta.Annotations = rgSchema.Metadata.Annotations
		}
	}

	return &extv1.CustomResourceDefinition{
		ObjectMeta: objectMeta,
		Spec: extv1.CustomResourceDefinitionSpec{
			Group: group,
			Names: extv1.CustomResourceDefinitionNames{
				Kind:       kind,
				ListKind:   kind + "List",
				Plural:     pluralKind,
				Singular:   strings.ToLower(kind),
				ShortNames: rgSchema.ShortNames,
				Categories: rgSchema.Categories,
			},
			Scope: scope,
			Versions: []extv1.CustomResourceDefinitionVersion{
				{
					Name:    apiVersion,
					Served:  true,
					Storage: true,
					Schema: &extv1.CustomResourceValidation{
						OpenAPIV3Schema: schema,
					},
					Subresources: &extv1.CustomResourceSubresources{
						Status: &extv1.CustomResourceSubresourceStatus{},
					},
					AdditionalPrinterColumns: newCRDAdditionalPrinterColumns(rgSchema.AdditionalPrinterColumns),
					SelectableFields:         selectable,
				},
			},
		},
	}
}

func newCRDSchema(spec, status extv1.JSONSchemaProps, statusFieldsOverride bool, nameSchema *extv1.JSONSchemaProps) *extv1.JSONSchemaProps {
	if status.Properties == nil {
		status.Properties = make(map[string]extv1.JSONSchemaProps)
	}
	// if statusFieldsOverride is true, we will override the status fields with the default ones
	// TODO(a-hilaly): Allow users to override the default status fields.
	if statusFieldsOverride {
		if _, ok := status.Properties["state"]; !ok {
			status.Properties["state"] = defaultStateType
		}
		if _, ok := status.Properties["conditions"]; !ok {
			status.Properties["conditions"] = defaultConditionsType
		}
	}

	metadataSchema := extv1.JSONSchemaProps{Type: "object"}
	if nameSchema != nil {
		metadataSchema.Properties = map[string]extv1.JSONSchemaProps{"name": *nameSchema}
	}

	return &extv1.JSONSchemaProps{
		Type:     "object",
		Required: []string{},
		Properties: map[string]extv1.JSONSchemaProps{
			"apiVersion": {
				Type: "string",
			},
			"kind": {
				Type: "string",
			},
			"metadata": metadataSchema,
			"spec":     spec,
			"status":   status,
		},
	}
}

// specSelectableFields prefixes spec-relative JSONPaths (".environment") into
// CRD selectable fields (".spec.environment"). An empty input returns nil so a
// generated CRD is unchanged when no field is marked selectable.
func specSelectableFields(specPaths []string) ([]extv1.SelectableField, error) {
	if len(specPaths) == 0 {
		return nil, nil
	}

	fields := make([]extv1.SelectableField, 0, len(specPaths))
	seen := make(map[string]struct{}, len(specPaths))
	for _, path := range specPaths {
		if !strings.HasPrefix(path, ".") || strings.ContainsAny(path, "[]") {
			return nil, fmt.Errorf("invalid selectable field path %q", path)
		}
		jsonPath := ".spec" + path
		if _, ok := seen[jsonPath]; ok {
			continue
		}
		seen[jsonPath] = struct{}{}
		fields = append(fields, extv1.SelectableField{JSONPath: jsonPath})
	}
	if len(fields) > maxSelectableFields {
		listed := make([]string, len(fields))
		for i, field := range fields {
			listed[i] = field.JSONPath
		}
		return nil, fmt.Errorf("at most %d selectable fields are allowed, found %d: %s", maxSelectableFields, len(fields), strings.Join(listed, ", "))
	}
	return fields, nil
}

func newCRDAdditionalPrinterColumns(additionalPrinterColumns []extv1.CustomResourceColumnDefinition) []extv1.CustomResourceColumnDefinition {
	if len(additionalPrinterColumns) == 0 {
		return defaultAdditionalPrinterColumns
	}

	return additionalPrinterColumns
}

// SetCRDStatus updates the status schema in a CRD.
// This allows synthesizing a CRD early (with empty status) and updating it later
// after the status schema has been inferred from CEL expressions.
func SetCRDStatus(crd *extv1.CustomResourceDefinition, status extv1.JSONSchemaProps, statusFieldsOverride bool) {
	if status.Properties == nil {
		status.Properties = make(map[string]extv1.JSONSchemaProps)
	}
	if statusFieldsOverride {
		if _, ok := status.Properties["state"]; !ok {
			status.Properties["state"] = defaultStateType
		}
		if _, ok := status.Properties["conditions"]; !ok {
			status.Properties["conditions"] = defaultConditionsType
		}
	}

	// Update the status in the CRD schema
	if len(crd.Spec.Versions) > 0 && crd.Spec.Versions[0].Schema != nil {
		crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["status"] = status
	}
}
