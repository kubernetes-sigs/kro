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

package resourcegraphdefinition

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"time"

	v1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	internalv1alpha1 "github.com/kubernetes-sigs/kro/api/internal.kro.run/v1alpha1"
	"github.com/kubernetes-sigs/kro/api/v1alpha1"
	kroclient "github.com/kubernetes-sigs/kro/pkg/client"
	instancectrl "github.com/kubernetes-sigs/kro/pkg/controller/instance"
	"github.com/kubernetes-sigs/kro/pkg/features"
	"github.com/kubernetes-sigs/kro/pkg/graph"
	graphhash "github.com/kubernetes-sigs/kro/pkg/graph/hash"
	"github.com/kubernetes-sigs/kro/pkg/graph/revisions"
	"github.com/kubernetes-sigs/kro/pkg/metadata"
	"github.com/kubernetes-sigs/kro/pkg/metrics"
)

var errGraphRevisionsNotResolved = errors.New("graph revisions not resolved")

const (
	graphRevisionIssueReasonNoRevision  = "no_revision"
	graphRevisionIssueReasonSpecChanged = "spec_changed"

	graphRevisionWaitReasonWarmingUp = "warming_up"
	graphRevisionWaitReasonCompiling = "compiling"
	graphRevisionWaitReasonSettling  = "settling"

	graphRevisionResolutionResultServe  = "serve"
	graphRevisionResolutionResultIssue  = "issue"
	graphRevisionResolutionResultWait   = "wait"
	graphRevisionResolutionResultFailed = "failed"

	graphRevisionRegistryMissReasonLatestNotWarmed  = "latest_not_warmed"
	graphRevisionRegistryMissReasonRuntimeEntryMiss = "runtime_entry_missing"
)

