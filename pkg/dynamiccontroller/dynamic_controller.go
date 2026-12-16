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

// Package dynamiccontroller provides a flexible and efficient solution for
// managing multiple GroupVersionResources (GVRs) in a Kubernetes environment.
// It implements a single controller capable of dynamically handling various
// resource types concurrently, adapting to runtime changes without system restarts.
//
// Key features and design considerations:
//
//  1. Multi GVR management: It handles multiple resource types concurrently,
//     creating and managing separate workflows for each.
//
//  2. Dynamic informer management: Creates and deletes informers on the fly
//     for new resource types, allowing real time adaptation to changes in the
//     cluster.
//
//  3. Minimal disruption: Operations on one resource type do not affect
//     the performance or functionality of others.
//
//  4. Minimalism: Unlike controller-runtime, this implementation
//     is tailored specifically for kro's needs, avoiding unnecessary
//     dependencies and overhead.
//
//  5. Future Extensibility: It allows for future enhancements such as
//     sharding and CEL cost aware leader election, which are not readily
//     achievable with k8s.io/controller-runtime.
//
// Why not use k8s.io/controller-runtime:
//
//  1. Static nature: controller-runtime is optimized for statically defined
//     controllers, however kro requires runtime creation and management
//     of controllers for various GVRs.
//
//  2. Overhead reduction: by not including unused features like leader election
//     and certain metrics, this implementation remains minimalistic and efficient.
//
//  3. Customization: this design allows for deep customization and
//     optimization specific to kro's unique requirements for managing
//     multiple GVRs dynamically.
//
// This implementation aims to provide a reusable, efficient, and flexible
// solution for dynamic multi-GVR controller management in Kubernetes environments.
//
// NOTE(a-hilaly): Potentially we might open source this package for broader use cases.
package dynamiccontroller

import (
	"context"
	"fmt"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-logr/logr"
	"golang.org/x/time/rate"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	k8smetadata "k8s.io/client-go/metadata"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/kubernetes-sigs/kro/api/v1alpha1"
	"github.com/kubernetes-sigs/kro/pkg/features"
	"github.com/kubernetes-sigs/kro/pkg/metrics"
	"github.com/kubernetes-sigs/kro/pkg/requeue"
	kwatch "github.com/kubernetes-sigs/kro/pkg/watch"
)

// Config holds the configuration for DynamicController
type Config struct {
	// Workers specifies the number of workers processing items from the queue
	Workers int
	// ResyncPeriod defines the interval at which the controller will re list
	// the resources, even if there haven't been any changes.
	ResyncPeriod time.Duration
	// QueueMaxRetries is the maximum number of retries for an item in the queue
	// will be retried before being dropped.
	//
	// NOTE(a-hilaly): I'm not very sure how useful is this, i'm trying to avoid
	// situations where reconcile errors exhaust the queue.
	QueueMaxRetries int
	// MinRetryDelay is the minimum delay before retrying an item in the queue
	MinRetryDelay time.Duration
	// MaxRetryDelay is the maximum delay before retrying an item in the queue
	MaxRetryDelay time.Duration
	// RateLimit is the maximum number of events processed per second
	RateLimit int
	// BurstLimit is the maximum number of events in a burst
	BurstLimit int
	// QueueShutdownTimeout is the maximum time to wait for the queue to drain before shutting down.
	QueueShutdownTimeout time.Duration
	// WatchSyncTimeout caps how long a reconcile waits for a newly started
	// informer's initial list to populate its cache before giving up on the
	// watch for that reconcile. Zero uses the watch manager's default (30s).
	WatchSyncTimeout time.Duration
}

// Handler is used to actually perform the reconciliation logic for an instance GVR and will operate
// on a single instance of the resource received from the queue
type Handler func(ctx context.Context, req ctrl.Request) error

// ObjectIdentifiers holds the key and GVR of the object to reconcile.
type ObjectIdentifiers struct {
	types.NamespacedName
	GVR schema.GroupVersionResource
}

