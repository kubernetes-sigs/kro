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
	"strings"
)

// ChangeType represents the type of schema change
type ChangeType string

const (
	// Breaking change types
	PropertyRemoved              ChangeType = "PROPERTY_REMOVED"
	TypeChanged                  ChangeType = "TYPE_CHANGED"
	RequiredAdded                ChangeType = "REQUIRED_ADDED"
	EnumRestricted               ChangeType = "ENUM_RESTRICTED"
	EnumConstraintAdded          ChangeType = "ENUM_CONSTRAINT_ADDED"
	PatternChanged               ChangeType = "PATTERN_CHANGED"
	PatternAdded                 ChangeType = "PATTERN_ADDED"
	RequiredDefaultRemoved       ChangeType = "REQUIRED_DEFAULT_REMOVED"
	ValidationRulesChanged       ChangeType = "VALIDATION_RULES_CHANGED"
	NullableRemoved              ChangeType = "NULLABLE_REMOVED"
	FormatChanged                ChangeType = "FORMAT_CHANGED"
	AdditionalPropertiesChanged  ChangeType = "ADDITIONAL_PROPERTIES_CHANGED"
	PreserveUnknownFieldsRemoved ChangeType = "PRESERVE_UNKNOWN_FIELDS_REMOVED"
	TopologyChanged              ChangeType = "TOPOLOGY_CHANGED"
	UnclassifiedSchemaChange     ChangeType = "UNCLASSIFIED_SCHEMA_CHANGE"
	SelectableFieldRemoved       ChangeType = "SELECTABLE_FIELD_REMOVED"

	// Breaking - constraint tightened
	MinimumAdded       ChangeType = "MINIMUM_ADDED"
	MinimumIncreased   ChangeType = "MINIMUM_INCREASED"
	MaximumAdded       ChangeType = "MAXIMUM_ADDED"
	MaximumDecreased   ChangeType = "MAXIMUM_DECREASED"
	MinLengthAdded     ChangeType = "MIN_LENGTH_ADDED"
	MinLengthIncreased ChangeType = "MIN_LENGTH_INCREASED"
	MaxLengthAdded     ChangeType = "MAX_LENGTH_ADDED"
	MaxLengthDecreased ChangeType = "MAX_LENGTH_DECREASED"
	MinItemsAdded      ChangeType = "MIN_ITEMS_ADDED"
	MinItemsIncreased  ChangeType = "MIN_ITEMS_INCREASED"
	MaxItemsAdded      ChangeType = "MAX_ITEMS_ADDED"
	MaxItemsDecreased  ChangeType = "MAX_ITEMS_DECREASED"

	// Non-breaking change types
	PropertyAdded                   ChangeType = "PROPERTY_ADDED"
	DescriptionChanged              ChangeType = "DESCRIPTION_CHANGED"
	DefaultChanged                  ChangeType = "DEFAULT_CHANGED"
	RequiredRemoved                 ChangeType = "REQUIRED_REMOVED"
	EnumExpanded                    ChangeType = "ENUM_EXPANDED"
	EnumConstraintRemoved           ChangeType = "ENUM_CONSTRAINT_REMOVED"
	PatternRemoved                  ChangeType = "PATTERN_REMOVED"
	AdditionalPrinterColumnsChanged ChangeType = "ADDITIONAL_PRINTER_COLUMNS_CHANGED"
	SelectableFieldsChanged         ChangeType = "SELECTABLE_FIELDS_CHANGED"
	NullableAdded                   ChangeType = "NULLABLE_ADDED"
	FormatRemoved                   ChangeType = "FORMAT_REMOVED"
	PreserveUnknownFieldsAdded      ChangeType = "PRESERVE_UNKNOWN_FIELDS_ADDED"
	// VersionMetadataChanged covers served/storage/deprecated/deprecationWarning
	// differences on a version. They are never breaking on their own; whether a
	// version may stop being served depends on stored and in-use versions,
	// which the CRD client decides.
	VersionMetadataChanged ChangeType = "VERSION_METADATA_CHANGED"

	// Non-breaking - constraint relaxed
	MinimumRemoved     ChangeType = "MINIMUM_REMOVED"
	MinimumDecreased   ChangeType = "MINIMUM_DECREASED"
	MaximumRemoved     ChangeType = "MAXIMUM_REMOVED"
	MaximumIncreased   ChangeType = "MAXIMUM_INCREASED"
	MinLengthRemoved   ChangeType = "MIN_LENGTH_REMOVED"
	MinLengthDecreased ChangeType = "MIN_LENGTH_DECREASED"
	MaxLengthRemoved   ChangeType = "MAX_LENGTH_REMOVED"
	MaxLengthIncreased ChangeType = "MAX_LENGTH_INCREASED"
	MinItemsRemoved    ChangeType = "MIN_ITEMS_REMOVED"
	MinItemsDecreased  ChangeType = "MIN_ITEMS_DECREASED"
	MaxItemsRemoved    ChangeType = "MAX_ITEMS_REMOVED"
	MaxItemsIncreased  ChangeType = "MAX_ITEMS_INCREASED"
)

