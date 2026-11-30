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

// controller_graph_engine.go — reconciles a non-deleting instance through the
// Graph engine.

package instance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"

	"github.com/go-logr/logr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apiserver/pkg/cel/openapi"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kubernetes-sigs/kro/api/v1alpha1"
	celunstructured "github.com/kubernetes-sigs/kro/pkg/cel/unstructured"
	controllergraph "github.com/kubernetes-sigs/kro/pkg/controller/graph"
	"github.com/kubernetes-sigs/kro/pkg/controller/instance/applyset"
	"github.com/kubernetes-sigs/kro/pkg/dynamiccontroller"
	"github.com/kubernetes-sigs/kro/pkg/features"
	"github.com/kubernetes-sigs/kro/pkg/graph/revisions"
	"github.com/kubernetes-sigs/kro/pkg/graphengine/compiler"
	"github.com/kubernetes-sigs/kro/pkg/graphengine/executor"
	"github.com/kubernetes-sigs/kro/pkg/graphengine/rgdadapter"
	geruntime "github.com/kubernetes-sigs/kro/pkg/graphengine/runtime"
	"github.com/kubernetes-sigs/kro/pkg/metadata"
	"github.com/kubernetes-sigs/kro/pkg/metrics"
	"github.com/kubernetes-sigs/kro/pkg/requeue"
)

