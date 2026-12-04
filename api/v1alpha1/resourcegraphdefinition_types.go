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
	"bytes"
	"strings"

	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// ResourceGraphDefinitionSpec defines the desired state of ResourceGraphDefinition.
// It contains the schema for instances (defining the CRD structure) and the list of
// Kubernetes resources that make up the graph.
type ResourceGraphDefinitionSpec struct {
	// Rollout controls how instances of this ResourceGraphDefinition adopt new
	// graph revisions. It is policy, not graph content: changing it does not
	// issue a new GraphRevision.
	//
	// Requires the GraphRevisionPinning feature gate.
	//
	// +kubebuilder:validation:Optional
	Rollout *Rollout `json:"rollout,omitempty"`
	// Schema defines the structure of instances created from this ResourceGraphDefinition.
	// It specifies the API version, kind, and fields (spec/status) for the generated CRD.
	// Use SimpleSchema syntax to define the instance schema concisely.
	//
	// +kubebuilder:validation:Required
	Schema *Schema `json:"schema,omitempty"`
	// Resources is the list of Kubernetes resources that will be created and managed
	// for each instance. Resources can reference each other using CEL expressions,
	// creating a dependency graph that determines creation order.
	//
	// +kubebuilder:validation:Optional
	Resources []*Resource `json:"resources,omitempty"`
}

// Rollout controls how instances adopt new graph revisions.
type Rollout struct {
	// Strategy selects the rollout strategy for instances of this
	// ResourceGraphDefinition.
	//
	// "Latest" (the default) reconciles every instance against the most
	// recent graph revision. "Manual" keeps each instance on the revision it
	// already reconciled against until the kro.run/graph-revision annotation
	// moves it.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=Latest
	Strategy RolloutStrategy `json:"strategy,omitempty"`
}

// RolloutStrategy selects how instances adopt new graph revisions.
//
// +kubebuilder:validation:Enum=Latest;Manual
type RolloutStrategy string

const (
	// RolloutStrategyLatest reconciles every instance against the latest
	// graph revision as soon as it is issued.
	RolloutStrategyLatest RolloutStrategy = "Latest"
	// RolloutStrategyManual keeps every instance on the graph revision it
	// last reconciled against until it is moved explicitly.
	RolloutStrategyManual RolloutStrategy = "Manual"
)