// Change represents a single schema change
type Change struct {
	// Path is the JSON path to the changed property
	Path string
	// ChangeType is the type of change
	ChangeType ChangeType
	// OldValue is the string representation of the old value (if applicable)
	OldValue string
	// NewValue is the string representation of the new value (if applicable)
	NewValue string
}

// Report contains the full analysis of schema differences
type Report struct {
	// BreakingChanges are changes that break backward compatibility
	BreakingChanges []Change
	// NonBreakingChanges are changes that maintain backward compatibility
	NonBreakingChanges []Change
}

// IsCompatible returns true if no breaking changes were detected
func (r *Report) IsCompatible() bool {
	return len(r.BreakingChanges) == 0
}

// HasBreakingChanges returns true if breaking changes were detected
func (r *Report) HasBreakingChanges() bool {
	return len(r.BreakingChanges) > 0
}

// HasChanges returns true if any changes were detected
func (r *Report) HasChanges() bool {
	return len(r.BreakingChanges) > 0 || len(r.NonBreakingChanges) > 0
}

const maxBreakingChangesSummary = 3

// String returns a user-friendly summary of breaking changes.
func (r *Report) String() string {
	if !r.HasBreakingChanges() {
		return "no breaking changes"
	}

	changeDescs := make([]string, 0, maxBreakingChangesSummary)

	for i, change := range r.BreakingChanges {
		// Cut off the summary if there are too many breaking changes
		if i >= maxBreakingChangesSummary {
			remaining := len(r.BreakingChanges) - i
			if remaining > 0 {
				changeDescs = append(changeDescs, fmt.Sprintf("and %d more changes", remaining))
			}
			break
		}
		changeDescs = append(changeDescs, change.Description())
	}

	return strings.Join(changeDescs, "; ")
}

// AddBreakingChange adds a breaking change to the result with automatically generated description
func (r *Report) AddBreakingChange(path string, changeType ChangeType, oldValue, newValue string) {
	r.BreakingChanges = append(r.BreakingChanges, Change{
		Path:       path,
		ChangeType: changeType,
		OldValue:   oldValue,
		NewValue:   newValue,
	})
}

// AddNonBreakingChange adds a non-breaking change to the result with automatically generated description
func (r *Report) AddNonBreakingChange(path string, changeType ChangeType, oldValue, newValue string) {
	r.NonBreakingChanges = append(r.NonBreakingChanges, Change{
		Path:       path,
		ChangeType: changeType,
		OldValue:   oldValue,
		NewValue:   newValue,
	})
}

// lastPathComponent extracts the last component from a JSON path
func lastPathComponent(path string) string {
	parts := strings.Split(path, ".")
	if len(parts) == 0 {
		return path
	}
	return parts[len(parts)-1]
}

// Description generates a human-readable description based on the change type
//
//nolint:gocyclo // switch on ChangeType.
func (c Change) Description() string {
	propName := lastPathComponent(c.Path)

	switch c.ChangeType {
	case PropertyRemoved:
		return fmt.Sprintf("Property %s was removed", propName)
	case PropertyAdded:
		if c.NewValue == "required" {
			return fmt.Sprintf("Required property %s was added", propName)
		}
		return fmt.Sprintf("Optional property %s was added", propName)
	case TypeChanged:
		return fmt.Sprintf("Type changed from %s to %s", c.OldValue, c.NewValue)
	case RequiredAdded:
		return fmt.Sprintf("Field %s is newly required", c.NewValue)
	case RequiredRemoved:
		return fmt.Sprintf("Field %s is no longer required", c.OldValue)
	case EnumRestricted:
		return fmt.Sprintf("Enum value %s was removed", c.OldValue)
	case EnumExpanded:
		return fmt.Sprintf("Enum value %s was added", c.NewValue)
	case EnumConstraintAdded:
		return fmt.Sprintf("Enum constraint %s was added", c.NewValue)
	case EnumConstraintRemoved:
		return fmt.Sprintf("Enum constraint %s was removed", c.OldValue)
	case PatternChanged:
		return fmt.Sprintf("Validation pattern changed from %s to %s", c.OldValue, c.NewValue)
	case PatternAdded:
		return fmt.Sprintf("Validation pattern %s was added", c.NewValue)
	case PatternRemoved:
		return fmt.Sprintf("Validation pattern %s was removed", c.OldValue)
	case RequiredDefaultRemoved:
		return fmt.Sprintf("Default value removed from required field %s", c.OldValue)
	case ValidationRulesChanged:
		return fmt.Sprintf("Validation rules changed at %s", c.Path)
	case NullableRemoved:
		return fmt.Sprintf("Nullable values are no longer allowed at %s", c.Path)
	case NullableAdded:
		return fmt.Sprintf("Nullable values are now allowed at %s", c.Path)
	case FormatChanged:
		return fmt.Sprintf("Format changed from %s to %s", c.OldValue, c.NewValue)
	case FormatRemoved:
		return fmt.Sprintf("Format %s was removed", c.OldValue)
	case AdditionalPropertiesChanged:
		return fmt.Sprintf("Additional properties at %s changed and cannot be classified safely", c.Path)
	case PreserveUnknownFieldsRemoved:
		return fmt.Sprintf("Unknown fields are no longer preserved at %s", c.Path)
	case PreserveUnknownFieldsAdded:
		return fmt.Sprintf("Unknown fields are now preserved at %s", c.Path)
	case TopologyChanged:
		return fmt.Sprintf("Kubernetes topology changed at %s", c.Path)
	case UnclassifiedSchemaChange:
		return fmt.Sprintf("Schema field %s changed and cannot be classified safely", c.Path)
	case DescriptionChanged:
		return fmt.Sprintf("Description field was changed from %s to %s", c.OldValue, c.NewValue)
	case DefaultChanged:
		return fmt.Sprintf("Default value was changed from %s to %s", c.OldValue, c.NewValue)
	case AdditionalPrinterColumnsChanged:
		return "Additional printer columns were changed"
	case VersionMetadataChanged:
		return c.versionMetadataDescription(propName)
	case SelectableFieldsChanged:
		return "Selectable fields were changed"
	case SelectableFieldRemoved:
		return fmt.Sprintf("Selectable field %s was removed", c.OldValue)
	default:
		return c.constraintDescription()
	}
}