// reconcileViaGraphEngine reconciles a non-deleting instance. Deletion uses the
// ApplySet/finalizer path instead.
//
// Steps:
//  1. Resolve the RGD spec from the revision registry.
//  2. Build a per-reconcile Runtime via rgdadapter.BuildRuntimeForInstance.
//  3. Apply all Graph nodes via the executor.Simple, wired directly to the
//     instance's dynamiccontroller.InstanceWatcher (a coordinator.Watcher, the
//     same type the executor expects).
//  4. The synthesized status patch node writes the author status FIELDS onto
//     the instance during executor.Apply; the controller writes conditions +
//     .status.state via persistGraphEngineStatus.
//  5. Project author conditions via rgdadapter.ProjectInstanceConditions and
//     merge them into the conditions written by the controller.
//
// Error policy: hard errors propagate to controller-runtime for
// requeue-with-backoff; ErrNotReady from the executor is a soft signal that the
// call succeeds but the instance stays in InProgress.
func (c *Controller) reconcileViaGraphEngine(
	ctx context.Context,
	inst *unstructured.Unstructured,
	dcWatcher dynamiccontroller.InstanceWatcher,
) error {
	log := c.log.WithValues(
		"namespace", inst.GetNamespace(),
		"name", inst.GetName(),
		"path", "graph-engine",
	)

	entry, err := c.resolveRevisionEntry(ctx, log, inst)
	if err != nil {
		return err
	}

	// The revision the instance reconciles against from here on.
	var revs *instanceRevisions
	if features.FeatureGate.Enabled(features.GraphRevisionPinning) {
		revs = &instanceRevisions{Current: entry.Revision, Target: entry.Revision}
	}
	// Previous revision, unchanged when no change or error occurred.
	recorded := currentGraphRevision(inst)
	// Whether the author owns the condition surface is a property of the
	// revision being reconciled, not of the latest one: a pinned instance may
	// run an older graph with a different conditions block. The config flag
	// (derived from the latest revision at registration time) is the fallback
	// for an entry that carries no compiled graph.
	hasAuthorConditions := c.reconcileConfig.HasAuthorConditions
	if entry.CompiledGraph != nil && entry.CompiledGraph.Instance != nil {
		hasAuthorConditions = len(entry.CompiledGraph.Instance.Conditions) > 0
	}

	rgd := &v1alpha1.ResourceGraphDefinition{
		ObjectMeta: metav1.ObjectMeta{
			Name: entry.OwnerKey,
		},
		Spec: *entry.RGDSpec,
	}

	// Guard: the compiler must be wired via WithGraphEngineCompiler.
	if c.graphEngineCompiler == nil {
		return fmt.Errorf("graph-engine: compiler not wired (WithGraphEngineCompiler not called); this is a programming error")
	}

	// The revision declares the version its graph was compiled against. When
	// the instance was read under a different served version, re-read it there
	// so spec fields the other version does not declare are visible.
	if err := c.updateInstanceObject(ctx, inst, entry, log); err != nil {
		return err
	}

	// Stamp the kro finalizer and management labels on the instance.
	if patched, err := c.stampInstanceMetadata(ctx, inst); err != nil {
		return err
	} else if patched != nil {
		inst.Object = patched.Object
	}

	// Snapshot wire status BEFORE the marker writes built-in defaults, and
	// build the condition marker on the (possibly rebound) instance.
	wireStatus := captureWireStatus(inst)
	mark := NewConditionsMarkerFor(inst)
	mark.InstanceManaged()

	// Read prior contributions off the instance annotations.
	priorContribs, err := controllergraph.ReadContributions(inst)
	if err != nil {
		log.Error(err, "graph-engine: malformed patch-contribution inventory")
		mark.ResourcesNotReady("malformed patch-contribution inventory: %v", err)
		if updateErr := c.updateConditionsStatus(ctx, inst, entry.Revision); updateErr != nil {
			log.V(1).Info("graph-engine: failed to update conditions status", "error", updateErr)
		}
		return c.delayedRequeue(fmt.Errorf("read patch contributions: %w", err))
	}

	// Build a per-reconcile Runtime.
	var rtOpts []geruntime.Option
	if c.reconcileConfig.MaxCollectionSize > 0 {
		rtOpts = append(rtOpts, geruntime.WithMaxCollectionSize(c.reconcileConfig.MaxCollectionSize))
	}

	gvrStr := c.gvr.String()
	comp := rgdadapter.WithInstanceCRD(c.graphEngineCompiler, entry.CompiledGraph.CRD)
	rt, _, err := rgdadapter.BuildRuntimeForInstanceCached(rgd, inst, comp, c.programCache, rtOpts...)
	if err != nil {
		metrics.InstanceGraphResolutionFailuresTotal.WithLabelValues(gvrStr, "build_failed").Inc()
		log.Error(err, "graph-engine: BuildRuntimeForInstance failed")
		c.markResolutionFailed(ctx, log, inst, "graph-engine build failed: %v", err)
		return err
	}
	metrics.InstanceGraphResolutionSuccessTotal.WithLabelValues(gvrStr).Inc()
	mark.GraphResolved()

	// 1. Pre-apply ApplySet inventory projection & grow.
	// Persist the projected inventory union to the parent instance before applying
	// resources to the cluster.
	supersetMeta, applier, preErr := c.preApplyApplySetInventory(ctx, log, inst, rt)
	if preErr != nil {
		if errors.Is(preErr, applyset.ErrDuplicateResource) {
			mark.ResourcesNotReady("duplicate resource in graph: %v", preErr)
			return c.persistRejectedGraphEngineStatus(ctx, inst, wireStatus, rt, rgd, revs.heldAt(recorded), hasAuthorConditions, preErr)
		}
		return preErr
	}

	// Apply through the executor (SSA + watches).
	// Build a per-reconcile child labeler: instance labels + applyset part-of
	// + struct-level KRO-meta labels are composed inside ApplyWithLabeler.
	instanceLabeler := metadata.NewInstanceLabeler(inst, c.namespaced)
	instanceAnnotations := metadata.InstanceIdentityAnnotations(inst)
	nodeLabeler := metadata.NewNodeLabeler()
	applysetPartOf := applyset.ID(inst)
	extraLabel := func(obj *unstructured.Unstructured) {
		instanceLabeler.ApplyLabels(obj)
		applyInstanceIdentityAnnotations(obj, instanceAnnotations)
		// app.kubernetes.io/managed-by=kro.
		nodeLabeler.ApplyLabels(obj)
		l := obj.GetLabels()
		if l == nil {
			l = map[string]string{}
		}
		l[applyset.ApplysetPartOfLabel] = applysetPartOf
		obj.SetLabels(l)
	}
	applyResult, applyErr := c.graphEngineExecutor.ApplyWithLabeler(ctx, rt, dcWatcher, extraLabel)

	valErr := validateAppliedIdentities(applyResult.Applied)

	hardErr := false
	switch {
	case valErr != nil:
		hardErr = true
		applyErr = valErr
		mark.ResourcesNotReady("duplicate resource in graph: %v", valErr)
	case applyErr == nil:
		mark.ResourcesReady()
	case isResourceDeleting(applyErr):
		// A managed resource is terminating (has a deletionTimestamp). Hold
		// ResourcesReady=False with reason "ResourceDeleting" and a message
		// naming the resource, keep the instance InProgress, and let the node
		// gate its dependents (via GateReadiness) so the downstream resource is
		// not created until deletion completes. Checked before the generic
		// ErrNotReady branch because ResourceDeletingError satisfies both
		// sentinels.
		if delErr, ok := errors.AsType[*executor.ResourceDeletingError](applyErr); ok {
			mark.ResourcesDeleting("%v", delErr)
		} else {
			mark.ResourcesDeleting("%v", applyErr)
		}
	case isSoftFieldManagerConflict(applyErr):
		// Soft like any not-ready node, but the message must say the field is
		// owned by another manager (the instance markers have no dedicated reason).
		mark.ResourcesNotReady("field manager conflict: %v", applyErr)
	case errors.Is(applyErr, executor.ErrNotReady):
		// Soft: a node is waiting on data/readiness. State stays InProgress;
		// child watch events (and the requeue below) drive the next cycle.
		mark.ResourcesNotReady("waiting for unresolved resource: %v", applyErr)
	default:
		hardErr = true
		mark.ResourcesNotReady("resource reconciliation failed: %v", applyErr)
	}

	c.markWatchHealth(mark, inst)

	// 2. Prune completed templates even when another owner is unresolved.
	// Hard errors veto pruning; only full owned resolution permits inventory shrink.
	owningUnresolved := ownedUnresolved(rt, applyResult.Unresolved)
	fullyResolved, completed := pruneGate(rt, hardErr, owningUnresolved)
	if invErr := c.reconcileApplySetInventory(ctx, log, inst, applier, applyResult.Applied, supersetMeta, fullyResolved, completed); invErr != nil {
		log.Error(invErr, "graph-engine: ApplySet inventory/prune failed")
		if shouldReportInventoryError(applyErr, invErr, hardErr) {
			// Hard inventory/prune failures take precedence over soft apply errors.
			// A UID-conflict retry preserves an existing soft apply message.
			mark.ResourcesNotReady("prune of retired resources failed: %v", invErr)
			applyErr = invErr
		}
	}

	// Reconcile patch contributions: release pruned contributions and persist inventory.
	if contribErr := c.reconcilePatchContributions(ctx, log, inst, priorContribs, applyResult.Contributions, applyErr); contribErr != nil {
		if applyErr == nil {
			// Apply + prune were clean (ResourcesReady set above), but releasing a
			// retired patch contribution or persisting the contribution ledger
			// failed. The instance has NOT converged: a contributed field may
			// still be present with no release inventory, so flip the condition
			// off Ready (mirroring the prune-failure branch) instead of persisting
			// Ready with the error only in the log, and requeue.
			mark.ResourcesNotReady("release of retired patch contributions failed: %v", contribErr)
			applyErr = contribErr
		}
	}

	// Persist the controller-owned status surface (built-in + author conditions
	// and .status.state), skip-write guarded by statusesMatch. The author
	// status FIELDS are written by the synthesized status patch node during
	// executor.Apply above, under its own field manager — the controller no
	// longer projects them here, so the two writers stay on disjoint fields.
	degraded := hardErr
	revs = revs.settled(recorded, hardErr, applyResult, inst)

	if err := c.persistGraphEngineStatus(ctx, inst, wireStatus, rt, rgd, degraded, revs, hasAuthorConditions); err != nil {
		log.Error(err, "graph-engine: status persist failed")
		return err
	}

	// All apply outcomes (success, soft-not-ready, or retryable apply error)
	// have their conditions and status persisted above. Requeue on any apply error
	// so the instance retries without counting as a reconcile-level
	// infrastructural error.
	if applyErr != nil {
		// Requeued with a capped exponential delay keyed per-instance, so a
		// never-resolving apply — a node waiting on data or readiness, or a
		// permanent author error such as an unsatisfiable includeWhen — decays to
		// a slow poll instead of a flat-interval hammer. The first delay is the
		// base, so a transient failure retries as promptly as before.
		return c.backoffRequeue(instanceKey(inst), applyErr)
	}
	// Clean converge: end the not-ready backoff streak so a fixed reference
	// returns to fast requeues on its next stall.
	c.backoff.Reset(instanceKey(inst))
	return nil
}

func (c *Controller) updateInstanceObject(ctx context.Context, inst *unstructured.Unstructured, entry revisions.Entry, log logr.Logger) error {
	if entry.RGDSpec.Schema != nil && entry.RGDSpec.Schema.APIVersion != inst.GroupVersionKind().Version {
		fetched, err := c.getInstanceAtVersion(ctx, inst, entry.RGDSpec.Schema.APIVersion)
		if err != nil {
			if apierrors.IsNotFound(err) {
				c.markRevisionUnavailable(ctx, log, inst, entry.Revision,
					"graph revision %d requires %s which is not served or the instance no longer exists",
					entry.Revision, entry.RGDSpec.Schema.APIVersion)
				return c.delayedRequeue(fmt.Errorf(
					"graph-engine: revision %d requires version %s which is not served",
					entry.Revision, entry.RGDSpec.Schema.APIVersion))
			}
			return err
		}
		// In place, so Reconcile's deferred emitters observe the same object.
		inst.Object = fetched.Object
	}
	return nil
}