// DynamicController (DC) is a single controller capable of managing multiple different
// kubernetes resources (GVRs) in parallel. It can safely start watching new
// resources and stop watching others at runtime - hence the term "dynamic". This
// flexibility allows us to accept and manage various resources in a Kubernetes
// cluster without requiring restarts or pod redeployments.
//
// It is mainly inspired by native Kubernetes controllers but designed for more
// flexible and lightweight operation. DC serves as the core component of kro's
// dynamic resource management system. Its primary purpose is to create and manage
// "micro" controllers for custom resources defined by users at runtime (via the
// ResourceGraphDefinition CRs).
//
// The DynamicController uses a layered architecture:
//
//  1. WatchManager: manages informer lifecycle per GVR (owner-set based).
//
//  2. WatchCoordinator: aggregates watch requests from all instance reconcilers,
//     maintains reverse indexes for event routing, and manages shared watches
//     on the WatchManager.
//
//  3. DynamicController: orchestrates parent watches (one per RGD), the work queue,
//     and handler dispatch. Child/external resource watches are handled by the
//     coordinator based on requests from instance reconcilers.
type DynamicController struct {
	// Parent run context, inherited by all informer stop contexts.
	// It is set by Start and meant to be used to register the controller context with a global handler
	// such as the controller-runtime manager. Thread-safe.
	ctx atomic.Pointer[context.Context]

	config Config
	log    logr.Logger

	// Shared watch lifecycle management for child/external resources.
	watches *kwatch.Manager

	// Parent (instance) watch lifecycle management. Equal to watches unless
	// GraphRevisionPinning is enabled, in which case parents get their own
	// manager backed by revision-aware informers (see newInstanceInformer).
	parents *kwatch.Manager

	// Instance-level watch coordination.
	coordinator *WatchCoordinator

	// Parent watch tracking: maps parent GVR to its event handler registration.
	parentWatches sync.Map // map[schema.GroupVersionResource]cache.ResourceEventHandlerRegistration

	// Handler dispatch.
	handlers sync.Map // map[schema.GroupVersionResource]Handler (thread-safe on its own)
	queue    workqueue.TypedRateLimitingInterface[ObjectIdentifiers]
	mapper   meta.RESTMapper
}

// NewDynamicController creates a new DynamicController.
func NewDynamicController(
	log logr.Logger,
	config Config,
	kubeClient k8smetadata.Interface,
	dynamicClient dynamic.Interface,
	mapper meta.RESTMapper,
) *DynamicController {
	logger := log.WithName("dynamic-controller")

	dc := &DynamicController{
		config: config,
		log:    logger,
		mapper: mapper,
		queue: workqueue.NewTypedRateLimitingQueueWithConfig(workqueue.NewTypedMaxOfRateLimiter(
			workqueue.NewTypedItemExponentialFailureRateLimiter[ObjectIdentifiers](config.MinRetryDelay, config.MaxRetryDelay),
			&workqueue.TypedBucketRateLimiter[ObjectIdentifiers]{Limiter: rate.NewLimiter(rate.Limit(config.RateLimit), config.BurstLimit)},
		), workqueue.TypedRateLimitingQueueConfig[ObjectIdentifiers]{Name: "dynamic-controller-queue"}),
	}

	// WatchManager routes all informer events through the coordinator.
	gauge := &watchGauge{}
	dc.watches = newWatchManager(kubeClient, config.ResyncPeriod, dc.routeChildEvent, logger,
		dynMetricsRecorder{gauge: gauge, slot: childWatches})
	if config.WatchSyncTimeout > 0 {
		dc.watches.SyncTimeout = config.WatchSyncTimeout
	}

	// Revision pinning needs status fields that metadata informers do not
	// carry, so parents move to a second manager with trimmed full-object
	// informers. Its events are dispatched by the parent event handler
	// registered in Register, never through the coordinator.
	dc.parents = dc.watches
	if features.FeatureGate.Enabled(features.GraphRevisionPinning) && dynamicClient != nil {
		parents := newWatchManager(kubeClient, config.ResyncPeriod, func(kwatch.Event) {}, logger,
			dynMetricsRecorder{gauge: gauge, slot: parentWatches})
		parents.SetInformerFactory(func(gvr schema.GroupVersionResource) cache.SharedIndexInformer {
			return newInstanceInformer(dynamicClient, gvr, config.ResyncPeriod)
		})
		if config.WatchSyncTimeout > 0 {
			parents.SyncTimeout = config.WatchSyncTimeout
		}
		dc.parents = parents
	}

	// Initialize coordinator eagerly so it's never nil.
	dc.coordinator = NewWatchCoordinator(dc.watches, dc.enqueueInstance, logger)

	return dc
}