// reconcileResourceGraphDefinition orchestrates the reconciliation of a ResourceGraphDefinition.
//
// See KREP-013 for the full design.
//  1. Reconcile graph revisions to determine whether serving can
//     continue, must wait, or must issue a new revision.
//  2. If issuance is required, build and validate the current graph, create a
//     new GraphRevision, and wait for the GR controller to compile it.
//  3. Once the latest revision is compiled, ensure the CRD and microcontroller.
//  4. Garbage-collect old GraphRevisions per --rgd-max-graph-revisions.
func (r *ResourceGraphDefinitionReconciler) reconcileResourceGraphDefinition(
	ctx context.Context,
	rgd *v1alpha1.ResourceGraphDefinition,
) (ctrl.Result, []string, []v1alpha1.ResourceInformation, error) {
	log := ctrl.LoggerFrom(ctx)
	mark := NewConditionsMarkerFor(rgd)
	resolutionResult := ""
	if rgd.Spec.Rollout != nil && !features.FeatureGate.Enabled(features.GraphRevisionPinning) {
		err := fmt.Errorf("spec.rollout requires the GraphRevisionPinning feature gate to be enabled")
		mark.ResourceGraphInvalid(err.Error())
		return ctrl.Result{}, nil, nil, err
	}
	defer func() {
		if resolutionResult != "" {
			metrics.RGDGraphRevisionResolutionTotal.WithLabelValues(resolutionResult).Inc()
		}
	}()

	currentSpecHash, err := graphhash.Spec(rgd.Spec)
	if err != nil {
		resolutionResult = graphRevisionResolutionResultFailed
		mark.ResourceGraphInvalid(err.Error())
		return ctrl.Result{}, nil, nil, err
	}

	graphRevisions, hasTerminating, orphanIndices, err := r.listGraphRevisions(ctx, rgd)
	if err != nil {
		resolutionResult = graphRevisionResolutionResultFailed
		return ctrl.Result{}, nil, nil, fmt.Errorf("listing graph revisions: %w", err)
	}

	// Adopt orphaned revisions by stamping the current RGD's ownerReference.
	// This restores cascade-delete semantics and .Owns() watch coverage.
	if len(orphanIndices) > 0 {
		if err := r.adoptGraphRevisions(ctx, rgd, graphRevisions, orphanIndices); err != nil {
			return ctrl.Result{}, nil, nil, fmt.Errorf("adopting orphaned graph revisions: %w", err)
		}
	}

	// If no live revisions exist, clear any stale registry entries from a
	// previous RGD with the same name. At this point hasTerminating is false,
	// so all old revisions are fully gone — any remaining registry entries
	// are orphaned leftovers.
	if len(graphRevisions) == 0 && !hasTerminating {
		r.revisionsRegistry.DeleteAll(rgd.Name)
	}

	latestRevisionView, warmed := r.getLatestGraphRevisionView(rgd.Name, graphRevisions)
	if err := r.resolveGraphRevisions(rgd, currentSpecHash, latestRevisionView, hasTerminating, warmed, mark); err != nil {
		if errors.Is(err, errGraphRevisionsNotResolved) {
			resolutionResult = graphRevisionResolutionResultWait
			return ctrl.Result{RequeueAfter: r.cfg.ProgressRequeueDelay}, rgd.Status.TopologicalOrder, rgd.Status.Resources, nil
		}
		resolutionResult = graphRevisionResolutionResultFailed
		return ctrl.Result{}, rgd.Status.TopologicalOrder, rgd.Status.Resources, err
	}

	latestRevision := latestRevisionView.Revision
	noRevision := latestRevision == nil
	// Safe to deref RuntimeEntry: resolveGraphRevisions returns
	// errGraphRevisionsNotResolved when RuntimeEntry is nil, so reaching
	// here with a non-nil revision guarantees RuntimeEntry is set.
	specChanged := !noRevision && latestRevisionView.RuntimeEntry.SpecHash != currentSpecHash
	if noRevision || specChanged {
		reason := "spec changed"
		issueReason := graphRevisionIssueReasonSpecChanged
		if noRevision {
			reason = "no existing revision"
			issueReason = graphRevisionIssueReasonNoRevision
		}
		log.V(1).Info("building resource graph definition", "reason", reason)
		// TODO(amine): replace with a lighter validation-only pass that doesn't
		// produce a full compiled graph.
		if _, _, err := r.buildResourceGraphDefinition(ctx, rgd); err != nil {
			resolutionResult = graphRevisionResolutionResultFailed
			mark.ResourceGraphInvalid(err.Error())
			return ctrl.Result{}, nil, nil, err
		}
		mark.ResourceGraphValid()

		floor, err := r.revisionFloor(ctx, rgd)
		if err != nil {
			resolutionResult = graphRevisionResolutionResultFailed
			return ctrl.Result{}, rgd.Status.TopologicalOrder, rgd.Status.Resources, fmt.Errorf("finding the graph revisions instances hold: %w", err)
		}
		revision := max(rgd.Status.LastIssuedRevision, latestRevisionView.RevisionNumber, floor) + 1
		createdGR, createErr := r.createGraphRevision(ctx, rgd, revision, currentSpecHash)
		if createErr != nil {
			resolutionResult = graphRevisionResolutionResultFailed
			mark.ResourceGraphInvalid(createErr.Error())
			return ctrl.Result{}, nil, nil, createErr
		}
		rgd.Status.LastIssuedRevision = createdGR.Spec.Revision
		mark.GraphRevisionsCompiling(createdGR.Spec.Revision)
		metrics.RGDGraphRevisionIssueTotal.WithLabelValues(issueReason).Inc()
		resolutionResult = graphRevisionResolutionResultIssue
		return ctrl.Result{RequeueAfter: r.cfg.ProgressRequeueDelay}, rgd.Status.TopologicalOrder, rgd.Status.Resources, nil
	}

	topologicalOrder, resourcesInfo, err := r.ensureServingState(
		ctx,
		rgd,
		latestRevisionView.RuntimeEntry.CompiledGraph,
		mark,
	)

	// Best-effort retention GC: runs inline after serving state is established.
	// Failures are logged and recorded as a metric but do not block the reconcile.
	if gcErr := r.garbageCollectGraphRevisions(ctx, rgd); gcErr != nil {
		log.Error(gcErr, "failed to garbage collect graph revisions", "name", rgd.Name)
	}

	// Storage version migration rewrites objects stored under a version the
	// CRD no longer stores. It works off the live CRD, so it runs even when
	// the desired spec could not be applied: an edit that retires a version is
	// rejected precisely while objects are still stored under it, and the
	// migration is what unblocks it.
	migrationDone := true
	if features.FeatureGate.Enabled(features.MultiVersionSchema) {
		done, migrateErr := r.reconcileStorageMigration(ctx, rgd)
		switch {
		case migrateErr != nil && err == nil:
			resolutionResult = graphRevisionResolutionResultFailed
			return ctrl.Result{}, topologicalOrder, resourcesInfo, migrateErr
		case migrateErr != nil:
			// A serving failure is the user-visible one; keep it.
			log.Error(migrateErr, "failed to migrate stored versions", "name", rgd.Name)
		default:
			migrationDone = done
		}
	}

	if err != nil {
		resolutionResult = graphRevisionResolutionResultFailed
		return ctrl.Result{}, topologicalOrder, resourcesInfo, err
	}
	resolutionResult = graphRevisionResolutionResultServe

	if !migrationDone {
		r.migrationPolls.Store(rgd.UID, servingState{latestRevisionView.RuntimeEntry.CompiledGraph, rgd.Generation})
		return ctrl.Result{RequeueAfter: r.cfg.ProgressRequeueDelay}, topologicalOrder, resourcesInfo, nil
	}
	return ctrl.Result{}, topologicalOrder, resourcesInfo, nil
}

