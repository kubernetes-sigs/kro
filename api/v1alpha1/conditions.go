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

package v1alpha1

import (
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ConditionType is the type of a status condition reported on kro resources.
//
// ConditionType is an open string type, not a schema-validated enum: the API
// server accepts any value in a condition's type field. The constants in this
// package are the condition types kro itself sets on ResourceGraphDefinitions,
// Graphs, and RGD-generated instances, so the same value (for example "Ready")
// can appear for more than one resource kind. Other controllers or future kro
// versions may report additional condition types.
type ConditionType string

func (c ConditionType) String() string { return string(c) }

// ResourceGraphDefinition condition types.
//
// Ready (root)
// ├── GraphRevisionsResolved — all revisions discovered and latest state known
// ├── GraphAccepted          — RGD spec schema and resources are valid
// ├── KindReady              — generated CRD is established
// └── ControllerReady        — instance reconciler is registered and serving
const (
	// RGDConditionTypeGraphAccepted is true when the RGD spec (schema and
	// resource templates) passes validation. False with reason
	// "InvalidResourceGraph" when the spec contains errors.
	RGDConditionTypeGraphAccepted ConditionType = "GraphAccepted"
	// RGDConditionTypeGraphRevisionsResolved is true when all
	// GraphRevisions for this RGD have been discovered, no terminating
	// revisions remain in flight, and the latest revision's state in the
	// in-memory registry is known. Unknown while revisions are settling
	// (terminating GRs still deleting), warming (latest not yet in the
	// cache or registry), or compiling (latest is Pending). False when
	// the latest revision fails compilation.
	RGDConditionTypeGraphRevisionsResolved ConditionType = "GraphRevisionsResolved"
	// RGDConditionTypeKindReady is true when the generated
	// CustomResourceDefinition has been applied and its Established
	// condition is true.
	RGDConditionTypeKindReady ConditionType = "KindReady"
	// RGDConditionTypeControllerReady is true when the instance reconciler
	// for this RGD's generated kind is registered with the dynamic
	// controller and ready to reconcile instances.
	RGDConditionTypeControllerReady ConditionType = "ControllerReady"
)

// Instance built-in condition types. kro computes these on every managed
// instance; author CEL reads them via runtime.condition(schema, 'X').
//
// Ready (root)
// ├── InstanceManaged — finalizers and labels are set
// ├── GraphResolved   — runtime graph is built and resources resolved
// └── ResourcesReady  — every resource is created and ready
//
// WatchesHealthy is reported alongside Ready and does not feed into it.
const (
	// InstanceConditionTypeReady is the root condition on an instance of an
	// RGD-generated kind. It is true only when InstanceManaged, GraphResolved,
	// and ResourcesReady are all true for the current generation; otherwise
	// it mirrors the status, reason, and message of the least healthy of them.
	InstanceConditionTypeReady ConditionType = "Ready"
	// InstanceConditionTypeInstanceManaged is true when kro has set the
	// finalizers and labels it needs to manage the instance. False with
	// reason "ManagementFailed" otherwise.
	InstanceConditionTypeInstanceManaged ConditionType = "InstanceManaged"
	// InstanceConditionTypeGraphResolved is true when the instance's runtime
	// graph has been created and all of its resources resolved. False with
	// reason "ResolutionFailed" otherwise.
	InstanceConditionTypeGraphResolved ConditionType = "GraphResolved"
	// InstanceConditionTypeResourcesReady is true when every resource in the
	// instance's graph has been created and is ready. False with reason
	// "NotReady" while resources are still converging, or "ResourceDeleting"
	// while managed resources are terminating.
	InstanceConditionTypeResourcesReady ConditionType = "ResourcesReady"
	// InstanceConditionTypeWatchesHealthy is true when every kind the instance
	// watches is delivering change events. Unknown with reason
	// "WatchesPending" while a watch is still listing, False with reason
	// "WatchBlocked" when a kind cannot be listed or watched. Not a Ready
	// dependent.
	InstanceConditionTypeWatchesHealthy ConditionType = "WatchesHealthy"
)

// KROBuiltinConditionTypes is the set form of the instance built-in
// condition types, for membership checks.
var KROBuiltinConditionTypes = map[string]struct{}{
	string(InstanceConditionTypeReady):           {},
	string(InstanceConditionTypeInstanceManaged): {},
	string(InstanceConditionTypeGraphResolved):   {},
	string(InstanceConditionTypeResourcesReady):  {},
	string(InstanceConditionTypeWatchesHealthy):  {},
}

// Condition describes one aspect of the observed state of an object managed by
// kro: a ResourceGraphDefinition, Graph, GraphRevision, or an instance of an
// RGD-generated kind. Conditions are reported in the object's status.conditions
// list, which holds at most one entry per Type.
type Condition struct {
	// Type is the type of the Condition
	Type ConditionType `json:"type"`
	// Status of the condition, one of True, False, Unknown.
	Status metav1.ConditionStatus `json:"status"`
	// Last time the condition transitioned from one status to another.
	// +optional
	LastTransitionTime *metav1.Time `json:"lastTransitionTime,omitempty"`
	// The reason for the condition's last transition.
	// +optional
	Reason *string `json:"reason,omitempty"`
	// A human-readable message indicating details about the transition.
	// +optional
	Message *string `json:"message,omitempty"`
	// observedGeneration represents the .metadata.generation that the condition was set based upon.
	// For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date
	// with respect to the current state of the instance.
	// +optional
	// +kubebuilder:validation:Minimum=0
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

func (c *Condition) IsTrue() bool {
	if c == nil {
		return false
	}
	return c.Status == metav1.ConditionTrue
}

func (c *Condition) IsFalse() bool {
	if c == nil {
		return false
	}
	return c.Status == metav1.ConditionFalse
}

func (c *Condition) IsUnknown() bool {
	if c == nil {
		return true
	}
	return c.Status == metav1.ConditionUnknown
}

func (c *Condition) GetStatus() metav1.ConditionStatus {
	if c == nil {
		return metav1.ConditionUnknown
	}
	return c.Status
}

// Conditions is a list of conditions.
//
// +listType=map
// +listMapKey=type
type Conditions []Condition

// Set sets the provided condition into the conditions list, if it exists already the condition is replaced.
func (conditions Conditions) Set(condition Condition) []Condition {
	for i, c := range conditions {
		if c.Type == condition.Type {
			conditions[i] = condition
			return conditions
		}
	}
	return append(conditions, condition)
}

// Has returns true if the conditions list contains the given condition type.
func (conditions Conditions) Has(t ConditionType) bool {
	return slices.ContainsFunc(conditions, func(c Condition) bool {
		return c.Type == t
	})
}