// markResolutionFailed records a graph-resolution failure condition on the
// instance and best-effort persists it (a persist error is only logged — the
// caller still returns its requeue).
func (c *Controller) markResolutionFailed(ctx context.Context, log logr.Logger, inst *unstructured.Unstructured, format string, args ...any) {
	NewConditionsMarkerFor(inst).GraphResolutionFailed(format, args...)
	if err := c.updateConditionsStatus(ctx, inst, keepTargetRevision); err != nil {
		log.V(1).Info("graph-engine: failed to update conditions status", "error", err)
	}
}

// markRevisionUnavailable is markResolutionFailed for the cases where the
// instance's target revision itself cannot be served; targetRevision is
// recorded on the status so the pin stays visible while it is unresolvable.
// Zero means the pin names no revision, which clears an earlier target.
func (c *Controller) markRevisionUnavailable(ctx context.Context, log logr.Logger, inst *unstructured.Unstructured, targetRevision int64, format string, args ...any) {
	NewConditionsMarkerFor(inst).GraphRevisionUnavailable(format, args...)
	if err := c.updateConditionsStatus(ctx, inst, targetRevision); err != nil {
		log.V(1).Info("graph-engine: failed to update conditions status", "error", err)
	}
}

// resolveRevisionEntry resolves the graph revision this instance reconciles
// against: the latest issued revision, or, with GraphRevisionPinning enabled,
// the revision the instance's pin or rollout strategy selects.
//
// A returned error is already requeue-shaped and carries the instance
// condition write; callers return it as-is.
func (c *Controller) resolveRevisionEntry(
	ctx context.Context,
	log logr.Logger,
	inst *unstructured.Unstructured,
) (revisions.Entry, error) {
	gvrStr := c.gvr.String()

	if !features.FeatureGate.Enabled(features.GraphRevisionPinning) {
		entry, err := c.resolveLatestRevision(ctx, log, inst, gvrStr, false)
		if err != nil {
			return revisions.Entry{}, err
		}
		return c.withRGDSpec(ctx, log, inst, entry, gvrStr)
	}

	target, followLatest, resolveErr := resolveTargetRevision(
		inst.GetAnnotations()[v1alpha1.InstanceGraphRevisionAnnotation],
		c.reconcileConfig.RolloutStrategy,
		currentGraphRevision(inst),
	)
	if resolveErr != nil {
		metrics.InstanceGraphResolutionFailuresTotal.WithLabelValues(gvrStr, "invalid_pin").Inc()
		c.markRevisionUnavailable(ctx, log, inst, 0, "%v", resolveErr)
		return revisions.Entry{}, requeue.None(fmt.Errorf("graph-engine: %w", resolveErr))
	}

	if followLatest {
		entry, err := c.resolveLatestRevision(ctx, log, inst, gvrStr, true)
		if err != nil {
			return revisions.Entry{}, err
		}
		return c.withRGDSpec(ctx, log, inst, entry, gvrStr)
	}

	// Pinned. The instance is never reconciled against a different revision
	// implicitly: an unresolvable pin holds it where it is.
	entry, ok := c.graphResolver.GetGraphRevision(target)
	if !ok {
		metrics.InstanceGraphResolutionPendingTotal.WithLabelValues(gvrStr).Inc()
		// Also covers registry warm-up right after a restart, hence the
		// requeue rather than a terminal error.
		c.markRevisionUnavailable(ctx, log, inst, target, "graph not resolved: revision %d not found%s", target, c.recreatedDefinitionHint(inst))
		return revisions.Entry{}, c.delayedRequeue(fmt.Errorf("graph-engine: revision %d not available", target))
	}
	if entry.State == revisions.RevisionStateFailed {
		metrics.InstanceGraphResolutionFailuresTotal.WithLabelValues(gvrStr, "revision_failed").Inc()
		c.markRevisionUnavailable(ctx, log, inst, target, "graph not resolved: revision %d failed", target)
		return revisions.Entry{}, requeue.None(fmt.Errorf("graph-engine: revision %d failed", target))
	}
	if entry.State != revisions.RevisionStateActive {
		metrics.InstanceGraphResolutionPendingTotal.WithLabelValues(gvrStr).Inc()
		c.markResolutionFailed(ctx, log, inst, "graph not resolved: revision %d is not active (state=%s)", target, entry.State)
		return revisions.Entry{}, c.delayedRequeue(fmt.Errorf("graph-engine: revision %d is not active (state=%s)", target, entry.State))
	}
	return c.withRGDSpec(ctx, log, inst, entry, gvrStr)
}

// recreatedDefinitionHint explains a missing revision on an instance that last
// reconciled under a deleted ResourceGraphDefinition of the same name.
func (c *Controller) recreatedDefinitionHint(inst *unstructured.Unstructured) string {
	current := c.instanceLabeler.Labels()[metadata.ResourceGraphDefinitionIDLabel]
	last := inst.GetLabels()[metadata.ResourceGraphDefinitionIDLabel]
	if current == "" || last == "" || last == current {
		return ""
	}
	return fmt.Sprintf(
		": the ResourceGraphDefinition was deleted and recreated since this instance last reconciled, set the %s annotation to one of its revisions or to %q",
		v1alpha1.InstanceGraphRevisionAnnotation, v1alpha1.GraphRevisionLatest,
	)
}

// resolveLatestRevision returns the latest issued revision, requiring it to be
// active. pinning selects which condition reason an unavailable revision gets.
func (c *Controller) resolveLatestRevision(
	ctx context.Context,
	log logr.Logger,
	inst *unstructured.Unstructured,
	gvrStr string,
	pinning bool,
) (revisions.Entry, error) {
	// target is the revision the instance is heading for, when that is known.
	markUnavailable := func(target int64, format string, args ...any) {
		if pinning {
			c.markRevisionUnavailable(ctx, log, inst, target, format, args...)
			return
		}
		c.markResolutionFailed(ctx, log, inst, format, args...)
	}

	entry, ok := c.graphResolver.GetLatestRevision()
	if !ok {
		metrics.InstanceGraphResolutionPendingTotal.WithLabelValues(gvrStr).Inc()
		markUnavailable(keepTargetRevision, "graph not resolved: latest issued revision not found")
		return revisions.Entry{}, c.delayedRequeue(fmt.Errorf("graph-engine: latest issued revision not available"))
	}
	if entry.State == revisions.RevisionStateFailed {
		metrics.InstanceGraphResolutionFailuresTotal.WithLabelValues(gvrStr, "revision_failed").Inc()
		markUnavailable(entry.Revision, "graph not resolved: latest issued revision %d failed", entry.Revision)
		return revisions.Entry{}, requeue.None(fmt.Errorf("graph-engine: latest issued revision %d failed", entry.Revision))
	}
	if entry.State != revisions.RevisionStateActive {
		metrics.InstanceGraphResolutionPendingTotal.WithLabelValues(gvrStr).Inc()
		c.markResolutionFailed(ctx, log, inst, "graph not resolved: latest issued revision %d is not active (state=%s)", entry.Revision, entry.State)
		return revisions.Entry{}, c.delayedRequeue(fmt.Errorf("graph-engine: latest issued revision %d is not active (state=%s)", entry.Revision, entry.State))
	}
	return entry, nil
}