// Start starts workers and blocks until ctx.Done().
func (dc *DynamicController) Start(ctx context.Context) error {
	if !dc.ctx.CompareAndSwap(nil, &ctx) {
		return fmt.Errorf("already running")
	}

	defer utilruntime.HandleCrash()

	dc.log.Info("Starting dynamic controller")
	defer dc.log.Info("Shutting down dynamic controller")

	// Workers.
	for i := 0; i < dc.config.Workers; i++ {
		go wait.UntilWithContext(ctx, dc.worker, time.Second)
	}

	<-ctx.Done()
	return dc.gracefulShutdown()
}

// Coordinator returns the WatchCoordinator for use by instance controllers.
func (dc *DynamicController) Coordinator() *WatchCoordinator {
	return dc.coordinator
}

// routeChildEvent is the EventHandler callback given to WatchManager.
// It delegates to the coordinator for child/external resource event routing.
func (dc *DynamicController) routeChildEvent(event kwatch.Event) {
	dc.coordinator.RouteEvent(event)
}

// newWatchManager creates a kwatch.Manager wired to the dynamic controller's
// Prometheus metrics. The onEvent callback is invoked for every informer event
// across all GVRs.
func newWatchManager(
	client k8smetadata.Interface,
	resync time.Duration,
	onEvent kwatch.EventHandler,
	log logr.Logger,
	recorder dynMetricsRecorder,
) *kwatch.Manager {
	wm := kwatch.NewManager(client, resync, onEvent, log)
	wm.Metrics = recorder
	return wm
}

const (
	childWatches = iota
	parentWatches
)

// watchGauge adds up the informers of the child and the parent manager for the
// one active-watch gauge; each manager only reports its own count.
type watchGauge struct {
	mu     sync.Mutex
	counts [2]int
}

func (g *watchGauge) set(slot, active int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.counts[slot] = active
	metrics.DynWatchCount.Set(float64(g.counts[childWatches] + g.counts[parentWatches]))
}

// dynMetricsRecorder forwards WatchManager observability signals to the
// dynamic controller's Prometheus vectors in pkg/metrics.
type dynMetricsRecorder struct {
	gauge *watchGauge
	slot  int
}

func (r dynMetricsRecorder) SetActiveWatches(active int) {
	r.gauge.set(r.slot, active)
}

func (dynMetricsRecorder) ObserveInformerSync(gvr schema.GroupVersionResource, seconds float64) {
	metrics.DynInformerSyncDuration.WithLabelValues(gvr.String()).Observe(seconds)
}

func (dc *DynamicController) worker(ctx context.Context) {
	for dc.processNextWorkItem(ctx) {
	}
}