// Schema defines the structure and behavior of instances created from a ResourceGraphDefinition.
// It specifies the API group, version, and kind for the generated CRD, along with the
// spec and status schemas using SimpleSchema syntax. You can also define custom types,
// validation rules, and printer columns.
//
// +kubebuilder:validation:XValidation:rule="self.apiVersion == oldSelf.apiVersion || (has(self.previousVersions) && self.previousVersions.exists(v, v.apiVersion == oldSelf.apiVersion)) || (has(oldSelf.previousVersions) && oldSelf.previousVersions.exists(v, v.apiVersion == self.apiVersion))",message="apiVersion may only change when its previous value is listed under previousVersions"
type Schema struct {
	// Kind is the name of the custom resource type that will be created.
	// This becomes the kind field of the generated CRD and must be a valid Kubernetes kind name
	// (PascalCase, starting with a capital letter). This field is immutable after creation.
	// Example: "WebApplication", "Database", "MicroService"
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^[A-Z][a-zA-Z0-9]{0,62}$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="kind is immutable"
	Kind string `json:"kind,omitempty"`
	// Plural is the plural form of Kind used as the resource name in the generated
	// CRD, forming its name as "<plural>.<group>". If omitted, it is derived by
	// pluralizing the lowercased kind, which follows English rules and is not always
	// what you would expect or might even not be correct. (For example: "PodInfo" becomes "podinfoes").
	// Set this explicitly to override the generated value.
	// This field is immutable after creation! It cannot be changed again.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="plural is immutable"
	Plural string `json:"plural,omitempty"`
	// APIVersion is the version identifier for the generated CRD, and the
	// version instances are stored under (the "hub" version).
	// Must follow Kubernetes versioning conventions (v1, v1alpha1, v1beta1, etc.).
	// It may only move forward in Kubernetes version priority, and only with
	// the MultiVersionSchema feature gate enabled; the controller rejects any
	// other change. The previous hub must be listed under previousVersions
	// until no object is stored under it.
	// Example: "v1alpha1", "v1", "v2beta1"
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^v[0-9]+(alpha[0-9]+|beta[0-9]+)?$`
	APIVersion string `json:"apiVersion,omitempty"`
	// Group is the API group for the generated CRD. Together with APIVersion and Kind,
	// it forms the complete GVK (Group-Version-Kind) identifier.
	// If omitted, defaults to "kro.run". This field is immutable after creation.
	// Example: "mycompany.io", "databases.example.com"
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default="kro.run"
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="group is immutable"
	Group string `json:"group,omitempty"`
	// Spec defines the schema for the instance's spec section using SimpleSchema syntax.
	// This becomes the OpenAPI schema for instances of the generated CRD.
	// Use SimpleSchema's concise syntax to define fields, types, defaults, and validations.
	// Markers are space-separated after a single "|" separator.
	// Example: {"replicas": "integer | default=1 minimum=1 maximum=10"}
	Spec runtime.RawExtension `json:"spec,omitempty"`

	// Types is a map of custom type definitions that can be referenced in the Spec.
	// This allows you to define reusable complex types using SimpleSchema syntax.
	// Reference custom types in Spec using the type name.
	// Example: {"Server": {"host": "string", "port": "integer"}}
	Types runtime.RawExtension `json:"types,omitempty"`

	// Status defines the schema for the instance's status section using SimpleSchema syntax.
	// Unlike spec, status fields use CEL expressions to project values from underlying resources.
	// This allows you to surface important information from managed resources at the instance level.
	// Example: {"connectionName": "${database.status.connectionName}", "endpoint": "${service.status.loadBalancer.ingress[0].hostname}"}
	Status runtime.RawExtension `json:"status,omitempty"`

	// Scope determines whether the generated instance CRD is Namespaced or Cluster scoped.
	// Defaults to Namespaced to preserve existing behaviour. This field is immutable after creation.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:default="Namespaced"
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="scope is immutable"
	Scope ResourceScope `json:"scope,omitempty"`

	// AdditionalPrinterColumns defines additional printer columns
	// that will be passed down to the created CRD. If set, no
	// default printer columns will be added to the created CRD,
	// and if default printer columns need to be retained, they
	// need to be added explicitly.
	//
	// +kubebuilder:validation:Optional
	AdditionalPrinterColumns []extv1.CustomResourceColumnDefinition `json:"additionalPrinterColumns,omitempty"`

	// ShortNames are aliases for the generated CRD that can be used with kubectl.
	// Example: ["wa", "webapp"] allows `kubectl get wa` or `kubectl get webapp` instead of `kubectl get webapplications`.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:items:Pattern=`^[a-z]([-a-z0-9]*[a-z0-9])?$`
	// +listType=set
	ShortNames []string `json:"shortNames,omitempty"`

	// Categories is a list of grouped resources this custom resource belongs to.
	// Resources in a category can be retrieved together with `kubectl get <category>`.
	// Example: ["kro"] makes instances appear in `kubectl get kro`.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:items:Pattern=`^[a-z]([-a-z0-9]*[a-z0-9])?$`
	// +listType=set
	Categories []string `json:"categories,omitempty"`

	// Metadata configures instance metadata validation and metadata applied to the generated CRD.
	// +kubebuilder:validation:Optional
	Metadata *CRDMetadata `json:"metadata,omitempty"`
	// Validation defines constraints on instance fields.
	// +kubebuilder:validation:Optional
	Validation SchemaValidation `json:"validation,omitempty,omitzero"`

	// PreviousVersions declares additional, read-only versions of the
	// generated CRD that the API server keeps serving while objects stored
	// under them are migrated to apiVersion. Every previous version must have
	// a lower Kubernetes version priority than apiVersion.
	//
	// kro converts between versions with strategy None: the stored object is
	// served verbatim under every version, so a previous version's schema must
	// accept what the hub schema stores.
	//
	// Requires the MultiVersionSchema feature gate.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MaxItems=32
	// +listType=map
	// +listMapKey=apiVersion
	PreviousVersions []PreviousSchemaVersion `json:"previousVersions,omitempty"`
}

// SchemaValidation defines constraints on instance fields.
type SchemaValidation struct {
	// Spec constrains the instance spec object using marker-only SimpleSchema syntax.
	// Supported markers are required, description, immutable, and validation.
	// Example: "required=true"
	// +kubebuilder:validation:Optional
	Spec string `json:"spec,omitempty"`
}

// PreviousSchemaVersion is one additional served version of the generated CRD.
type PreviousSchemaVersion struct {
	// APIVersion is this version's identifier. It must differ from, and have a
	// lower Kubernetes version priority than, schema.apiVersion.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^v[0-9]+(alpha[0-9]+|beta[0-9]+)?$`
	APIVersion string `json:"apiVersion"`

	// Served controls whether the API server serves this version. Defaults to
	// true. A version may only stop being served once nothing is stored under
	// it and no pinned graph revision still uses it.
	//
	// +kubebuilder:default=true
	Served *bool `json:"served,omitempty"`

	// Deprecated marks this version deprecated. kubectl warns on every request
	// to a deprecated version.
	//
	// +kubebuilder:validation:Optional
	Deprecated bool `json:"deprecated,omitempty"`

	// DeprecationWarning replaces the default deprecation warning. Ignored
	// unless Deprecated is set.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MaxLength=256
	DeprecationWarning string `json:"deprecationWarning,omitempty"`

	// Spec is this version's instance spec in SimpleSchema syntax, with the
	// same grammar as schema.spec.
	Spec runtime.RawExtension `json:"spec,omitempty"`

	// Types holds the custom type definitions referenced by this version's
	// Spec and Status. Previous versions carry their own types because the
	// hub's types evolve with the hub schema.
	Types runtime.RawExtension `json:"types,omitempty"`

	// Status declares this version's instance status fields in SimpleSchema
	// syntax — type declarations, not the CEL expressions schema.status uses.
	// Omit it to reuse the status schema inferred for the hub version.
	Status runtime.RawExtension `json:"status,omitempty"`
}