// withRGDSpec requires the resolved revision to carry an RGD spec. Without one
// there is no engine to run, so the instance waits for the graphrevision
// controller to repopulate the registry entry.
func (c *Controller) withRGDSpec(
	ctx context.Context,
	log logr.Logger,
	inst *unstructured.Unstructured,
	entry revisions.Entry,
	gvrStr string,
) (revisions.Entry, error) {
	if entry.RGDSpec != nil && entry.CompiledGraph != nil {
		return entry, nil
	}
	metrics.InstanceGraphResolutionPendingTotal.WithLabelValues(gvrStr).Inc()
	log.V(1).Info("graph-engine: RGDSpec not available in revision; requeuing until the graphrevision controller repopulates it")
	return revisions.Entry{}, c.requeueUntilRGDSpecPopulated(ctx, inst, entry.Revision)
}

// instanceKey is the per-instance backoff key. Namespaced instances key on
// namespace/name; cluster-scoped instances key on name alone.
func instanceKey(inst *unstructured.Unstructured) client.ObjectKey {
	return client.ObjectKey{Namespace: inst.GetNamespace(), Name: inst.GetName()}
}

// backoffRequeue returns the apply-failure requeue for key: a capped
// exponential delay from the per-instance backoff tracker. When the operator
// disabled delayed requeues (DefaultRequeueDuration==0), it honors that with
// requeue.None and does not force a timer — child watch events still drive the
// next cycle.
func (c *Controller) backoffRequeue(key client.ObjectKey, err error) error {
	if c.reconcileConfig.DefaultRequeueDuration == 0 {
		return requeue.None(err)
	}
	return requeue.NeededAfter(err, c.backoff.Next(key))
}

func (c *Controller) delayedRequeue(err error) error {
	if c.reconcileConfig.DefaultRequeueDuration == 0 {
		return requeue.None(err)
	}
	return requeue.NeededAfter(err, c.reconcileConfig.DefaultRequeueDuration)
}

func shouldReportInventoryError(applyErr, invErr error, hardApplyErr bool) bool {
	return applyErr == nil || (!hardApplyErr && !errors.Is(invErr, executor.ErrNotReady))
}

// pruneGate permits unrestricted pruning and inventory shrink only when fully
// resolved. Partial cycles may prune completed root templates; an observed empty
// collection counts, but skipped or unresolved templates do not. Hard errors veto both.
func pruneGate(rt *geruntime.Runtime, hardErr bool, unresolved []string) (fullyResolved bool, completed sets.Set[string]) {
	if hardErr {
		return false, nil
	}
	if len(unresolved) == 0 {
		return true, nil
	}
	completed = sets.New[string]()
	for _, n := range rt.Nodes() {
		if n.Kind() == compiler.NodeKindTemplate && n.Observed() != nil {
			completed.Insert(n.ID())
		}
	}
	completed.Delete(unresolved...)
	return false, completed
}

// ownedUnresolved narrows an ApplyResult.Unresolved list to the nodes that OWN
// managed resources — template nodes (renders land in Applied) and subgraph
// nodes (aggregate their children's Applied entries). Patch nodes (incl. the
// synthesized status writeback), ref nodes, and def nodes own nothing, so their
// being Unresolved must not restrict pruning or inventory shrink. This is the
// unresolved set fed to pruneGate. A NodeID that can't be resolved back to a node
// (e.g. a prefixed subgraph child ID) is conservatively treated as OWNING.
func ownedUnresolved(rt *geruntime.Runtime, unresolved []string) []string {
	if len(unresolved) == 0 {
		return unresolved
	}
	owning := make([]string, 0, len(unresolved))
	for _, id := range unresolved {
		n := rt.Node(id)
		if n == nil {
			// Unclassifiable (e.g. a subgraph-prefixed child ID): keep the
			// cycle partial rather than risk pruning a still-wanted resource.
			owning = append(owning, id)
			continue
		}
		switch n.Kind() {
		case compiler.NodeKindTemplate, compiler.NodeKindGraph:
			owning = append(owning, id)
		}
	}
	return owning
}

// requeueUntilRGDSpecPopulated handles a revision entry with no RGDSpec. There
// is no engine to run yet, so it requeues until the graphrevision controller
// reprocesses the revision and populates RGDSpec, at which point the instance
// reconciles on the next cycle.
func (c *Controller) requeueUntilRGDSpecPopulated(ctx context.Context, inst *unstructured.Unstructured, targetRevision int64) error {
	mark := NewConditionsMarkerFor(inst)
	mark.GraphResolutionFailed("graph-engine: revision entry has no RGDSpec")
	if err := c.updateConditionsStatus(ctx, inst, targetRevision); err != nil {
		c.log.V(1).Info("graph-engine: failed to update conditions status", "error", err)
	}
	return c.delayedRequeue(
		fmt.Errorf("graph-engine: revision entry has no RGDSpec; waiting for the graphrevision controller to repopulate it"),
	)
}