// setupMicroController creates a new controller instance with the required configuration
func (r *ResourceGraphDefinitionReconciler) setupMicroController(
	rgd *v1alpha1.ResourceGraphDefinition,
	processedRGD *graph.Graph,
	instanceLabeler metadata.Labeler,
) *instancectrl.Controller {
	gvr := processedRGD.Instance.Meta.GVR
	instanceLogger := r.instanceLogger.WithName(fmt.Sprintf("%s-controller", gvr.Resource)).WithValues(
		"controller", gvr.Resource,
		"controllerGroup", processedRGD.CRD.Spec.Group,
		"controllerKind", processedRGD.CRD.Spec.Names.Kind,
	)

	instCtrl := instancectrl.NewController(
		instanceLogger,
		instancectrl.ReconcileConfig{
			DefaultRequeueDuration: r.cfg.InstanceRequeueInterval,
			HasAuthorConditions:    len(processedRGD.Instance.Conditions) > 0,
			MaxCollectionSize:      r.cfg.RGDConfig.MaxCollectionSize,
			ApplyConcurrency:       r.cfg.ApplyConcurrency,
			CELCostLimit:           r.cfg.CELCostLimit,
			RolloutStrategy:        rolloutStrategy(rgd),
		},
		gvr,
		r.revisionsRegistry.ResolverFor(rgd.Name),
		processedRGD.Instance.Meta.Namespaced,
		r.clientSet,
		instanceLabeler,
		r.metadataLabeler,
		r.dynamicController.Coordinator(),
		// recorder keyed by CRD name to uniquely identify the event source
		r.newEventRecorder(fmt.Sprintf("kro/%s-controller", processedRGD.CRD.Name)),
		// graphEngineClient: the controller-runtime client used by the Graph
		// engine executor.  r.Client is set by SetupWithManager, which always
		// runs before the first micro-controller is created.
		r.Client,
	)

	// Wire the graph-engine compiler.  The compiler is injected separately
	// (two-phase init) because it owns a rest.Config reference that the
	// instance controller does not otherwise need.
	instCtrl.WithGraphEngineCompiler(r.graphEngineCompiler)
	return instCtrl
}

// resolveGraphRevisions determines whether the RGD can proceed to serving
// or must wait for revision state to stabilize.
//
// Decision order:
//  1. Terminating revisions exist → wait for GC to settle before making decisions.
//  2. Latest revision not in informer cache → wait for cache warmup.
//  3. No revisions exist → caller issues a fresh revision.
//  4. Latest revision in informer but not in registry → wait for GR controller
//     to process it (avoids issuing a duplicate).
//  5. Hash mismatch → caller revalidates the spec and issues a new revision.
//  6. Latest revision is Active → graph revisions resolved, proceed to serving.
//  7. Latest revision is Pending → wait for GR controller to compile.
//  8. Latest revision is Failed → surface the failure, no requeue.
//
// Returns errGraphRevisionsNotResolved for cases that need a requeue, nil for
// cases where the caller should proceed, and a real error for terminal failures.
func (r *ResourceGraphDefinitionReconciler) resolveGraphRevisions(
	rgd *v1alpha1.ResourceGraphDefinition,
	currentSpecHash string,
	latestRevisionView latestGraphRevisionView,
	hasTerminating bool,
	warmed bool,
	mark *ConditionsMarker,
) error {
	if hasTerminating {
		metrics.RGDGraphRevisionWaitTotal.WithLabelValues(graphRevisionWaitReasonSettling).Inc()
		mark.GraphRevisionsSettling()
		return errGraphRevisionsNotResolved
	}

	if !warmed {
		metrics.RGDGraphRevisionWaitTotal.WithLabelValues(graphRevisionWaitReasonWarmingUp).Inc()
		metrics.RGDGraphRevisionRegistryMissTotal.WithLabelValues(graphRevisionRegistryMissReasonLatestNotWarmed).Inc()
		mark.GraphRevisionsWarmingUp()
		return errGraphRevisionsNotResolved
	}

	latestRevision := latestRevisionView.Revision
	if latestRevision == nil {
		return nil
	}

	rgd.Status.LastIssuedRevision = max(rgd.Status.LastIssuedRevision, latestRevision.Spec.Revision)

	// Revision exists in the informer but not yet in the registry — the GR
	// controller hasn't processed it. Wait rather than re-issuing a duplicate.
	if latestRevisionView.RuntimeEntry == nil {
		metrics.RGDGraphRevisionWaitTotal.WithLabelValues(graphRevisionWaitReasonWarmingUp).Inc()
		metrics.RGDGraphRevisionRegistryMissTotal.WithLabelValues(graphRevisionRegistryMissReasonRuntimeEntryMiss).Inc()
		mark.GraphRevisionsWarmingUp()
		return errGraphRevisionsNotResolved
	}

	if latestRevisionView.RuntimeEntry.SpecHash != currentSpecHash {
		// Graph revisions are resolved (old revision Active) but spec changed.
		// Caller will validate and issue a new revision.
		mark.GraphRevisionsResolved(latestRevision.Spec.Revision)
		return nil
	}

	switch latestRevisionView.RuntimeEntry.State {
	case revisions.RevisionStateActive:
		mark.GraphRevisionsResolved(latestRevision.Spec.Revision)
		mark.ResourceGraphValid()
		return nil
	case revisions.RevisionStatePending:
		metrics.RGDGraphRevisionWaitTotal.WithLabelValues(graphRevisionWaitReasonCompiling).Inc()
		mark.GraphRevisionsAwaitingCompilation(latestRevision.Spec.Revision)
		return errGraphRevisionsNotResolved
	case revisions.RevisionStateFailed:
		failErr := fmt.Errorf("latest graph revision %d failed compilation", latestRevision.Spec.Revision)
		mark.GraphRevisionsUnresolved(failErr.Error())
		mark.ResourceGraphInvalid(failErr.Error())
		return failErr
	default:
		metrics.RGDGraphRevisionWaitTotal.WithLabelValues(graphRevisionWaitReasonSettling).Inc()
		mark.GraphRevisionsAwaitingSettlement(latestRevision.Spec.Revision)
		return errGraphRevisionsNotResolved
	}
}