// CRDMetadata configures instance metadata validation and metadata applied to the generated CRD.
type CRDMetadata struct {
	// Validation defines constraints on instance metadata fields.
	// +kubebuilder:validation:Optional
	Validation MetadataValidation `json:"validation,omitempty,omitzero"`

	// Labels to apply to the generated CRD
	// +kubebuilder:validation:Optional
	Labels map[string]string `json:"labels,omitempty"`

	// Annotations to apply to the generated CRD
	// +kubebuilder:validation:Optional
	Annotations map[string]string `json:"annotations,omitempty"`
}

// MetadataValidation defines constraints on instance metadata fields.
type MetadataValidation struct {
	// Name constrains instance metadata.name using marker-only SimpleSchema syntax.
	// Supported markers are minLength, maxLength, pattern, enum, and validation.
	// Example: "maxLength=30 pattern=^[a-z].*$"
	// +kubebuilder:validation:Optional
	Name string `json:"name,omitempty"`
}

type ExternalRefMetadata struct {
	// Name is the name of the external resource to reference.
	// Mutually exclusive with Selector.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name,omitempty"`
	// Namespace is the namespace of the external resource.
	// For single external refs (Name), defaults to the instance's namespace.
	// For external collections (Selector), empty means list across all namespaces.
	//
	// +kubebuilder:validation:Optional
	Namespace string `json:"namespace,omitempty"`

	// Selector is a label selector for collection external references.
	// When set, all resources matching the selector are included.
	// The selector may be a literal Kubernetes [metav1.LabelSelector] object or a full CEL
	// expression that resolves to one at reconcile time.
	//
	// Mutually exclusive with Name.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:pruning:PreserveUnknownFields
	Selector runtime.RawExtension `json:"selector,omitempty"`
}

func (m ExternalRefMetadata) HasName() bool {
	return strings.TrimSpace(m.Name) != ""
}

func (m ExternalRefMetadata) HasSelector() bool {
	raw := bytes.TrimSpace(m.Selector.Raw)
	return len(raw) > 0 && string(raw) != "null"
}

// ExternalRef is a reference to an external resource that already exists in the cluster.
// It allows you to read and use existing resources in your ResourceGraphDefinition
// without creating them. The referenced resource's fields can be accessed using CEL
// expressions in other resources.
type ExternalRef struct {
	// APIVersion is the API version of the external resource.
	// Example: "v1" for core resources, "apps/v1" for Deployments.
	//
	// +kubebuilder:validation:Required
	APIVersion string `json:"apiVersion"`
	// Kind is the kind of the external resource.
	// Example: "Service", "ConfigMap", "Deployment".
	//
	// +kubebuilder:validation:Required
	Kind string `json:"kind"`
	// Metadata contains the name and optional namespace of the external resource.
	//
	// +kubebuilder:validation:Required
	Metadata ExternalRefMetadata `json:"metadata"`
}

