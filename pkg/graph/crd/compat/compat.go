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
	"fmt"
	"slices"
	"strings"

	v1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/equality"
)

// CompareVersions compares CRD versions and returns a compatibility report.
// This is a convenience wrapper that extracts schemas from version slices.
// It expects exactly one version in each slice.
// Comparison options, including WithConservativeComparison, are passed to Compare.
func CompareVersions(oldVersions, newVersions []v1.CustomResourceDefinitionVersion, options ...CompareOption) (*Report, error) {
	if len(oldVersions) != 1 || len(newVersions) != 1 {
		return nil, fmt.Errorf("expected exactly one version in each CRD, got %d old and %d new versions",
			len(oldVersions), len(newVersions))
	}

	oldVersion := oldVersions[0]
	newVersion := newVersions[0]

	// Check version names match
	if oldVersion.Name != newVersion.Name {
		return &Report{
			BreakingChanges: []Change{
				{
					Path:       "version",
					ChangeType: TypeChanged,
					OldValue:   oldVersion.Name,
					NewValue:   newVersion.Name,
				},
			},
		}, nil
	}

	// Verify schemas exist
	if oldVersion.Schema == nil || oldVersion.Schema.OpenAPIV3Schema == nil {
		return nil, fmt.Errorf("old version %s has no schema", oldVersion.Name)
	}

	if newVersion.Schema == nil || newVersion.Schema.OpenAPIV3Schema == nil {
		return nil, fmt.Errorf("new version %s has no schema", newVersion.Name)
	}

	// Compare schemas first
	report := Compare(oldVersion.Schema.OpenAPIV3Schema, newVersion.Schema.OpenAPIV3Schema, options...)

	// Check version metadata changes that could break kro
	// Served going from true to false would break API access
	if oldVersion.Served && !newVersion.Served {
		report.AddBreakingChange("version.served", TypeChanged, "true", "false")
	}

	// Status subresource removal would break status updates
	oldHasStatus := oldVersion.Subresources != nil && oldVersion.Subresources.Status != nil
	newHasStatus := newVersion.Subresources != nil && newVersion.Subresources.Status != nil
	if oldHasStatus && !newHasStatus {
		report.AddBreakingChange("version.subresources.status", PropertyRemoved, "", "")
	}

	// Additional printer columns are not part of the schema, so they wouldn't
	// otherwise be caught above. Record any change so the CRD still gets updated.
	if !equality.Semantic.DeepEqual(oldVersion.AdditionalPrinterColumns, newVersion.AdditionalPrinterColumns) {
		report.AddNonBreakingChange("version.additionalPrinterColumns", AdditionalPrinterColumnsChanged, "", "")
	}

	// Adding a selectable field does not break existing objects, but the CRD
	// still has to be patched. Removing one breaks clients that already query
	// with that field selector.
	compareSelectableFields(report, oldVersion.SelectableFields, newVersion.SelectableFields)

	return report, nil
}

func compareSelectableFields(report *Report, oldFields, newFields []v1.SelectableField) {
	oldPaths := selectableFieldPaths(oldFields)
	newPaths := selectableFieldPaths(newFields)

	var removed, added []string
	for path := range oldPaths {
		if _, ok := newPaths[path]; !ok {
			removed = append(removed, path)
		}
	}
	for path := range newPaths {
		if _, ok := oldPaths[path]; !ok {
			added = append(added, path)
		}
	}
	slices.Sort(removed)
	for _, path := range removed {
		report.AddBreakingChange("version.selectableFields", SelectableFieldRemoved, path, "")
	}
	if len(added) > 0 {
		slices.Sort(added)
		report.AddNonBreakingChange("version.selectableFields", SelectableFieldsChanged, "", strings.Join(added, ", "))
	}
}

func selectableFieldPaths(fields []v1.SelectableField) map[string]struct{} {
	paths := make(map[string]struct{}, len(fields))
	for _, field := range fields {
		paths[field.JSONPath] = struct{}{}
	}
	return paths
}
