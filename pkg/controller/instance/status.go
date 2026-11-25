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

package instance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/util/retry"

	"github.com/kubernetes-sigs/kro/api/v1alpha1"
	"github.com/kubernetes-sigs/kro/pkg/apis"
	"github.com/kubernetes-sigs/kro/pkg/cel/library"
	"github.com/kubernetes-sigs/kro/pkg/features"
	"github.com/kubernetes-sigs/kro/pkg/metrics"
)

const (
	Ready           = string(v1alpha1.InstanceConditionTypeReady)
	InstanceManaged = string(v1alpha1.InstanceConditionTypeInstanceManaged)
	GraphResolved   = string(v1alpha1.InstanceConditionTypeGraphResolved)
	ResourcesReady  = string(v1alpha1.InstanceConditionTypeResourcesReady)
	WatchesHealthy  = string(v1alpha1.InstanceConditionTypeWatchesHealthy)
)

// instanceStatusFieldManager owns the controller-written status surface
// (conditions + state) via server-side apply. It is distinct from the status
// patch node's per-node field manager (which owns the author status FIELDS), so
// the two writers manage disjoint fields and neither reverts the other.
const instanceStatusFieldManager = "kro-instance-status"

var condSet = apis.NewReadyConditions(InstanceManaged, GraphResolved, ResourcesReady)

func NewConditionsMarkerFor(obj *unstructured.Unstructured) *ConditionsMarker {
	return &ConditionsMarker{
		cs: condSet.For(&unstructuredWrapper{obj}),
	}
}

type unstructuredWrapper struct {
	*unstructured.Unstructured
}

func (u *unstructuredWrapper) GetConditions() []v1alpha1.Condition {
	condSlice, found, err := unstructured.NestedSlice(u.Object, "status", "conditions")
	if err != nil || !found {
		return []v1alpha1.Condition{}
	}
	return decodeConditions(condSlice)
}

func (u *unstructuredWrapper) SetConditions(conditions []v1alpha1.Condition) {
	conditionsInterface := make([]any, 0, len(conditions))
	for _, c := range conditions {
		raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&c)
		if err != nil {
			continue
		}
		conditionsInterface = append(conditionsInterface, raw)
	}
	_ = unstructured.SetNestedSlice(u.Object, conditionsInterface, "status", "conditions")
}

// decodeConditions converts a slice of condition maps into typed conditions,
// skipping malformed entries.
func decodeConditions(raw []any) []v1alpha1.Condition {
	result := make([]v1alpha1.Condition, 0, len(raw))
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			if mi, okI := item.(map[string]any); okI {
				m = mi
			} else {
				continue
			}
		}
		var c v1alpha1.Condition
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(m, &c); err != nil {
			continue
		}
		result = append(result, c)
	}
	return result
}

type ConditionsMarker struct {
	cs apis.ConditionSet
}

// InstanceManaged signals the instance has proper finalizers and labels set.
func (m *ConditionsMarker) InstanceManaged() {
	m.cs.SetTrueWithReason(InstanceManaged, "Managed", "instance is properly managed with finalizers and labels")
}

// InstanceNotManaged signals there was an issue setting up the instance management.
func (m *ConditionsMarker) InstanceNotManaged(format string, a ...any) {
	m.cs.SetFalse(InstanceManaged, "ManagementFailed", fmt.Sprintf(format, a...))
}

// GraphResolved signals the runtime graph has been created and resources resolved.
func (m *ConditionsMarker) GraphResolved() {
	m.cs.SetTrueWithReason(GraphResolved, "Resolved", "runtime graph created and all resources resolved")
}

// GraphResolutionFailed signals there was an issue creating the runtime graph or resolving resources.
func (m *ConditionsMarker) GraphResolutionFailed(msg string, args ...any) {
	m.cs.SetFalse(GraphResolved, "ResolutionFailed", fmt.Sprintf(msg, args...))
}