// buildResourceGraphDefinition compiles the desired graph from the current RGD spec.
func (r *ResourceGraphDefinitionReconciler) buildResourceGraphDefinition(_ context.Context, rgd *v1alpha1.ResourceGraphDefinition) (*graph.Graph, []v1alpha1.ResourceInformation, error) {
	startTime := time.Now()
	defer func() {
		metrics.RGDGraphBuildDuration.WithLabelValues(rgd.Name).Observe(time.Since(startTime).Seconds())
		metrics.RGDGraphBuildTotal.WithLabelValues(rgd.Name).Inc()
	}()

	processedRGD, err := r.rgBuilder.NewResourceGraphDefinition(rgd, r.cfg.RGDConfig)
	if err != nil {
		metrics.RGDGraphBuildErrorsTotal.WithLabelValues(rgd.Name).Inc()
		return nil, nil, newGraphError(err)
	}

	return processedRGD, resourcesInfoFromGraph(processedRGD), nil
}

// buildResourceInfo creates a ResourceInformation struct from name and dependencies
func buildResourceInfo(name string, deps []string) v1alpha1.ResourceInformation {
	dependencies := make([]v1alpha1.Dependency, 0, len(deps))
	for _, dep := range deps {
		dependencies = append(dependencies, v1alpha1.Dependency{ID: dep})
	}
	return v1alpha1.ResourceInformation{
		ID:           name,
		Dependencies: dependencies,
	}
}

func resourcesInfoFromGraph(processedRGD *graph.Graph) []v1alpha1.ResourceInformation {
	resourcesInfo := make([]v1alpha1.ResourceInformation, 0, len(processedRGD.Nodes))
	for _, name := range processedRGD.TopologicalOrder {
		node := processedRGD.Nodes[name]
		deps := node.Meta.Dependencies
		if len(deps) > 0 {
			resourcesInfo = append(resourcesInfo, buildResourceInfo(name, deps))
		}
	}
	return resourcesInfo
}

// ensureResourceGraphDefinitionCRD ensures the CRD is present and up to date in the cluster.
func (r *ResourceGraphDefinitionReconciler) ensureResourceGraphDefinitionCRD(ctx context.Context, crd *v1.CustomResourceDefinition, opts kroclient.EnsureOptions) error {
	if err := r.crdManager.Ensure(ctx, *crd, opts); err != nil {
		return newCRDError(err)
	}
	return nil
}

// ensureResourceGraphDefinitionController starts the microcontroller for handling the resources.
// Child/external resource watches are discovered dynamically by the coordinator from
// Watch() calls made by instance reconcilers -- no GVR list needed here.
func (r *ResourceGraphDefinitionReconciler) ensureResourceGraphDefinitionController(
	ctx context.Context,
	rgd *v1alpha1.ResourceGraphDefinition,
	processedRGD *graph.Graph,
	instanceLabeler metadata.Labeler,
) error {
	gvr := processedRGD.Instance.Meta.GVR

	// Register reconciles every instance again, which a pass that only polls a
	// pending storage migration must not do.
	if polled, ok := r.migrationPolls.LoadAndDelete(rgd.UID); ok && polled == (servingState{processedRGD, rgd.Generation}) {
		if registered, ok := r.registeredGVR(rgd.UID); ok && registered == gvr {
			return nil
		}
	}

	controller := r.setupMicroController(rgd, processedRGD, instanceLabeler)

	ctrl.LoggerFrom(ctx).V(1).Info("reconciling resource graph definition micro controller")

	// A hub version move changes the GVR instances are served under. The old
	// GVR has to stop being watched, or kro keeps reconciling through a
	// version the RGD no longer declares.
	if previous, ok := r.registeredGVR(rgd.UID); ok && previous != gvr {
		if err := r.dynamicController.Deregister(ctx, previous); err != nil {
			return newMicroControllerError(fmt.Errorf("deregistering previous GVR %s: %w", previous, err))
		}
		if features.FeatureGate.Enabled(features.InstanceConditionMetrics) {
			metrics.DeleteGVRMetrics(previous)
		}
	}

	err := r.dynamicController.Register(ctx, gvr, controller.Reconcile)
	if err != nil {
		return newMicroControllerError(err)
	}
	r.registeredControllers.Store(rgd.UID, gvr)
	return nil
}

// servingState is what an instance controller is built from.
type servingState struct {
	graph      *graph.Graph
	generation int64
}

// registeredGVR returns the instance GVR currently registered for an RGD.
func (r *ResourceGraphDefinitionReconciler) registeredGVR(uid types.UID) (schema.GroupVersionResource, bool) {
	value, ok := r.registeredControllers.Load(uid)
	if !ok {
		return schema.GroupVersionResource{}, false
	}
	gvr, ok := value.(schema.GroupVersionResource)
	return gvr, ok
}