// reconcileApplySetInventory writes the ApplySet inventory metadata on the
// instance and prunes resources that left the desired set.
//
// The inventory is written as the UNION of the newly-applied group-kinds/
// namespaces and the prior parent "memory" (the values already recorded in the
// instance's ApplySet annotations).  Mirroring applyset.Project, this union
// guarantees the inventory never shrinks on a not-ready/degraded cycle — which
// is what keeps the deletion path from finding zero managed resources and
// orphaning children when a dependent is transiently withheld.
//
// Partial cycles prune only attributable members of completed templates and
// keep the superset inventory. Hard errors supply no completed templates.
// Only full owned resolution and conflict-free pruning permit exact-batch shrink.
func (c *Controller) reconcileApplySetInventory(
	ctx context.Context,
	log logr.Logger,
	inst *unstructured.Unstructured,
	applier *applyset.ApplySet,
	applied []v1alpha1.ManagedResource,
	supersetMeta applyset.Metadata,
	fullyResolved bool,
	completed sets.Set[string],
) error {
	if valErr := validateAppliedIdentities(applied); valErr != nil {
		return valErr
	}

	if applier == nil {
		applier = applyset.New(applyset.Config{
			Client:          c.client.Dynamic(),
			RESTMapper:      c.client.RESTMapper(),
			Log:             log,
			ParentNamespace: inst.GetNamespace(),
		}, inst)
	}

	// If pre-apply union was empty, compute superset now from the applied set and parent memory.
	if len(supersetMeta.GroupKinds) == 0 {
		batchMeta := applySetMetadataFromApplied(inst, applied)
		var unionErr error
		supersetMeta, unionErr = applier.Union(batchMeta)
		if unionErr != nil {
			log.V(1).Info("graph-engine: applyset union failed", "error", unionErr)
			return fmt.Errorf("applyset union: %w", unionErr)
		}
	}

	// Even when we cannot shrink, we MUST durably record the inventory scope
	// of what actually landed this cycle. A child whose namespace is computed
	// from a CEL reference can be applied into (say) target-ns while a SIBLING
	// node is still unresolved. Pre-apply projection only captured that
	// namespace if the node resolved in memory; a node that resolved only at
	// apply time (its ref became available mid-cycle) contributes nothing to the
	// pre-apply superset, so target-ns is absent from the persisted
	// AdditionalNamespaces. Deletion derives its search scope solely from that
	// persisted metadata (PruneScope), so without this grow-only write the child
	// is orphaned: teardown never searches target-ns and falls back to the
	// parent namespace. Union the applied batch into the persisted inventory
	// (grow-only) so the applied namespace/GroupKind survive to
	// the delete path, then defer the exact-batch shrink until fully resolved.
	if !fullyResolved {
		grownMeta, unionErr := applier.Union(applySetMetadataFromApplied(inst, applied))
		if unionErr != nil {
			log.V(1).Info("graph-engine: applyset union of applied batch failed", "error", unionErr)
			return fmt.Errorf("applyset union of applied batch: %w", unionErr)
		}
		if err := c.patchInstanceApplySetMetadata(ctx, inst, grownMeta); err != nil {
			log.V(1).Info("graph-engine: failed to grow inventory for partially-resolved apply", "error", err)
			return fmt.Errorf("grow inventory for partially-resolved apply: %w", err)
		}
		if len(completed) == 0 {
			return nil
		}
	}

	_, conflictFree, err := c.pruneGraphEngineOrphans(ctx, log, applier, applied, supersetMeta, completed)
	if err != nil {
		return err
	}

	// Align the inventory to the exact applied batch when fully resolved.
	if fullyResolved && conflictFree {
		batchMeta := applySetMetadataFromApplied(inst, applied)
		if err := c.patchInstanceApplySetMetadata(ctx, inst, batchMeta); err != nil {
			log.V(1).Info("graph-engine: failed to align inventory after apply/prune", "error", err)
			return fmt.Errorf("align inventory after apply/prune: %w", err)
		}
	}
	if !conflictFree {
		// A prune orphan could not be deleted because a different object now
		// occupies its tracked identity (UID-precondition conflict). The orphan
		// is left in place and the inventory is NOT shrunk, so without an
		// explicit requeue the conflict would linger until an unrelated event.
		// Surface it as a soft not-ready so the caller requeues and retries the
		// prune on the next cycle (the object occupying the identity may itself
		// be mid-deletion). Not a hard error: apply itself succeeded.
		return fmt.Errorf("prune left an unresolved UID conflict; will retry: %w", executor.ErrNotReady)
	}
	return nil
}

// validateAppliedIdentities checks that no two distinct nodeIDs in the applied set
// target the exact same Kubernetes object identity (GVK, namespace, and name).
func validateAppliedIdentities(applied []v1alpha1.ManagedResource) error {
	seen := make(map[string]string, len(applied))
	var conflicts []string
	for _, r := range applied {
		key := fmt.Sprintf("%s/%s/%s/%s", r.APIVersion, r.Kind, r.Namespace, r.Name)
		if existingNodeID, ok := seen[key]; ok && existingNodeID != r.NodeID {
			conflicts = append(conflicts, fmt.Sprintf("node %q conflicts with node %q for %s", r.NodeID, existingNodeID, key))
		}
		seen[key] = r.NodeID
	}
	if len(conflicts) > 0 {
		return fmt.Errorf("%w: %s", applyset.ErrDuplicateResource, strings.Join(conflicts, ", "))
	}
	return nil
}

// preApplyApplySetInventory projects candidate metadata from the runtime in memory,
// computes the superset inventory, and persists it to the parent instance before
// any cluster SSA writes.
func (c *Controller) preApplyApplySetInventory(
	ctx context.Context,
	log logr.Logger,
	inst *unstructured.Unstructured,
	rt *geruntime.Runtime,
) (applyset.Metadata, *applyset.ApplySet, error) {
	applier := applyset.New(applyset.Config{
		Client:          c.client.Dynamic(),
		RESTMapper:      c.client.RESTMapper(),
		Log:             log,
		ParentNamespace: inst.GetNamespace(),
	}, inst)

	candidateMeta, candidates := c.candidateMetadata(rt, inst)
	supersetMeta, projErr := applier.Union(candidateMeta)
	if projErr != nil {
		log.Error(projErr, "graph-engine: pre-apply applyset union failed")
		return supersetMeta, applier, c.delayedRequeue(fmt.Errorf("pre-apply applyset union failed: %w", projErr))
	}
	// Project validates the stable rendered identities. Keep the broader union
	// above for inventory: unresolved nodes still contribute fallback scope.
	if _, err := applier.Project(candidates); err != nil {
		return supersetMeta, applier, c.delayedRequeue(fmt.Errorf("pre-apply applyset projection failed: %w", err))
	}

	if err := c.patchInstanceApplySetMetadata(ctx, inst, supersetMeta); err != nil {
		log.Error(err, "graph-engine: failed to patch pre-apply superset inventory")
		return supersetMeta, applier, c.delayedRequeue(fmt.Errorf("patch pre-apply superset inventory: %w", err))
	}
	return supersetMeta, applier, nil
}