// GraphRevisionUnavailable signals the graph revision the instance targets
// cannot be served: the pin names a revision kro does not have, the revision
// failed to compile, or no revision has been issued yet.
func (m *ConditionsMarker) GraphRevisionUnavailable(msg string, args ...any) {
	m.cs.SetFalse(GraphResolved, "GraphRevisionUnavailable", fmt.Sprintf(msg, args...))
}

// ResourcesReady signals all resources in the graph are created and ready.
func (m *ConditionsMarker) ResourcesReady() {
	m.cs.SetTrueWithReason(ResourcesReady, "AllResourcesReady", "all resources are created and ready")
}

// ResourcesNotReady signals there are resources in the graph that are not ready.
func (m *ConditionsMarker) ResourcesNotReady(msg string, args ...any) {
	m.cs.SetFalse(ResourcesReady, "NotReady", fmt.Sprintf(msg, args...))
}

// WatchesHealthy marks WatchesHealthy=True. Not a Ready dependent.
func (m *ConditionsMarker) WatchesHealthy() {
	m.cs.SetTrueWithReason(WatchesHealthy, "AllWatchesSynced", "changes to all watched kinds are detected")
}

// WatchesBlocked marks WatchesHealthy=False with reason "WatchBlocked".
func (m *ConditionsMarker) WatchesBlocked(msg string) {
	m.cs.SetFalse(WatchesHealthy, "WatchBlocked", msg)
}

// WatchesPending marks WatchesHealthy=Unknown with reason "WatchesPending".
func (m *ConditionsMarker) WatchesPending(msg string) {
	m.cs.SetUnknownWithReason(WatchesHealthy, "WatchesPending", msg)
}

// markWatchHealth writes WatchesHealthy from this cycle's declared watch set.
func (c *Controller) markWatchHealth(mark *ConditionsMarker, inst *unstructured.Unstructured) {
	if c.coordinator == nil {
		return
	}
	key := types.NamespacedName{Namespace: inst.GetNamespace(), Name: inst.GetName()}
	h := c.coordinator.WatchHealth(c.gvr, key)
	switch {
	case len(h.Blocked) > 0:
		mark.WatchesBlocked(h.Describe())
	case len(h.Pending) > 0:
		mark.WatchesPending(h.Describe())
	default:
		mark.WatchesHealthy()
	}
}

// ResourcesDeleting signals there are managed resources currently terminating.
func (m *ConditionsMarker) ResourcesDeleting(msg string, args ...any) {
	m.cs.SetFalse(ResourcesReady, "ResourceDeleting", fmt.Sprintf(msg, args...))
}

// ReconciliationSuspended signals that reconciliation is suspended for this instance.
func (m *ConditionsMarker) ReconciliationSuspended(msg string, args ...any) {
	m.cs.SetFalse(ResourcesReady, "ReconciliationSuspended", fmt.Sprintf(msg, args...))
}

// ResourcesUnderDeletion signals the controller is currently deleting resources.
func (m *ConditionsMarker) ResourcesUnderDeletion(msg string, args ...any) {
	m.cs.SetUnknownWithReason(ResourcesReady, "UnderDeletion", fmt.Sprintf(msg, args...))
}

// keepTargetRevision leaves status.targetGraphRevision as it is on the wire.
const keepTargetRevision int64 = -1