func (dc *DynamicController) processNextWorkItem(ctx context.Context) bool {
	item, shutdown := dc.queue.Get()
	if shutdown {
		return false
	}
	defer dc.queue.Done(item)

	// metric: queueLength
	metrics.DynQueueLength.Set(float64(dc.queue.Len()))

	handler, ok := dc.handlers.Load(item.GVR)
	if !ok {
		// this can happen if the handler was removed and we still have items in flight in the queue.
		dc.log.V(1).Info("handler for gvr no longer exists, dropping item", "item", item)
		dc.queue.Forget(item)
		return true
	}

	err := dc.syncFunc(ctx, item, handler.(Handler))
	if err == nil {
		dc.queue.Forget(item)
		return true
	}

	gvrKey := keyFromGVR(item.GVR)

	switch typedErr := err.(type) {
	case *requeue.NoRequeue:
		dc.log.Error(typedErr, "Error syncing item, not requeuing", "item", item)
		metrics.DynRequeueTotal.WithLabelValues(gvrKey, "no_requeue").Inc()
		dc.queue.Forget(item)
	case *requeue.RequeueNeeded:
		dc.log.V(1).Info("Requeue needed", "item", item, "error", typedErr)
		metrics.DynRequeueTotal.WithLabelValues(gvrKey, "requeue").Inc()
		dc.queue.Add(item)
	case *requeue.RequeueNeededAfter:
		dc.log.V(1).Info("Requeue needed after delay", "item", item, "error", typedErr, "delay", typedErr.Duration())
		metrics.DynRequeueTotal.WithLabelValues(gvrKey, "requeue_after").Inc()
		dc.queue.AddAfter(item, typedErr.Duration())
	default:
		// we only check here for this not found error here because we want explicit requeue signals to have priority
		if apierrors.IsNotFound(err) {
			dc.log.V(1).Info("item no longer exists, dropping from queue", "item", item)
			dc.queue.Forget(item)
			return true
		}
		metrics.DynRequeueTotal.WithLabelValues(gvrKey, "rate_limited").Inc()
		if dc.queue.NumRequeues(item) < dc.config.QueueMaxRetries {
			dc.log.Error(err, "Error syncing item, requeuing with rate limit", "item", item)
			dc.queue.AddRateLimited(item)
		} else {
			dc.log.Error(err, "Dropping item from queue after max retries", "item", item)
			dc.queue.Forget(item)
		}
	}

	return true
}

func (dc *DynamicController) syncFunc(ctx context.Context, oi ObjectIdentifiers, handler Handler) (err error) {
	gvrKey := keyFromGVR(oi.GVR)
	dc.log.V(1).Info("Syncing object", "gvr", gvrKey, "key", oi.NamespacedName)

	startTime := time.Now()
	defer func() {
		duration := time.Since(startTime)
		metrics.DynReconcileDuration.WithLabelValues(gvrKey).Observe(duration.Seconds())
		metrics.DynReconcileTotal.WithLabelValues(gvrKey).Inc()
		dc.log.V(1).Info("Finished syncing object",
			"gvr", gvrKey, "key", oi.NamespacedName, "duration", duration)
	}()

	// Recover handler panics so one bad instance can't crash the worker; convert
	// to an error for the normal requeue path. Also count as a handler error.
	defer func() {
		if r := recover(); r != nil {
			metrics.DynReconcilePanicsTotal.WithLabelValues(gvrKey).Inc()
			metrics.DynHandlerErrorsTotal.WithLabelValues(gvrKey).Inc()
			err = fmt.Errorf("recovered from panic in reconcile: %v", r)
			dc.log.Error(err, "Recovered from panic in instance reconcile",
				"gvr", gvrKey, "key", oi.NamespacedName)
			// Stack at V(1) to avoid log spam when a panic repeats every requeue.
			dc.log.V(1).Info("Panic stack trace",
				"gvr", gvrKey, "key", oi.NamespacedName, "stack", string(debug.Stack()))
		}
	}()

	err = handler(ctx, ctrl.Request{NamespacedName: oi.NamespacedName})
	// Do not count expected outcomes as handler errors: instance deleted (NotFound)
	// and requeue signals (RequeueNeeded/RequeueNeededAfter) are normal control flow.
	if err != nil && !apierrors.IsNotFound(err) && !requeue.IsRequeueError(err) {
		metrics.DynHandlerErrorsTotal.WithLabelValues(gvrKey).Inc()
	}
	return err
}

// enqueueParent enqueues an instance directly from a parent watch event.
func (dc *DynamicController) enqueueParent(parentGVR schema.GroupVersionResource, event kwatch.Event) {
	oi := ObjectIdentifiers{
		NamespacedName: types.NamespacedName{
			Namespace: event.Namespace,
			Name:      event.Name,
		},
		GVR: parentGVR,
	}
	dc.log.V(1).Info("Enqueueing object", "objectIdentifiers", oi, "eventType", event.Type)
	metrics.DynInformerEventsTotal.WithLabelValues(parentGVR.String(), string(event.Type)).Inc()
	dc.queue.Add(oi)
}