func (c Change) versionMetadataDescription(field string) string {
	if c.OldValue == "" && c.NewValue == "" {
		return fmt.Sprintf("Version field %s was changed", field)
	}
	return fmt.Sprintf("Version field %s was changed from %s to %s", field, c.OldValue, c.NewValue)
}

func (c Change) constraintDescription() string {
	switch c.ChangeType {
	case MinimumAdded:
		return fmt.Sprintf("Minimum constraint %s was added", c.NewValue)
	case MinimumRemoved:
		return fmt.Sprintf("Minimum constraint %s was removed", c.OldValue)
	case MinimumIncreased:
		return fmt.Sprintf("Minimum was increased from %s to %s", c.OldValue, c.NewValue)
	case MinimumDecreased:
		return fmt.Sprintf("Minimum was decreased from %s to %s", c.OldValue, c.NewValue)
	case MaximumAdded:
		return fmt.Sprintf("Maximum constraint %s was added", c.NewValue)
	case MaximumRemoved:
		return fmt.Sprintf("Maximum constraint %s was removed", c.OldValue)
	case MaximumDecreased:
		return fmt.Sprintf("Maximum was decreased from %s to %s", c.OldValue, c.NewValue)
	case MaximumIncreased:
		return fmt.Sprintf("Maximum was increased from %s to %s", c.OldValue, c.NewValue)
	case MinLengthAdded:
		return fmt.Sprintf("MinLength constraint %s was added", c.NewValue)
	case MinLengthRemoved:
		return fmt.Sprintf("MinLength constraint %s was removed", c.OldValue)
	case MinLengthIncreased:
		return fmt.Sprintf("MinLength was increased from %s to %s", c.OldValue, c.NewValue)
	case MinLengthDecreased:
		return fmt.Sprintf("MinLength was decreased from %s to %s", c.OldValue, c.NewValue)
	case MaxLengthAdded:
		return fmt.Sprintf("MaxLength constraint %s was added", c.NewValue)
	case MaxLengthRemoved:
		return fmt.Sprintf("MaxLength constraint %s was removed", c.OldValue)
	case MaxLengthDecreased:
		return fmt.Sprintf("MaxLength was decreased from %s to %s", c.OldValue, c.NewValue)
	case MaxLengthIncreased:
		return fmt.Sprintf("MaxLength was increased from %s to %s", c.OldValue, c.NewValue)
	case MinItemsAdded:
		return fmt.Sprintf("MinItems constraint %s was added", c.NewValue)
	case MinItemsRemoved:
		return fmt.Sprintf("MinItems constraint %s was removed", c.OldValue)
	case MinItemsIncreased:
		return fmt.Sprintf("MinItems was increased from %s to %s", c.OldValue, c.NewValue)
	case MinItemsDecreased:
		return fmt.Sprintf("MinItems was decreased from %s to %s", c.OldValue, c.NewValue)
	case MaxItemsAdded:
		return fmt.Sprintf("MaxItems constraint %s was added", c.NewValue)
	case MaxItemsRemoved:
		return fmt.Sprintf("MaxItems constraint %s was removed", c.OldValue)
	case MaxItemsDecreased:
		return fmt.Sprintf("MaxItems was decreased from %s to %s", c.OldValue, c.NewValue)
	case MaxItemsIncreased:
		return fmt.Sprintf("MaxItems was increased from %s to %s", c.OldValue, c.NewValue)
	default:
		return fmt.Sprintf("Unknown change to %s", c.Path)
	}
}