func (r *ResourceGraphDefinitionReconciler) ensureServingState(
	ctx context.Context,
	rgd *v1alpha1.ResourceGraphDefinition,
	processedRGD *graph.Graph,
	mark *ConditionsMarker,
) ([]string, []v1alpha1.ResourceInformation, error) {
	log := ctrl.LoggerFrom(ctx)

	resourcesInfo := resourcesInfoFromGraph(processedRGD)

	rgdLabeler := metadata.NewResourceGraphDefinitionLabeler(rgd)
	instanceLabeler, err := r.metadataLabeler.Merge(rgdLabeler)
	if err != nil {
		mark.FailedLabelerSetup(err.Error())
		return nil, nil, fmt.Errorf("failed to setup labeler: %w", err)
	}

	crd := processedRGD.CRD
	instanceLabeler.ApplyLabels(&crd.ObjectMeta)

	log.V(1).Info("ensuring resource graph definition CRD")
	ensureOptions := kroclient.EnsureOptions{
		AllowBreakingChanges: rgd.Annotations[v1alpha1.AllowBreakingChangesAnnotation] == "true",
		RejectDefaultChanges: rolloutStrategy(rgd) == v1alpha1.RolloutStrategyManual,
		MultiVersion:         features.FeatureGate.Enabled(features.MultiVersionSchema),
	}
	if features.FeatureGate.Enabled(features.GraphRevisionPinning) {
		ensureOptions.VersionsInUse = func() (sets.Set[string], error) {
			return r.versionsInUse(ctx, rgd, crd)
		}
	}
	if err := r.ensureResourceGraphDefinitionCRD(ctx, crd, ensureOptions); err != nil {
		mark.KindUnreadyWithReason(crdFailureReason(err), err.Error())
		r.keepServingLiveCRD(ctx, rgd, processedRGD, instanceLabeler, mark)
		return processedRGD.TopologicalOrder, resourcesInfo, err
	}
	if crd, err = r.crdManager.Get(ctx, crd.Name); err != nil {
		mark.KindUnready(err.Error())
	} else {
		mark.KindReady(crd.Status.AcceptedNames.Kind)
	}

	if err := r.ensureResourceGraphDefinitionController(ctx, rgd, processedRGD, instanceLabeler); err != nil {
		mark.ControllerFailedToStart(err.Error())
		return processedRGD.TopologicalOrder, resourcesInfo, err
	}
	mark.ControllerRunning()

	return processedRGD.TopologicalOrder, resourcesInfo, nil
}

// keepServingLiveCRD starts the instance controller although the CRD update was rejected:
// the live CRD is untouched, so an RGD served before a kro restart is served after it too.
func (r *ResourceGraphDefinitionReconciler) keepServingLiveCRD(
	ctx context.Context,
	rgd *v1alpha1.ResourceGraphDefinition,
	processedRGD *graph.Graph,
	instanceLabeler metadata.Labeler,
	mark *ConditionsMarker,
) {
	if _, registered := r.registeredGVR(rgd.UID); registered {
		return
	}
	if !r.liveCRDServes(ctx, processedRGD.CRD, processedRGD.Instance.Meta.GVR.Version) {
		return
	}
	if err := r.ensureResourceGraphDefinitionController(ctx, rgd, processedRGD, instanceLabeler); err != nil {
		mark.ControllerFailedToStart(err.Error())
		return
	}
	mark.ControllerRunning()
}

// liveCRDServes reports whether the CRD on the cluster was applied by this
// very RGD and serves the given version.
func (r *ResourceGraphDefinitionReconciler) liveCRDServes(
	ctx context.Context,
	desired *v1.CustomResourceDefinition,
	version string,
) bool {
	live, err := r.crdManager.Get(ctx, desired.Name)
	if err != nil {
		return false
	}
	owned, nameMatch, idMatch := metadata.CompareRGDOwnership(live.ObjectMeta, desired.ObjectMeta)
	if !owned || !nameMatch || !idMatch {
		return false
	}
	for _, served := range live.Spec.Versions {
		if served.Name == version {
			return served.Served
		}
	}
	return false
}

// Sentinel errors identifying which stage of reconciliation failed. Each
// wrapped error also satisfies errors.Is against its sentinel, and errors.As
// against its named *xError type below (kept for call-site type assertions).
var (
	ErrGraph           = errors.New("graph error")
	ErrCRD             = errors.New("crd error")
	ErrMicroController = errors.New("microcontroller error")
)

// wrappedErr is the shared representation behind graphError, crdError, and
// microControllerError: it preserves the original error's Error() text
// (callers/tests compare against the inner message, not a prefixed one)
// while also unwrapping to both the sentinel (for errors.Is) and the
// original cause.
type wrappedErr struct {
	sentinel error
	err      error
}

func (e *wrappedErr) Error() string { return e.err.Error() }

// Unwrap returns both the sentinel and the original error so errors.Is
// matches either ErrGraph/ErrCRD/ErrMicroController or the wrapped cause.
func (e *wrappedErr) Unwrap() []error { return []error{e.sentinel, e.err} }