// ForEachDimension defines a single expansion axis in a forEach block.
// Each dimension is a map with exactly one entry where the key is the variable name
// and the value is the CEL expression. Example: {"region": "${schema.spec.regions}"}
// Multiple dimensions create a cartesian product of expansions.
//
// +kubebuilder:validation:MinProperties=1
// +kubebuilder:validation:MaxProperties=1
type ForEachDimension map[string]string

// Resource represents a Kubernetes resource that is part of the ResourceGraphDefinition.
// Each resource can either be created using a template or reference an existing resource.
// Resources can depend on each other through CEL expressions, creating a dependency graph.
//
// +kubebuilder:validation:XValidation:rule="(has(self.template) && !has(self.externalRef)) || (!has(self.template) && has(self.externalRef))",message="exactly one of template or externalRef must be provided"
type Resource struct {
	// ID is a unique identifier for this resource within the ResourceGraphDefinition.
	// It is used to reference this resource in CEL expressions from other resources.
	// Example: "deployment", "service", "configmap".
	//
	// +kubebuilder:validation:Required
	ID string `json:"id,omitempty"`
	// Template is the Kubernetes resource manifest to create.
	// It can contain CEL expressions (using ${...} syntax) that reference other resources.
	// Exactly one of template or externalRef must be provided.
	//
	// +kubebuilder:validation:Optional
	Template runtime.RawExtension `json:"template,omitempty"`
	// ExternalRef references an existing resource in the cluster instead of creating one.
	// This is useful for reading existing resources and using their values in other resources.
	// Exactly one of template or externalRef must be provided.
	//
	// +kubebuilder:validation:Optional
	ExternalRef *ExternalRef `json:"externalRef,omitempty"`
	// ReadyWhen is a list of CEL expressions that determine when this resource is considered ready.
	// All expressions must evaluate to true for the resource to be ready.
	// If not specified, the resource is considered ready when it exists.
	// Each entry must be a single standalone CEL expression wrapped in ${...}.
	// Examples:
	// - Single resource: ["${database.status.phase == 'Running'}", "${database.status.readyReplicas > 0}"]
	// - Collection: ["${each.status.phase == 'Running'}"]
	//
	// +kubebuilder:validation:Optional
	ReadyWhen []string `json:"readyWhen,omitempty"`
	// IncludeWhen is a list of CEL expressions that determine whether this resource should be created.
	// All expressions must evaluate to true for the resource to be included.
	// If not specified, the resource is always included.
	// Expressions may reference schema fields and/or fields in other resources in the RGD. They are
	// re-evaluated during reconciliation, so resources may be created later or
	// pruned later as conditions change.
	// Each entry must be a single standalone CEL expression wrapped in ${...}.
	// Example: ["${schema.spec.enableMonitoring == true}", "${network.status.ready == true}"]
	//
	// +kubebuilder:validation:Optional
	IncludeWhen []string `json:"includeWhen,omitempty"`
	// ForEach expands this resource into a collection of resources.
	// Each entry binds a variable name to a CEL expression that evaluates to an array.
	// kro creates one resource instance for each element in the array.
	// With multiple entries, kro creates the cartesian product of all combinations.
	// Use the variable directly in template expressions (e.g., ${region}).
	// Example: [{"region": "${schema.spec.regions}"}, {"tier": "${schema.spec.tiers}"}]
	//
	// +kubebuilder:validation:Optional
	ForEach []ForEachDimension `json:"forEach,omitempty"`
}

// ResourceScope defines whether the generated instance CRD is Namespaced or Cluster scoped.
//
// +kubebuilder:validation:Enum=Namespaced;Cluster
type ResourceScope string

const (
	// ResourceScopeNamespaced means the generated instance CRD will be namespace-scoped.
	// This is the default.
	ResourceScopeNamespaced ResourceScope = "Namespaced"
	// ResourceScopeCluster means the generated instance CRD will be cluster-scoped.
	ResourceScopeCluster ResourceScope = "Cluster"
)

// ResourceGraphDefinitionState defines the state of the resource graph definition.
type ResourceGraphDefinitionState string