// updateConditionsStatus persists conditions and state from the instance
// object. Used on early-exit paths (e.g. graph resolution failure) where a
// full ReconcileContext is not available. When the RGD declares author
// conditions this path cannot evaluate them (there is no graph), so only
// `state` is written and the persisted conditions are left untouched.
//
// targetGraphRevision, with GraphRevisionPinning enabled, also records the
// revision the instance is trying to reach, so a pin that cannot be served
// stays visible on the instance. Zero clears it; keepTargetRevision leaves it.
func (c *Controller) updateConditionsStatus(ctx context.Context, inst *unstructured.Unstructured, targetGraphRevision int64) error {
	ri := c.client.Dynamic().Resource(c.gvrFor(inst))
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var cur *unstructured.Unstructured
		var err error
		if c.namespaced {
			cur, err = ri.Namespace(inst.GetNamespace()).Get(ctx, inst.GetName(), metav1.GetOptions{})
		} else {
			cur, err = ri.Get(ctx, inst.GetName(), metav1.GetOptions{})
		}
		if err != nil {
			return err
		}
		status, _, _ := unstructured.NestedMap(cur.Object, "status")
		if status == nil {
			status = map[string]any{}
		}
		if !c.reconcileConfig.HasAuthorConditions {
			if conds, found, _ := unstructured.NestedSlice(inst.Object, "status", "conditions"); found {
				status["conditions"] = conds
			}
		}
		status["state"] = string(v1alpha1.InstanceStateError)
		if features.FeatureGate.Enabled(features.GraphRevisionPinning) {
			switch {
			case targetGraphRevision > 0:
				status["targetGraphRevision"] = targetGraphRevision
			case targetGraphRevision == 0:
				delete(status, "targetGraphRevision")
			}
		}
		cur.Object["status"] = status
		// Mirror persisted status onto the instance so the deferred
		// emitters read what's on the wire, not the marker's built-ins.
		inst.Object["status"] = status
		if c.namespaced {
			_, err = ri.Namespace(inst.GetNamespace()).UpdateStatus(ctx, cur, metav1.UpdateOptions{})
		} else {
			_, err = ri.UpdateStatus(ctx, cur, metav1.UpdateOptions{})
		}
		return err
	})
}

// updateDeletionStatus updates instance-level deletion status without a
// runtime. Status projections and author conditions that cannot be evaluated
// during early deletion are preserved from the wire.
func (c *Controller) updateDeletionStatus(dcx *DeletionContext) error {
	return c.persistNodeFreeStatus(dcx.Ctx, dcx.InstanceClient(), dcx.Instance, dcx.WireStatus, dcx.State)
}

// persistNodeFreeStatus assembles and persists instance status for the two
// engine-free paths (deletion and suspend). The caller must already have
// stamped the built-in conditions onto inst via a ConditionsMarker. It carries
// the wire status forward (minus conditions/state), applies the given
// lifecycle state, preserves author conditions via deletionConditions when the
// RGD owns the condition surface, and writes through the skip-identical
// persistStatus guard.
func (c *Controller) persistNodeFreeStatus(
	ctx context.Context,
	instanceClient dynamic.ResourceInterface,
	inst *unstructured.Unstructured,
	wireStatus map[string]any,
	state v1alpha1.InstanceState,
) error {
	previousState, _ := wireStatus["state"].(string)
	status := initialStatus(inst, state)
	for k, v := range wireStatus {
		if k != "conditions" && k != "state" {
			status[k] = v
		}
	}
	if c.reconcileConfig.HasAuthorConditions {
		status["conditions"] = deletionConditions(inst, wireStatus)
	}
	return c.persistStatus(ctx, instanceClient, inst, wireStatus, status, previousState)
}

// deletionConditions preserves author conditions that cannot be evaluated
// without a runtime and overlays kro's ResourcesReady deletion condition. The
// overlay makes progress and blocking errors visible even when the RGD owns
// the normal condition surface.
func deletionConditions(
	instance *unstructured.Unstructured,
	wireStatus map[string]any,
) []any {
	current := make([]v1alpha1.Condition, 0, 1)
	for _, condition := range builtinConditions(instance) {
		if condition.Type == v1alpha1.ConditionType(ResourcesReady) {
			current = append(current, condition)
			break
		}
	}

	previousRaw, _ := wireStatus["conditions"].([]any)
	return conditionsToInterfaceSlice(mergeWithPrevious(current, decodeConditions(previousRaw)))
}

