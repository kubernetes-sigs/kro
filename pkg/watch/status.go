// Copyright 2026 The Kubernetes Authors.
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

package watch

import (
	"slices"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Compare copies of ObjectMeta. A resync, replacement, metadata mutation or
// change of main-resource field ownership must still wake the owner.
func unchangedGenerationAndMetadata(old, next metav1.ObjectMeta) bool {
	if old.UID == "" || old.UID != next.UID || old.Generation < 1 || old.Generation != next.Generation ||
		old.ResourceVersion == "" || next.ResourceVersion == "" || old.ResourceVersion == next.ResourceVersion {
		return false
	}
	old.ResourceVersion, next.ResourceVersion = "", ""
	old.ManagedFields = mainResourceFields(old.ManagedFields)
	next.ManagedFields = mainResourceFields(next.ManagedFields)
	return apiequality.Semantic.DeepEqual(old, next)
}

func mainResourceFields(fields []metav1.ManagedFieldsEntry) []metav1.ManagedFieldsEntry {
	isStatus := func(f metav1.ManagedFieldsEntry) bool { return f.Subresource == "status" }
	if !slices.ContainsFunc(fields, isStatus) {
		return fields
	}
	return slices.DeleteFunc(slices.Clone(fields), isStatus)
}