const (
	// ResourceGraphDefinitionStateActive represents the active state of the resource definition.
	ResourceGraphDefinitionStateActive ResourceGraphDefinitionState = "Active"
	// ResourceGraphDefinitionStateInactive represents the inactive state of the resource graph definition
	ResourceGraphDefinitionStateInactive ResourceGraphDefinitionState = "Inactive"
)

// ResourceGraphDefinitionStatus defines the observed state of ResourceGraphDefinition.
// It provides information about the deployment state, resource ordering, and conditions.
type ResourceGraphDefinitionStatus struct {
	// State indicates whether the ResourceGraphDefinition is Active or Inactive.
	// Active means the graph is accepted and the generated CRD and dynamic controller
	// are currently serving.
	// Inactive means the current graph is not accepted or the RGD is not currently serving.
	State ResourceGraphDefinitionState `json:"state,omitempty"`
	// TopologicalOrder is the ordered list of resource IDs based on their dependencies.
	// Resources are created in this order to ensure dependencies are satisfied.
	// Example: ["configmap", "deployment", "service"]
	TopologicalOrder []string `json:"topologicalOrder,omitempty"`
	// Conditions represent the latest available observations of the ResourceGraphDefinition's state.
	// Common condition types include "Ready", "GraphRevisionsResolved", "GraphAccepted",
	// "KindReady", and "ControllerReady".
	Conditions Conditions `json:"conditions,omitempty"`
	// Resources provides detailed information about each resource in the graph,
	// including their dependencies.
	Resources []ResourceInformation `json:"resources,omitempty"`
	// LastIssuedRevision is the highest GraphRevision revision number ever issued for this RGD.
	// It is a persisted high-water mark used to keep revision allocation monotonic across GC.
	LastIssuedRevision int64 `json:"lastIssuedRevision,omitempty"`
}

// ResourceInformation provides detailed information about a specific resource
// in the ResourceGraphDefinition, particularly its dependencies on other resources.
type ResourceInformation struct {
	// ID is the unique identifier of the resource as defined in the resources list.
	ID string `json:"id,omitempty"`
	// Dependencies lists all resources that this resource depends on.
	// A resource depends on another if it references it in a CEL expression.
	// These dependencies determine the order of resource creation.
	Dependencies []Dependency `json:"dependencies,omitempty"`
}

// Dependency represents a dependency relationship between resources.
// When a resource uses CEL expressions to reference another resource,
// a dependency is created to ensure proper ordering.
type Dependency struct {
	// ID is the unique identifier of the resource that this resource depends on.
	ID string `json:"id,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="APIVERSION",type=string,priority=0,JSONPath=`.spec.schema.apiVersion`
// +kubebuilder:printcolumn:name="KIND",type=string,priority=0,JSONPath=`.spec.schema.kind`
// +kubebuilder:printcolumn:name="STATE",type=string,priority=0,JSONPath=`.status.state`
// +kubebuilder:printcolumn:name="READY",type=string,priority=0,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="TOPOLOGICALORDER",type=string,priority=1,JSONPath=`.status.topologicalOrder`
// +kubebuilder:printcolumn:name="AGE",type="date",priority=0,JSONPath=".metadata.creationTimestamp"
// +kubebuilder:resource:shortName=rgd,scope=Cluster

// ResourceGraphDefinition is the core API for defining reusable groups of Kubernetes resources.
// It allows you to create custom resources that manage multiple underlying resources as a cohesive unit.
// When you create a ResourceGraphDefinition, kro automatically generates a CRD and deploys a controller
// to manage instances of your custom resource. Resources can reference each other using CEL expressions,
// and kro ensures they are created in the correct dependency order.
type ResourceGraphDefinition struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ResourceGraphDefinitionSpec   `json:"spec,omitempty"`
	Status ResourceGraphDefinitionStatus `json:"status,omitempty"`
}

func (o *ResourceGraphDefinition) GetConditions() []Condition {
	return o.Status.Conditions
}

func (o *ResourceGraphDefinition) SetConditions(conditions []Condition) {
	o.Status.Conditions = conditions
}

// +kubebuilder:object:root=true

// ResourceGraphDefinitionList contains a list of ResourceGraphDefinition
type ResourceGraphDefinitionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ResourceGraphDefinition `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ResourceGraphDefinition{}, &ResourceGraphDefinitionList{})
}