type (
	graphError           struct{ *wrappedErr }
	crdError             struct{ *wrappedErr }
	microControllerError struct{ *wrappedErr }
)

// Error constructors
func newGraphError(err error) error {
	return &graphError{&wrappedErr{sentinel: ErrGraph, err: err}}
}
func newCRDError(err error) error {
	return &crdError{&wrappedErr{sentinel: ErrCRD, err: err}}
}
func newMicroControllerError(err error) error {
	return &microControllerError{&wrappedErr{sentinel: ErrMicroController, err: err}}
}

// listGraphRevisions returns the graph revisions for an RGD, split into live
// and terminating sets, and identifies orphans that need adoption.
//
// GraphRevisions are grouped by RGD name (not UID) so a recreated RGD with the
// same name can adopt the existing revisions. The list uses the direct API
// reader with a CRD selectable field on spec.snapshot.name rather than a
// cache-only field index. The caller uses the terminating flag to defer
// decisions while GC is in flight.
//
// A live revision is considered orphaned when it lacks a controller ownerReference
// pointing to the current RGD UID. This happens after an orphan-policy delete or
// when a GR is created externally with a matching spec.snapshot.name.
func (r *ResourceGraphDefinitionReconciler) listGraphRevisions(ctx context.Context, rgd *v1alpha1.ResourceGraphDefinition) (live []internalv1alpha1.GraphRevision, hasTerminating bool, orphans []int, err error) {
	revisionList := &internalv1alpha1.GraphRevisionList{}
	if err := r.apiReader.List(ctx, revisionList, client.MatchingFields{
		"spec.snapshot.name": rgd.Name,
	}); err != nil {
		return nil, false, nil, err
	}

	// Separate live revisions from terminating ones. Terminating revisions
	// are being deleted and should not influence resolution or issuance.
	live = make([]internalv1alpha1.GraphRevision, 0, len(revisionList.Items))
	for i := range revisionList.Items {
		if !revisionList.Items[i].GetDeletionTimestamp().IsZero() {
			hasTerminating = true
			continue
		}
		live = append(live, revisionList.Items[i])
	}

	// Identify live revisions missing an ownerReference to the current RGD.
	// These need adoption to restore cascade-delete and .Owns() watch coverage.
	for i := range live {
		if !isOwnedBy(&live[i], rgd.UID) {
			orphans = append(orphans, i)
		}
	}

	return live, hasTerminating, orphans, nil
}

// isOwnedBy returns true if the GR has a controller ownerReference matching the
// given RGD UID.
func isOwnedBy(gr *internalv1alpha1.GraphRevision, uid types.UID) bool {
	for _, ref := range gr.OwnerReferences {
		if ref.UID == uid && ref.Kind == metadata.KRORGOwnerReferenceKind && ref.Controller != nil && *ref.Controller {
			return true
		}
	}
	return false
}

// adoptGraphRevisions ensures every orphaned GraphRevision is owned by the
// current RGD. If a GR already has a stale RGD ownerRef (e.g. from a
// delete-recreate cycle), it is replaced. If none exists, one is added.
func (r *ResourceGraphDefinitionReconciler) adoptGraphRevisions(
	ctx context.Context,
	rgd *v1alpha1.ResourceGraphDefinition,
	live []internalv1alpha1.GraphRevision,
	orphanIndices []int,
) error {
	log := ctrl.LoggerFrom(ctx)
	desired := metadata.NewResourceGraphDefinitionOwnerReference(rgd.Name, rgd.UID)
	for _, idx := range orphanIndices {
		gr := &live[idx]
		gr.OwnerReferences = setRGDOwnerReference(gr.OwnerReferences, desired)
		if err := r.Update(ctx, gr); err != nil {
			return fmt.Errorf("adopting graph revision %q: %w", gr.Name, err)
		}
		log.V(1).Info("adopted graph revision", "graphRevision", gr.Name, "revision", gr.Spec.Revision)
	}
	return nil
}

// setRGDOwnerReference replaces the existing RGD ownerReference in place,
// or appends one if none exists.
func setRGDOwnerReference(refs []metav1.OwnerReference, desired metav1.OwnerReference) []metav1.OwnerReference {
	for i, ref := range refs {
		if ref.Kind == metadata.KRORGOwnerReferenceKind && ref.APIVersion == metadata.KRORGOwnerReferenceAPIVersion {
			refs[i] = desired
			return refs
		}
	}
	return append(refs, desired)
}

type latestGraphRevisionView struct {
	RevisionNumber int64
	Revision       *internalv1alpha1.GraphRevision
	RuntimeEntry   *revisions.Entry
}