// candidateMetadata collects candidate ApplySet metadata (GroupKinds and
// AdditionalNamespaces) expected to be managed this cycle from the runtime's template
// nodes, plus resolved schema-only resources for pre-apply identity validation.
func (c *Controller) candidateMetadata(rt *geruntime.Runtime, inst *unstructured.Unstructured) (applyset.Metadata, []applyset.Resource) {
	rt = newProjectionRuntime(rt)

	meta := applyset.Metadata{
		ID:                   applyset.ID(inst),
		Tooling:              applyset.ToolingID(),
		GroupKinds:           sets.New[schema.GroupKind](),
		AdditionalNamespaces: sets.New[string](),
	}
	var candidates []applyset.Resource
	parentNS := inst.GetNamespace()

	// Seed Def nodes (such as the synthesized `schema` instance node) into the runtime
	// scope first so that includeWhen expressions and template expressions referencing
	// `schema.spec...` can resolve in memory.
	for _, n := range rt.Nodes() {
		if n.Kind() == compiler.NodeKindDef {
			if desired, err := n.Resolve(); err == nil && len(desired) > 0 {
				n.SetObserved(desired, desired)
				if n.IsCollection() {
					list := make([]any, 0, len(desired))
					for _, obj := range desired {
						list = append(list, obj.Object)
					}
					rt.Set(n.ID(), list)
				} else {
					rt.Set(n.ID(), desired[0].Object)
				}
				if rt.Program() != nil {
					if sc, ok := rt.Program().NodeSchemas[n.ID()]; ok && sc != nil {
						rt.Scope()[n.ID()] = celunstructured.UnstructuredToVal(desired[0].Object, &openapi.Schema{Schema: sc})
					}
				}
			}
		}
	}

	for _, n := range rt.Nodes() {
		if n.Kind() != compiler.NodeKindTemplate {
			continue
		}

		// Skip nodes whose inclusion resolves false in this projection to avoid
		// fighting the post-apply inventory shrink. A placeholder-backed verdict
		// can be wrong: its GroupKind is then only recorded after apply. On an
		// IsIgnored error we can't decide, so keep the candidate.
		ignored, inclusionErr := n.IsIgnored()
		if inclusionErr == nil && ignored {
			continue
		}

		// Only the RGD's literal schema node is stable before the walk. Any
		// resource dependency (including in the body or conditions) can still
		// be a soft-dependency placeholder rather than its observed value.
		stable := inclusionErr == nil && !n.DynamicGVK()
		for _, dep := range n.Spec().HardDepIDs() {
			if dep != rgdadapter.SchemaNodeID {
				stable = false
				break
			}
		}

		// If the node resolves cleanly in memory, extract its rendered GroupKinds
		// and additional namespaces directly from the rendered objects.
		if desired, err := n.Resolve(); err == nil {
			for _, obj := range desired {
				gvk := obj.GroupVersionKind()
				if gvk.Kind != "" {
					meta.GroupKinds.Insert(gvk.GroupKind())
				}
				ns := obj.GetNamespace()
				if ns == "" && n.Namespaced() {
					ns = parentNS
				}
				if ns != "" && ns != parentNS {
					meta.AdditionalNamespaces.Insert(ns)
				}
				if stable && obj.GetName() != "" && (!n.Namespaced() || ns != "") {
					// Project compares authored namespaces before defaulting them.
					obj.SetNamespace(ns)
					candidates = append(candidates, applyset.Resource{ID: n.ID(), Object: obj})
				}
			}
			continue
		}

		// Fallback for nodes that cannot resolve yet (e.g. data pending on an
		// unready upstream resource): extract static GroupKind from the compiled spec.
		if specObj := n.Spec().Object; specObj != nil {
			gvk := specObj.GroupVersionKind()
			if gvk.Kind != "" {
				meta.GroupKinds.Insert(gvk.GroupKind())
			}
		}
	}
	return meta, candidates
}

// newProjectionRuntime keeps cached includeWhen verdicts against absent
// dependencies and speculative Def observations out of the execution runtime.
func newProjectionRuntime(rt *geruntime.Runtime) *geruntime.Runtime {
	opts := []geruntime.Option{
		geruntime.WithSeedScope(rt.Scope()),
		geruntime.WithMaxCollectionSize(rt.MaxCollectionSize()),
	}
	if schemaNode := rt.Node(rgdadapter.SchemaNodeID); schemaNode != nil {
		// Cached Programs have an empty schema payload; preserve its effective value.
		if desired, err := schemaNode.Resolve(); err == nil && len(desired) == 1 {
			opts = append(opts, geruntime.WithNodeObjectOverride(rgdadapter.SchemaNodeID, desired[0]))
		}
	}
	return geruntime.New(rt.Program(), rt.Graph(), opts...)
}

// applySetMetadataFromApplied builds ApplySet inventory metadata from only the
// resources applied this cycle (the "batch" set), excluding the parent
// namespace from AdditionalNamespaces per KEP-3659.
func applySetMetadataFromApplied(inst *unstructured.Unstructured, applied []v1alpha1.ManagedResource) applyset.Metadata {
	meta := applyset.Metadata{
		ID:                   applyset.ID(inst),
		Tooling:              applyset.ToolingID(),
		GroupKinds:           sets.New[schema.GroupKind](),
		AdditionalNamespaces: sets.New[string](),
	}
	parentNS := inst.GetNamespace()
	for _, r := range applied {
		gv, err := schema.ParseGroupVersion(r.APIVersion)
		if err != nil {
			continue
		}
		meta.GroupKinds.Insert(schema.GroupKind{Group: gv.Group, Kind: r.Kind})
		// AdditionalNamespaces excludes the parent namespace per KEP-3659.
		if r.Namespace != "" && r.Namespace != parentNS {
			meta.AdditionalNamespaces.Insert(r.Namespace)
		}
	}
	return meta
}