func (c *Controller) persistStatus(
	ctx context.Context,
	client dynamic.ResourceInterface,
	instance *unstructured.Unstructured,
	wireStatus map[string]any,
	status map[string]any,
	previousState string,
) error {

	// Mirror the computed status onto the instance so the deferred emitters
	// read what's on the wire, not the marker's built-ins.
	instance.Object["status"] = status

	// Skip the API server write if the persisted status already matches.
	// This prevents an infinite reconcile loop where every unconditional
	// UpdateStatus bumps resourceVersion, which triggers a watch event,
	// which re-enqueues the instance, which reconciles again.
	if statusesMatch(wireStatus, status) {
		return nil
	}

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		cur, err := client.Get(ctx, instance.GetName(), metav1.GetOptions{})
		if err != nil {
			return err
		}
		cur.Object["status"] = status
		_, err = client.UpdateStatus(ctx, cur, metav1.UpdateOptions{})
		return err
	})
	if err != nil {
		return err
	}

	// Record the transition using the state actually written, which may
	// differ from the state manager's view (degraded author conditions).
	writtenState, _ := status["state"].(string)
	if previousState != writtenState {
		gvk := instance.GroupVersionKind().String()
		metrics.InstanceStateTransitionsTotal.WithLabelValues(
			gvk,
			previousState,
			writtenState,
		).Inc()
	}

	return nil
}

// persistConditionsAndState writes the controller-owned status surface
// (conditions + .status.state) onto the instance's status subresource via
// server-side apply under instanceStatusFieldManager. The author status FIELDS
// are written separately by the status patch node's field manager, so the two
// writers manage disjoint fields: the SSA apply names only conditions + state
// and never reverts the node's author fields.
//
// The write is skipped when the wire already holds identical conditions+state
// (statusesMatch over just those keys), preserving the redundant-write guard
// that prevents a resourceVersion-bump reconcile loop. The state-transition
// metric fires on a change. Conditions/state are mirrored onto inst so the
// reconcile-level deferred event/metric emitters read the persisted surface.
func (c *Controller) persistConditionsAndState(
	ctx context.Context,
	inst *unstructured.Unstructured,
	wireStatus map[string]any,
	status map[string]any,
	previousState string,
) error {
	// Mirror every controller-written key onto the instance for the deferred
	// emitters, leaving any author status fields already present untouched.
	if inst.Object["status"] == nil {
		inst.Object["status"] = map[string]any{}
	}
	if s, ok := inst.Object["status"].(map[string]any); ok {
		maps.Copy(s, status)
	}

	// Skip the API write when the wire already carries identical values for
	// every key this writer owns.
	wireCS := make(map[string]any, len(status))
	for key := range status {
		wireCS[key] = wireStatus[key]
	}
	if statusesMatch(wireCS, status) {
		return nil
	}

	patchObj := instanceSSAPatch(inst)
	patchObj.Object["status"] = status

	ri := c.client.Dynamic().Resource(c.gvrFor(inst))
	var instanceClient dynamic.ResourceInterface = ri
	if c.namespaced {
		instanceClient = ri.Namespace(inst.GetNamespace())
	}
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		_, aerr := instanceClient.ApplyStatus(ctx, inst.GetName(), patchObj, metav1.ApplyOptions{
			FieldManager: instanceStatusFieldManager,
			Force:        true,
		})
		return aerr
	})
	if err != nil {
		return err
	}

	writtenState, _ := status["state"].(string)
	if previousState != writtenState {
		gvk := inst.GroupVersionKind().String()
		metrics.InstanceStateTransitionsTotal.WithLabelValues(
			gvk,
			previousState,
			writtenState,
		).Inc()
	}
	return nil
}

// statusesMatch reports whether the computed status would persist the same
// JSON the wire snapshot already holds. The canonical JSON encodings are
// compared instead of the Go values because the two sides type numbers
// differently: apimachinery decodes a persisted whole number as int64,
// while CEL evaluation yields float64 (a whole 3.0 included), so a
// DeepEqual would keep reporting a difference that serializes identically.
// Marshal errors fall through to a write, which the API server no-ops.
func statusesMatch(wire, computed map[string]any) bool {
	wireJSON, err := json.Marshal(wire)
	if err != nil {
		return false
	}
	computedJSON, err := json.Marshal(computed)
	if err != nil {
		return false
	}
	return bytes.Equal(wireJSON, computedJSON)
}