// getLatestGraphRevisionView returns the latest revision view and whether the
// latest revision is present in the in-memory registry.
//
// Only the latest revision needs to be warmed because the reconcile loop only
// ever serves the latest compiled graph. Older revisions may still be compiling
// in the GR controller — that's fine, they don't block serving or issuance.
func (r *ResourceGraphDefinitionReconciler) getLatestGraphRevisionView(
	rgdName string,
	graphRevisions []internalv1alpha1.GraphRevision,
) (latestGraphRevisionView, bool) {
	if len(graphRevisions) == 0 {
		return latestGraphRevisionView{}, true
	}

	latestIdx := 0
	for i := range graphRevisions {
		if graphRevisions[i].Spec.Revision > graphRevisions[latestIdx].Spec.Revision {
			latestIdx = i
		}
	}

	latestRevision := graphRevisions[latestIdx].Spec.Revision
	entry, ok := r.revisionsRegistry.Get(rgdName, latestRevision)
	if !ok {
		return latestGraphRevisionView{}, false
	}

	return latestGraphRevisionView{
		RevisionNumber: latestRevision,
		Revision:       &graphRevisions[latestIdx],
		RuntimeEntry:   &entry,
	}, true
}

// createGraphRevision creates a new GraphRevision object.
//
// GraphRevisions are immutable snapshots of the RGD spec. The revision number
// is monotonically increasing per RGD name, and the spec hash is stored
// for duplicate-detection on subsequent reconciles.
//
// Runtime revision state is owned by the GraphRevision controller. The RGD
// controller only creates the API object and waits for the GR controller to
// warm the shared in-memory registry from there.
func (r *ResourceGraphDefinitionReconciler) createGraphRevision(
	ctx context.Context,
	rgd *v1alpha1.ResourceGraphDefinition,
	revision int64,
	specHash string,
) (*internalv1alpha1.GraphRevision, error) {
	// GraphRevisions are tracked by RGD name, so the UID label is not needed.
	// The spec hash label is kept for user-facing queries (kubectl).
	rgdNameLabeler := metadata.GenericLabeler{
		metadata.ResourceGraphDefinitionNameLabel: rgd.Name,
	}
	graphRevisionLabeler, err := r.metadataLabeler.Merge(rgdNameLabeler)
	if err != nil {
		return nil, fmt.Errorf("failed to setup graph revision labels: %w", err)
	}
	graphRevisionLabeler, err = graphRevisionLabeler.Merge(metadata.NewGraphRevisionHashLabeler(specHash))
	if err != nil {
		return nil, fmt.Errorf("failed to setup graph revision hash label: %w", err)
	}

	// Rollout is policy, not graph content: a revision snapshot never carries
	// it, so a strategy toggle cannot change a snapshot's meaning.
	snapshotSpec := rgd.Spec.DeepCopy()
	snapshotSpec.Rollout = nil

	graphRevision := &internalv1alpha1.GraphRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name: graphRevisionName(rgd.Name, revision),
			OwnerReferences: []metav1.OwnerReference{
				metadata.NewResourceGraphDefinitionOwnerReference(rgd.Name, rgd.UID),
			},
		},
		Spec: internalv1alpha1.GraphRevisionSpec{
			Revision: revision,
			Snapshot: internalv1alpha1.ResourceGraphDefinitionSnapshot{
				Name:       rgd.Name,
				Generation: rgd.Generation,
				Spec:       *snapshotSpec,
			},
		},
	}
	graphRevisionLabeler.ApplyLabels(&graphRevision.ObjectMeta)

	if err := r.Create(ctx, graphRevision); err != nil {
		return nil, fmt.Errorf("creating graph revision %q: %w", graphRevision.Name, err)
	}
	return graphRevision, nil
}

// rolloutStrategy returns the effective rollout strategy for an RGD. Without
// the GraphRevisionPinning feature gate every instance follows the latest
// revision, regardless of what the spec declares.
func rolloutStrategy(rgd *v1alpha1.ResourceGraphDefinition) v1alpha1.RolloutStrategy {
	if !features.FeatureGate.Enabled(features.GraphRevisionPinning) {
		return v1alpha1.RolloutStrategyLatest
	}
	if rgd.Spec.Rollout != nil && rgd.Spec.Rollout.Strategy == v1alpha1.RolloutStrategyManual {
		return v1alpha1.RolloutStrategyManual
	}
	return v1alpha1.RolloutStrategyLatest
}