// enqueueInstance is the EnqueueFunc used by the coordinator to route
// child/external resource events to the owning instance.
func (dc *DynamicController) enqueueInstance(parentGVR schema.GroupVersionResource, instance types.NamespacedName) {
	oi := ObjectIdentifiers{
		NamespacedName: instance,
		GVR:            parentGVR,
	}
	dc.log.V(2).Info("Coordinator routed event to instance", "objectIdentifiers", oi)
	dc.queue.Add(oi)
}

// Register registers a parent GVR with a handler. The coordinator discovers
// child/external GVRs dynamically from Watch() calls made by instance reconcilers.
func (dc *DynamicController) Register(
	_ context.Context,
	parent schema.GroupVersionResource,
	instanceHandler Handler,
) error {
	ctx := dc.ctx.Load()
	if ctx == nil {
		return fmt.Errorf("dynamic controller not started")
	}

	// Store handler.
	dc.handlers.Store(parent, instanceHandler)

	// Re-registration: just enqueue existing instances.
	if _, exists := dc.parentWatches.Load(parent); exists {
		dc.enqueueExistingInstances(parent)
		return nil
	}

	// The parent watch must be established before we read its store to
	// enqueue existing instances. WaitForSync returns early on a blocking
	// error (Forbidden, Unauthorized) and otherwise waits up to the sync
	// timeout.
	dc.parents.EnsureWatch(parent, "parent")
	if err := dc.parents.WaitForSync(*ctx, parent); err != nil {
		dc.parents.ReleaseWatch(parent, "parent")
		dc.handlers.Delete(parent)
		return fmt.Errorf("add parent handler %s: %w", parent, err)
	}

	// Deferred cleanup on any error below.
	cleanupWatch := true
	defer func() {
		if cleanupWatch {
			dc.parents.ReleaseWatch(parent, "parent")
			dc.handlers.Delete(parent)
		}
	}()

	// Register event handler directly on the parent informer.
	inf := dc.parents.GetInformer(parent)
	if inf == nil {
		return fmt.Errorf("add parent handler %s: informer not found after EnsureWatch", parent)
	}
	reg, err := inf.AddEventHandler(dc.parentEventHandlerFor(parent))
	if err != nil {
		return fmt.Errorf("add parent handler %s: %w", parent, err)
	}

	// Success — cancel deferred cleanup.
	cleanupWatch = false
	dc.parentWatches.Store(parent, reg)

	metrics.DynGVRCount.Inc()
	metrics.DynHandlerAttachTotal.WithLabelValues("parent").Inc()
	metrics.DynHandlerCount.WithLabelValues("parent").Inc()
	dc.log.V(1).Info("Attached parent watch", "gvr", parent)

	// Enqueue existing instances from parent cache.
	dc.enqueueExistingInstances(parent)

	dc.log.V(1).Info("Successfully registered GVR", "gvr", keyFromGVR(parent))
	return nil
}

// parentEventHandlerFor generates a cache handler function set
// for enqueuing a new event for a given parent gvr
func (dc *DynamicController) parentEventHandlerFor(parent schema.GroupVersionResource) cache.ResourceEventHandler {
	return cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj any) {
			dc.enqueueFromInformer(parent, nil, obj, kwatch.EventAdd)
		},
		UpdateFunc: func(oldObj, newObj any) {
			dc.enqueueFromInformer(parent, oldObj, newObj, kwatch.EventUpdate)
		},
		DeleteFunc: func(obj any) {
			dc.enqueueFromInformer(parent, nil, obj, kwatch.EventDelete)
		},
	}
}