// builtinConditions returns kro's built-in conditions as computed for this
// reconcile on the (marker-mutated) instance object.
func builtinConditions(inst *unstructured.Unstructured) []v1alpha1.Condition {
	all := condSet.For(&unstructuredWrapper{inst}).List()
	out := make([]v1alpha1.Condition, 0, len(v1alpha1.KROBuiltinConditionTypes))
	for _, c := range all {
		if _, ok := v1alpha1.KROBuiltinConditionTypes[string(c.Type)]; ok {
			out = append(out, c)
		}
	}
	return out
}

// mergeWithPrevious appends previously persisted conditions whose types were
// not produced by the current evaluation, so conditions do not disappear
// from the wire while their expression cannot produce output.
func mergeWithPrevious(current, previous []v1alpha1.Condition) []v1alpha1.Condition {
	have := make(map[v1alpha1.ConditionType]struct{}, len(current))
	for _, c := range current {
		have[c.Type] = struct{}{}
	}
	for _, p := range previous {
		if _, ok := have[p.Type]; !ok {
			current = append(current, p)
		}
	}
	return current
}

func initialStatus(instance *unstructured.Unstructured, state v1alpha1.InstanceState) map[string]any {
	cs := condSet.For(&unstructuredWrapper{instance})

	// Start fresh - user-defined status fields come solely from current
	// resolution, so fields disappear when their dependencies become
	// unavailable. Only kro's built-in conditions are written; anything else
	// (e.g. author conditions left over after a conditions: block was
	// removed) is dropped. State is a plain string to compare equal to the
	// wire value.
	status := map[string]any{
		"conditions": conditionsToInterfaceSlice(builtinConditions(instance)),
	}
	if cs.IsRootReady() {
		status["state"] = string(v1alpha1.InstanceStateActive)
	} else {
		status["state"] = string(state)
	}
	return status
}

// stampAuthorConditions converts evaluated library.Condition values into
// wire-shaped v1alpha1.Condition values, preserving lastTransitionTime when
// the status hasn't changed and stamping observedGeneration with the
// instance's current generation.
func stampAuthorConditions(
	authored []library.Condition,
	previous []v1alpha1.Condition,
	generation int64,
) []v1alpha1.Condition {
	prevByType := make(map[string]v1alpha1.Condition, len(previous))
	for _, p := range previous {
		prevByType[string(p.Type)] = p
	}

	out := make([]v1alpha1.Condition, 0, len(authored))
	now := metav1.Now()

	for _, a := range authored {
		cond := v1alpha1.Condition{
			Type:               v1alpha1.ConditionType(a.ConditionType),
			Status:             metav1.ConditionStatus(a.Status),
			Reason:             stringPtr(a.Reason),
			Message:            stringPtr(a.Message),
			ObservedGeneration: generation,
		}

		if prev, ok := prevByType[a.ConditionType]; ok && string(prev.Status) == a.Status && prev.LastTransitionTime != nil {
			cond.LastTransitionTime = prev.LastTransitionTime
		} else {
			t := now
			cond.LastTransitionTime = &t
		}
		out = append(out, cond)
	}
	return out
}

// conditionsToInterfaceSlice converts a typed Condition slice into the
// []any shape expected by unstructured status writes.
func conditionsToInterfaceSlice(conds []v1alpha1.Condition) []any {
	out := make([]any, 0, len(conds))
	for _, c := range conds {
		raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&c)
		if err != nil {
			continue
		}
		out = append(out, raw)
	}
	return out
}

// stringPtr returns a pointer to s, or nil if s is empty. The wire shape
// represents reason and message as omitempty pointers.
func stringPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