// graphRevisionName generates a deterministic name for a GraphRevision object.
//
// Naming follows the Knative ChildName pattern (used by Knative, Tekton, and
// cert-manager): clean names for the common case, hash-based overflow for long
// names. This was chosen over alternatives after surveying the ecosystem:
//
//	| Project              | Format                    | Conditional | Content-addressable |
//	|----------------------|---------------------------|-------------|---------------------|
//	| K8s Deployment→RS    | {name}-{hash}             | Yes         | Yes                 |
//	| K8s ControllerRevision | {name}-{hash}           | No          | Yes                 |
//	| Knative Revision     | {name}-{gen:05d}          | Yes         | No (sequential)     |
//	| Crossplane           | {name}-{sha256[:7]}       | No          | Yes                 |
//	| Helm                 | ...{name}.v{n}            | No          | No (sequential)     |
//	| kro GraphRevision    | {name}-r{rev:05d}         | Yes         | No (sequential)     |
//
// kro's GraphRevisions are sequential immutable snapshots (like Knative), not
// content-addressable (like Deployments/Crossplane). Content-addressable naming
// is wrong here because reverts create new GRs — two GRs with identical specs
// but different revision numbers are distinct history points.
//
// The zero-padded revision number gives free lexicographic sorting in kubectl
// (up to 99,999 revisions per RGD).
//
// Common case (name + suffix ≤ 253):
//
//	my-webapp-r00001
//
// Overflow case (name would exceed 253):
//
//	{truncated-name}-r00001-{fnv32a(rgdName)}
//
// The hash suffix is only appended when truncation occurs, and is computed from
// the full untruncated RGD name. This ensures two different RGD names that
// truncate to the same prefix still produce unique revision names.
func graphRevisionName(rgdName string, revision int64) string {
	suffix := fmt.Sprintf("-r%05d", revision)

	// Common case: name fits without truncation — no hash needed.
	if len(rgdName)+len(suffix) <= 253 {
		return rgdName + suffix
	}

	// Overflow: truncate name and append hash for collision resistance.
	hash := graphRevisionNameHash(rgdName)
	suffix = fmt.Sprintf("-r%05d-%s", revision, hash)
	rgdName = rgdName[:253-len(suffix)]

	// Trim trailing dots/hyphens so the joined name stays DNS-1123 valid.
	// RGD names can contain dots (DNS-1123 subdomains allow them), so
	// truncation can land on a dot, producing "name.-r00001-hash" which is
	// invalid.
	rgdName = strings.TrimRight(rgdName, ".-")

	// Guard against degenerate names that are entirely dots/hyphens after
	// truncation (e.g. "a.---..." repeated 240 times).
	if len(rgdName) == 0 {
		rgdName = "gr"
	}

	return rgdName + suffix
}

// graphRevisionNameHash computes an FNV-32a hash of the RGD name for use as a
// collision guard in GraphRevision names during truncation overflow.
//
// This hash is only appended when the RGD name exceeds the Kubernetes 253-char
// limit. It is based on the full, untruncated RGD name so that different RGD
// names that truncate to the same prefix still produce unique revision names.
func graphRevisionNameHash(rgdName string) string {
	h := fnv.New32a()
	h.Write([]byte(rgdName))
	return hex.EncodeToString(h.Sum(nil))
}

// garbageCollectGraphRevisions deletes old GraphRevision objects exceeding the
// configured retention limit.
//
// Bounded retention GC keeps only the N most recent revisions per RGD,
// pruning both API objects and in-memory cache entries. With
// GraphRevisionPinning enabled, any revision an instance still references is
// retained regardless of the limit; when the referenced set cannot be
// determined (no registered controller, cache not synced) this round is
// skipped entirely rather than deleting a revision an instance may be pinned
// to.
//
// TODO(amine): enforce a minimum retention of 2 (n-1) so there is always a
// rollback target if the latest revision fails.
func (r *ResourceGraphDefinitionReconciler) garbageCollectGraphRevisions(ctx context.Context, rgd *v1alpha1.ResourceGraphDefinition) error {
	if r.cfg.MaxGraphRevisions <= 0 {
		return nil
	}

	var referenced sets.Set[int64]
	if features.FeatureGate.Enabled(features.GraphRevisionPinning) {
		gvr, ok := r.registeredGVR(rgd.UID)
		if !ok {
			return nil
		}
		refs, ok := r.dynamicController.ReferencedGraphRevisions(gvr)
		if !ok {
			return nil
		}
		referenced = refs
	}

	graphRevisions, _, _, err := r.listGraphRevisions(ctx, rgd)
	if err != nil {
		metrics.RGDGraphRevisionGCErrorsTotal.WithLabelValues().Inc()
		return fmt.Errorf("listing graph revisions for gc: %w", err)
	}
	if len(graphRevisions) <= r.cfg.MaxGraphRevisions {
		return nil
	}

	minRevisionToKeep, ok := graphRevisionRetentionFloor(graphRevisions, r.cfg.MaxGraphRevisions)
	if !ok {
		return nil
	}
	for i := range graphRevisions {
		revision := graphRevisions[i]
		if revision.Spec.Revision >= minRevisionToKeep {
			continue
		}
		if referenced.Has(revision.Spec.Revision) {
			continue
		}
		if err := r.Delete(ctx, &revision); err != nil {
			ignoreNotFound := client.IgnoreNotFound(err)
			if ignoreNotFound != nil {
				metrics.RGDGraphRevisionGCErrorsTotal.WithLabelValues().Inc()
				return fmt.Errorf("deleting graph revision %q: %w", revision.Name, err)
			}
			continue
		}
		metrics.RGDGraphRevisionGCDeletedTotal.WithLabelValues().Inc()
	}

	// Registry eviction is handled by the GR controller's finalizer as each
	// revision is deleted. No need to eagerly evict here.
	return nil
}

func graphRevisionRetentionFloor(revisions []internalv1alpha1.GraphRevision, maxGraphRevisions int) (int64, bool) {
	if maxGraphRevisions <= 0 || len(revisions) == 0 || len(revisions) < maxGraphRevisions {
		return 0, false
	}

	revisionNumbers := make([]int64, len(revisions))
	for i := range revisions {
		revisionNumbers[i] = revisions[i].Spec.Revision
	}
	slices.Sort(revisionNumbers)
	return revisionNumbers[len(revisionNumbers)-maxGraphRevisions], true
}