// enqueueExistingInstances enqueues all objects currently in the parent
// informer's cache store for re-reconciliation.
func (dc *DynamicController) enqueueExistingInstances(parent schema.GroupVersionResource) {
	if inf := dc.parents.GetInformer(parent); inf != nil && !inf.IsStopped() {
		for _, obj := range inf.GetStore().List() {
			dc.enqueueFromInformer(parent, nil, obj, kwatch.EventUpdate)
		}
	}
}

// enqueueFromInformer converts a raw informer callback into an enqueue call.
// For Update events it compares generations and skips if unchanged (unless
// the reconcile-disabled label was just removed).
func (dc *DynamicController) enqueueFromInformer(parentGVR schema.GroupVersionResource, oldObject, newObject any, eventType kwatch.EventType) {
	newMeta, err := meta.Accessor(newObject)
	if err != nil {
		dc.log.Error(err, "Failed to get meta for parent object")
		return
	}

	// Generation-based skip only applies to updates where we have both old and new objects.
	if eventType == kwatch.EventUpdate && oldObject != nil {
		oldMeta, err := meta.Accessor(oldObject)
		if err != nil {
			dc.log.Error(err, "Failed to get meta for old parent object")
			return
		}
		if newMeta.GetGeneration() == oldMeta.GetGeneration() {
			// Normally skip metadata-only updates, but a change to the
			// reconcile-suspended annotation does not bump generation yet must
			// still trigger a reconcile: resuming (suspended->enabled) so the
			// instance re-converges, and suspending (enabled->suspended) so the
			// ReconciliationSuspended status is written promptly (the graph
			// engine does not periodically requeue).
			//
			// The graph-revision pin is the same kind of change: it moves the
			// instance to another revision without touching the spec.
			pinChanged := features.FeatureGate.Enabled(features.GraphRevisionPinning) &&
				graphRevisionPinChangedInUpdate(oldMeta, newMeta)
			if !reconcileSuspensionChangedInUpdate(oldMeta, newMeta) && !pinChanged {
				dc.log.V(2).Info("Skipping update due to unchanged generation",
					"name", newMeta.GetName(), "namespace", newMeta.GetNamespace(), "generation", newMeta.GetGeneration())
				return
			}
		}
	}

	dc.enqueueParent(parentGVR, kwatch.Event{
		Type:      eventType,
		GVR:       parentGVR,
		Name:      newMeta.GetName(),
		Namespace: newMeta.GetNamespace(),
	})
}

// reconcileSuspensionChangedInUpdate reports whether the reconcile-suspended
// annotation flipped between the old and new object. It is symmetric: both
// suspended->enabled and enabled->suspended transitions return true so each is
// reconciled exactly once. A steadily-suspended (or steadily-enabled) instance
// returns false, so it is not re-enqueued every metadata update.
func reconcileSuspensionChangedInUpdate(oldMeta, newMeta metav1.Object) bool {
	oldSuspended := v1alpha1.IsReconcileSuspended(oldMeta.GetAnnotations()[v1alpha1.InstanceReconcileAnnotation])
	newSuspended := v1alpha1.IsReconcileSuspended(newMeta.GetAnnotations()[v1alpha1.InstanceReconcileAnnotation])
	return oldSuspended != newSuspended
}

// graphRevisionPinChangedInUpdate reports whether the graph-revision pin
// annotation changed between the old and new object. Adding, removing and
// retargeting the pin all qualify.
func graphRevisionPinChangedInUpdate(oldMeta, newMeta metav1.Object) bool {
	return oldMeta.GetAnnotations()[v1alpha1.InstanceGraphRevisionAnnotation] !=
		newMeta.GetAnnotations()[v1alpha1.InstanceGraphRevisionAnnotation]
}