// pruneGraphEngineOrphans discovers applyset members not in the applied set and
// deletes them in reverse apply-order (dependents before dependencies).  It
// returns whether any orphan was actually removed and whether the prune was
// free of UID conflicts.  NotFound and UID-conflict deletes are tolerated by
// DeleteOrphan; a conflict leaves the object in place and is reported so the
// caller keeps the superset inventory for a later retry.
// A non-nil completed set restricts deletion to those current root templates.
func (c *Controller) pruneGraphEngineOrphans(
	ctx context.Context,
	log logr.Logger,
	applier *applyset.ApplySet,
	applied []v1alpha1.ManagedResource,
	supersetMeta applyset.Metadata,
	completed sets.Set[string],
) (pruned bool, conflictFree bool, err error) {
	keepUIDs := sets.New[types.UID]()
	for _, r := range applied {
		if r.UID != "" {
			keepUIDs.Insert(types.UID(r.UID))
		}
	}

	candidates, err := applier.ListOrphans(ctx, applyset.PruneOptions{
		KeepUIDs: keepUIDs,
		Scope:    supersetMeta.PruneScope(),
	})
	if err != nil {
		return false, false, fmt.Errorf("list orphans: %w", err)
	}
	if len(candidates) == 0 {
		return false, true, nil
	}

	// Delete dependents before dependencies: sort by the persisted apply-order
	// annotation descending.  Unmapped/invalid orders sort first (treated as
	// the highest wave) so nodes removed from the graph entirely are deleted
	// first.
	sort.SliceStable(candidates, func(i, j int) bool {
		return orphanApplyOrder(candidates[i]) > orphanApplyOrder(candidates[j])
	})

	conflicts := 0
	for _, candidate := range candidates {
		if completed != nil {
			id := candidate.Object.GetAnnotations()[metadata.NodePathAnnotation]
			if id == "" {
				// Pre-node-path objects carry the bare root ID in their label.
				id = candidate.Object.GetLabels()[metadata.NodeIDLabel]
			}
			if !completed.Has(id) {
				continue
			}
		}
		if deletionPolicyOf(candidate.Object) == metadata.DeletionPolicyOrphaned {
			res, rerr := applier.ReleaseOrphan(ctx, candidate)
			if rerr != nil {
				return pruned, false, fmt.Errorf("release orphan: %w", rerr)
			}
			if res.Released {
				pruned = true
			}
			if res.Conflict {
				conflicts++
			}
			continue
		}
		res, derr := applier.DeleteOrphan(ctx, candidate)
		if derr != nil {
			return pruned, false, fmt.Errorf("delete orphan: %w", derr)
		}
		if res.Pruned != nil {
			pruned = true
		}
		if res.Conflict {
			conflicts++
		}
	}
	if conflicts > 0 {
		log.V(1).Info("graph-engine: prune skipped resources due to UID conflicts; keeping superset inventory", "conflicts", conflicts)
		return pruned, false, nil
	}
	return pruned, true, nil
}

// orphanApplyOrder reads the persisted reverse-topological apply-order wave for
// an orphan candidate.  Missing/invalid orders return max int so unmapped
// resources (whose node was removed from the graph) are deleted first.
func orphanApplyOrder(candidate applyset.OrphanCandidate) int {
	raw := candidate.Object.GetAnnotations()[metadata.ApplyOrderAnnotation]
	order, err := strconv.Atoi(raw)
	if err != nil {
		return int(^uint(0) >> 1)
	}
	return order
}

// patchInstanceApplySetMetadata writes the supplied ApplySet inventory metadata
// on the instance.  All four KEP-3659 annotations (tooling, contains-group-
// kinds, additional-namespaces, and the inventory hash) plus the parent-id
// label are written together so they stay mutually consistent — writing
// group-kinds without recomputing the hash would fail ValidateParentInventory
// and wedge deletion.
// instanceClient returns the dynamic ResourceInterface for the parent instance,
// namespaced to the instance when the RGD is namespace-scoped.
func (c *Controller) instanceClient(inst *unstructured.Unstructured) dynamic.ResourceInterface {
	ri := c.client.Dynamic().Resource(c.gvrFor(inst))
	if c.namespaced {
		return ri.Namespace(inst.GetNamespace())
	}
	return ri
}

// gvrFor returns the instance GVR at the version the object itself carries.
// With multiple served versions the registered GVR (the hub at registration
// time) may differ from the version an instance is read and written under;
// writing through the wrong version loses fields the hub does not declare.
func (c *Controller) gvrFor(inst *unstructured.Unstructured) schema.GroupVersionResource {
	gvr := c.gvr
	if version := inst.GroupVersionKind().Version; version != "" {
		gvr.Version = version
	}
	return gvr
}

// getInstanceAtVersion reads the instance through a specific served version of
// its CRD.
func (c *Controller) getInstanceAtVersion(
	ctx context.Context,
	inst *unstructured.Unstructured,
	apiVersion string,
) (*unstructured.Unstructured, error) {
	gvr := c.gvr
	gvr.Version = apiVersion
	ri := c.client.Dynamic().Resource(gvr)
	if c.namespaced {
		return ri.Namespace(inst.GetNamespace()).Get(ctx, inst.GetName(), metav1.GetOptions{})
	}
	return ri.Get(ctx, inst.GetName(), metav1.GetOptions{})
}

func (c *Controller) patchInstanceApplySetMetadata(ctx context.Context, inst *unstructured.Unstructured, meta applyset.Metadata) error {
	wantLabels := meta.Labels()
	wantAnnotations := meta.Annotations()

	// Fast-path: skip the write when the inventory is already correct.
	if inventoryUpToDate(inst, wantLabels, wantAnnotations) {
		return nil
	}

	patchObj := instanceSSAPatch(inst)
	patchObj.SetLabels(wantLabels)
	patchObj.SetAnnotations(wantAnnotations)

	instClient := c.instanceClient(inst)
	updated, err := instClient.Apply(ctx, inst.GetName(), patchObj, metav1.ApplyOptions{
		FieldManager: applyset.FieldManager + "-parent",
		Force:        true,
	})
	if err != nil {
		return err
	}
	if updated != nil {
		inst.SetLabels(updated.GetLabels())
		inst.SetAnnotations(updated.GetAnnotations())
		inst.SetResourceVersion(updated.GetResourceVersion())
	} else {
		inst.SetLabels(wantLabels)
		anns := inst.GetAnnotations()
		if anns == nil {
			anns = make(map[string]string)
		}
		maps.Copy(anns, wantAnnotations)
		inst.SetAnnotations(anns)
	}
	return nil
}

// reconcilePatchContributions releases contributions that are no longer desired (pruned)
// and persists the updated patch-contribution inventory on the instance.
func (c *Controller) reconcilePatchContributions(
	ctx context.Context,
	log logr.Logger,
	inst *unstructured.Unstructured,
	priorContribs, currentContribs []executor.Contribution,
	applyErr error,
) error {
	if applyErr != nil {
		// Soft or hard failure — keep the union so a future reconcile can
		// release contributions we couldn't observe cleanly this cycle.
		if perr := c.persistContributions(ctx, inst, controllergraph.UnionContributions(priorContribs, currentContribs)); perr != nil {
			log.Error(perr, "graph-engine: failed to persist union patch contributions")
		}
		return applyErr
	}

	// Clean apply: release contributions whose patch node was removed or
	// whose target changed, then persist the current inventory. Release runs
	// before persist so a release failure keeps the prior inventory for the
	// next reconcile.
	if released := controllergraph.DiffContributions(priorContribs, currentContribs); len(released) > 0 {
		if relErr := c.graphEngineExecutor.Release(ctx, released); relErr != nil {
			log.Error(relErr, "graph-engine: release contributions failed")
			if perr := c.persistContributions(ctx, inst, controllergraph.UnionContributions(priorContribs, currentContribs)); perr != nil {
				log.Error(perr, "graph-engine: failed to persist union patch contributions on release error")
			}
			return relErr
		}
	}
	if perr := c.persistContributions(ctx, inst, currentContribs); perr != nil {
		log.Error(perr, "graph-engine: failed to persist patch contributions")
		return perr
	}
	return nil
}