// ReferencedGraphRevisions returns every graph revision the instances of
// parent currently reference. ok is false when the revision index is not
// available — no informer, cache not synced, or GraphRevisionPinning
// disabled — in which case the caller must not treat the empty set as "no
// instance references anything".
func (dc *DynamicController) ReferencedGraphRevisions(parent schema.GroupVersionResource) (sets.Set[int64], bool) {
	if !features.FeatureGate.Enabled(features.GraphRevisionPinning) {
		return nil, false
	}
	inf := dc.parents.GetInformer(parent)
	if inf == nil || inf.IsStopped() || !inf.HasSynced() {
		return nil, false
	}
	// A metadata informer has no revision index, and a missing index lists as empty.
	if _, indexed := inf.GetIndexer().GetIndexers()[graphRevisionIndex]; !indexed {
		return nil, false
	}
	refs := sets.New[int64]()
	for _, value := range inf.GetIndexer().ListIndexFuncValues(graphRevisionIndex) {
		rev, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			continue
		}
		refs.Insert(rev)
	}
	return refs, true
}

// InstanceKeys returns the namespaced names of every cached instance of
// parent. ok is false when no synced informer exists for parent.
func (dc *DynamicController) InstanceKeys(parent schema.GroupVersionResource) ([]types.NamespacedName, bool) {
	inf := dc.parents.GetInformer(parent)
	if inf == nil || inf.IsStopped() || !inf.HasSynced() {
		return nil, false
	}
	objects := inf.GetStore().List()
	keys := make([]types.NamespacedName, 0, len(objects))
	for _, obj := range objects {
		objMeta, err := meta.Accessor(obj)
		if err != nil {
			continue
		}
		keys = append(keys, types.NamespacedName{Namespace: objMeta.GetNamespace(), Name: objMeta.GetName()})
	}
	return keys, true
}

// Deregister removes a parent GVR handler and cleans up coordinator state.
func (dc *DynamicController) Deregister(_ context.Context, parent schema.GroupVersionResource) error {
	gvrKey := keyFromGVR(parent)

	// Clean up coordinator state for all instances of this parent.
	dc.coordinator.RemoveParentGVR(parent)

	// Remove parent event handler registration from the informer.
	if val, exists := dc.parentWatches.LoadAndDelete(parent); exists {
		reg := val.(cache.ResourceEventHandlerRegistration)
		if inf := dc.parents.GetInformer(parent); inf != nil {
			if err := inf.RemoveEventHandler(reg); err != nil {
				dc.log.Error(err, "failed to remove parent event handler", "parent", gvrKey)
			}
		}

		// Release the parent ownership; ReleaseWatch stops the informer
		// automatically if no other owners remain.
		dc.parents.ReleaseWatch(parent, "parent")

		metrics.DynGVRCount.Dec()
		metrics.DynHandlerDetachTotal.WithLabelValues("parent").Inc()
		metrics.DynHandlerCount.WithLabelValues("parent").Dec()
		dc.log.V(1).Info("Detached parent watch", "gvr", parent)
	}

	dc.handlers.Delete(parent)

	dc.log.V(1).Info("Successfully unregistered GVR", "gvr", gvrKey)
	return nil
}

func (dc *DynamicController) gracefulShutdown() error {
	dc.log.Info("Starting graceful shutdown")

	dc.watches.Shutdown()
	if dc.parents != dc.watches {
		dc.parents.Shutdown()
	}

	queueShutdownDone := make(chan struct{})
	go func() {
		dc.queue.ShutDown()
		close(queueShutdownDone)
	}()

	ctx := context.Background()
	var cancel context.CancelFunc
	if dc.config.QueueShutdownTimeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, dc.config.QueueShutdownTimeout)
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	defer cancel()

	select {
	case <-queueShutdownDone:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("timeout waiting for queue to shutdown: %w", ctx.Err())
	}
}

// keyFromGVR returns a compact, allocation-efficient string key for the given
// GroupVersionResource in the canonical "group/version/resource" format.
// Unlike [schema.GroupVersionResource.String], it omits labels and avoids extra
// allocations, making it suitable for use as map keys, metrics labels, and cache identifiers.
func keyFromGVR(gvr schema.GroupVersionResource) string {
	var b strings.Builder
	if gvr.Group != "" {
		b.WriteString(gvr.Group)
	}
	if gvr.Version != "" {
		b.WriteRune('/')
		b.WriteString(gvr.Version)
	}
	if gvr.Resource != "" {
		b.WriteRune('/')
		b.WriteString(gvr.Resource)
	}
	return b.String()
}