// persistContributions writes the patch-contribution inventory onto the
// instance as an annotation, patching only when the value changed. An empty
// inventory drops the annotation.
func (c *Controller) persistContributions(ctx context.Context, inst *unstructured.Unstructured, contribs []executor.Contribution) error {
	value, err := controllergraph.MarshalContributions(contribs)
	if err != nil {
		return fmt.Errorf("marshal contributions: %w", err)
	}
	if inst.GetAnnotations()[metadata.PatchContributionsAnnotation] == value {
		return nil
	}

	var annVal any
	if value != "" {
		annVal = value
	}
	patchData, err := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"annotations": map[string]any{
				metadata.PatchContributionsAnnotation: annVal,
			},
		},
	})
	if err != nil {
		return fmt.Errorf("marshal patch contributions patch: %w", err)
	}

	instClient := c.instanceClient(inst)
	updated, err := instClient.Patch(ctx, inst.GetName(), types.MergePatchType, patchData, metav1.PatchOptions{})
	if err != nil {
		return fmt.Errorf("persist contributions: %w", err)
	}
	if updated != nil {
		inst.SetAnnotations(updated.GetAnnotations())
		inst.SetResourceVersion(updated.GetResourceVersion())
	} else {
		anns := inst.GetAnnotations()
		if anns == nil {
			anns = map[string]string{}
		}
		if value == "" {
			delete(anns, metadata.PatchContributionsAnnotation)
		} else {
			anns[metadata.PatchContributionsAnnotation] = value
		}
		inst.SetAnnotations(anns)
	}
	return nil
}

// inventoryUpToDate reports whether inst already carries every supplied
// ApplySet label/annotation with the same value.
func inventoryUpToDate(inst *unstructured.Unstructured, wantLabels, wantAnnotations map[string]string) bool {
	haveLabels := inst.GetLabels()
	for k, v := range wantLabels {
		if haveLabels[k] != v {
			return false
		}
	}
	haveAnnotations := inst.GetAnnotations()
	for k, v := range wantAnnotations {
		if haveAnnotations[k] != v {
			return false
		}
	}
	return true
}

// persistRejectedGraphEngineStatus persists conditions and state without running
// child or author-status patches, then returns the original rejection for requeue.
func (c *Controller) persistRejectedGraphEngineStatus(
	ctx context.Context,
	inst *unstructured.Unstructured,
	wireStatus map[string]any,
	rt *geruntime.Runtime,
	rgd *v1alpha1.ResourceGraphDefinition,
	revs *instanceRevisions,
	hasAuthorConditions bool,
	rejection error,
) error {
	if err := c.persistGraphEngineStatus(ctx, inst, wireStatus, rt, rgd, true, revs, hasAuthorConditions); err != nil {
		return err
	}
	return rejection
}

// persistGraphEngineStatus composes the controller-owned status surface for the
// instance (built-in conditions, author conditions when the RGD declares them,
// and .status.state) and persists it through persistConditionsAndState, reusing
// the statusesMatch skip-write and the state-transition metric. The author
// status FIELDS are NOT written here — the synthesized status patch node owns
// them under its own field manager, so the controller's writer and the node's
// writer touch disjoint fields.
//
// degraded forces state=Error regardless of condition readiness.
//
// revs is non-nil when GraphRevisionPinning is enabled; it adds the revision
// the instance reconciled against and the revision it targets to the written
// status, including on degraded cycles, so a stuck instance still reports
// where it stands. An instance that never ran a revision records none.
func (c *Controller) persistGraphEngineStatus(
	ctx context.Context,
	inst *unstructured.Unstructured,
	wireStatus map[string]any,
	rt *geruntime.Runtime,
	rgd *v1alpha1.ResourceGraphDefinition,
	degraded bool,
	revs *instanceRevisions,
	hasAuthorConditions bool,
) error {
	previousState, _ := wireStatus["state"].(string)

	// Only conditions, state and the revision fields: author status fields
	// belong to the patch node.
	status := map[string]any{}
	if revs != nil {
		if revs.Current > 0 {
			status["graphRevision"] = revs.Current
		}
		status["targetGraphRevision"] = revs.Target
	}

	builtins := builtinConditions(inst)
	status["conditions"] = conditionsToInterfaceSlice(builtins)

	cs := condSet.For(&unstructuredWrapper{inst})
	switch {
	case degraded:
		status["state"] = string(v1alpha1.InstanceStateError)
	case cs.IsRootReady():
		status["state"] = string(v1alpha1.InstanceStateActive)
	default:
		status["state"] = string(v1alpha1.InstanceStateInProgress)
	}

	if hasAuthorConditions {
		authored, incomplete, condErr := rgdadapter.ProjectInstanceConditions(rt, rgd, builtins, c.reconcileConfig.CELCostLimit)
		prev, _ := wireStatus["conditions"].([]any)
		previous := decodeConditions(prev)
		stamped := stampAuthorConditions(authored, previous, inst.GetGeneration())
		if incomplete {
			stamped = mergeWithPrevious(stamped, previous)
		}
		status["conditions"] = conditionsToInterfaceSlice(stamped)
		if condErr != nil {
			c.log.Error(condErr, "graph-engine: author conditions degraded; setting state=Error")
			status["state"] = string(v1alpha1.InstanceStateError)
		}
	}

	return c.persistConditionsAndState(ctx, inst, wireStatus, status, previousState)
}

// isSoftFieldManagerConflict reports whether err signals both not-ready and a
// field-manager conflict.
func isSoftFieldManagerConflict(err error) bool {
	return errors.Is(err, executor.ErrNotReady) && errors.Is(err, executor.ErrFieldManagerConflict)
}

// isResourceDeleting reports whether err (an executor apply error) signals a
// managed resource that is currently terminating. It matches both the
// distinguishable sentinel and the typed error the executor wraps.
func isResourceDeleting(err error) bool {
	// (*ResourceDeletingError).Is reports ErrResourceDeleting, so errors.Is
	// matches the typed error anywhere in the chain — no separate errors.As.
	return errors.Is(err, executor.ErrResourceDeleting)
}

// applyInstanceIdentityAnnotations stamps the preserved identity values onto a
// managed resource. A nil map (nothing was hashed) leaves obj untouched.
func applyInstanceIdentityAnnotations(obj *unstructured.Unstructured, annotations map[string]string) {
	if len(annotations) == 0 {
		return
	}
	existing := obj.GetAnnotations()
	if existing == nil {
		existing = make(map[string]string, len(annotations))
	}
	maps.Copy(existing, annotations)

	obj.SetAnnotations(existing)
}
