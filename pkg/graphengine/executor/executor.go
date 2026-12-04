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

// Package executor converges the cluster toward the desired state encoded
// in a runtime.Runtime. Implementations differ in how they track ownership
// (none, labels, ApplySet), wait for readiness, and prune drift. The Graph
// reconciler consumes whichever implementation is wired in.
package executor

import (
	"context"
	"errors"
	"fmt"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	expv1alpha1 "github.com/kubernetes-sigs/kro/api/v1alpha1"
	"github.com/kubernetes-sigs/kro/pkg/graphengine/runtime"
	"github.com/kubernetes-sigs/kro/pkg/graphengine/watchrouter"
)

// FieldManager is the field-manager identity all SSA writes use. Keep it
// stable across versions so re-applies don't fight prior writes.
const FieldManager = "kro.run/applyset"

// ErrNotReady is the sentinel an executor returns when one or more nodes
// applied successfully but their readyWhen conditions evaluate false. The
// reconciler treats this as a soft "requeue and retry" rather than a hard
// error — the user's spec is fine, the cluster just hasn't converged yet.
var ErrNotReady = errors.New("executor: node not ready")

// ErrResourceDeleting is the sentinel signaling that a managed object an
// executor wanted to apply is still terminating (has a deletionTimestamp).
// The node is held soft not-ready so its dependents gate and the reconcile
// requeues, and it is distinguishable so the reconciler can surface the
// "ResourceDeleting" condition reason. It always also satisfies
// errors.Is(err, ErrNotReady).
var ErrResourceDeleting = errors.New("executor: resource is being deleted")

// ErrDuplicateIdentity is the sentinel signaling that two DISTINCT nodes
// rendered the same Kubernetes object identity (GVK + namespace + name) in one
// Apply walk. It is a HARD error surfaced BEFORE the second node's write, so an
// invalid graph cannot clobber a shared target (or, on the standalone-Graph
// path, cannot leave two same-Graph template managers force-reclaiming each
// other's fields forever while the Graph reports Ready). It does NOT satisfy
// errors.Is(err, ErrNotReady): a duplicate identity is a permanent graph
// misconfiguration the author must fix, not a converge-and-retry condition.
var ErrDuplicateIdentity = errors.New("executor: duplicate resource identity across nodes")

// ResourceDeletingError carries the identity of a managed object that is
// currently terminating so the reconciler can build a condition message.
// Detect it with errors.Is(err, ErrResourceDeleting)
// or extract it with errors.As(err, &*ResourceDeletingError). Its Is method
// reports both ErrResourceDeleting (for the distinguishable terminating
// signal) and ErrNotReady (so generic soft-not-ready handling gates
// dependents and requeues without a hard failure).
type ResourceDeletingError struct {
	NodeID    string
	Namespace string
	Name      string
}

func (e *ResourceDeletingError) Error() string {
	return fmt.Sprintf(
		"resource %q for node %q is currently being deleted; "+
			"waiting for deletion to complete before continuing reconciliation",
		e.ref(),
		e.NodeID,
	)
}

// ref renders "<namespace>/<name>" (or just "<name>" for cluster-scoped
// objects) so the condition message contains the exact
// `resource "<ns>/<name>"` substring specs assert on.
func (e *ResourceDeletingError) ref() string {
	if e.Namespace == "" {
		return e.Name
	}
	return e.Namespace + "/" + e.Name
}

// Is makes the typed error satisfy both sentinels: ErrResourceDeleting for
// the distinguishable terminating case and ErrNotReady so the executor's and
// reconciler's generic soft-not-ready paths treat it as a requeue.
func (e *ResourceDeletingError) Is(target error) bool {
	return target == ErrResourceDeleting || target == ErrNotReady
}

// ApplyResult records what an Apply call observed. The Reconciler uses
// it to drive the prune set: Applied lists entries whose identities we
// know this cycle; Unresolved lists NodeIDs whose Resolve hit data-
// pending (we can't enumerate their identities, so the Reconciler keeps
// their previous entries as "uncertain — still wanted").
//
// Order matters: Applied is appended in topological apply order so
// reverse iteration gives reverse-apply order on prune.
type ApplyResult struct {
	Applied    []expv1alpha1.ManagedResource
	Unresolved []string // NodeIDs whose Resolve hit data-pending this cycle
	// Contributions records one entry per patch node that applied this
	// cycle. Patch nodes contribute fields to resources they do not own,
	// so they are tracked separately from Applied — they are never pruned
	// or deleted, only released (SSA field-manager removal) when the patch
	// node is gone.
	Contributions []Contribution
	// Unwatched lists the kinds whose drift watch was skipped because the
	// applying identity may not watch them. Only the impersonated Graph path
	// skips watches.
	Unwatched []Unwatched
}

// Unwatched is one kind, in one namespace scope, that the applying identity
// may not watch, so changes to it are not detected.
type Unwatched struct {
	GVR       schema.GroupVersionResource
	Namespace string
	// Err is set when the access review itself failed; nil means denied.
	Err error
}

// Contribution identifies fields a patch node applied to a target resource
// under a dedicated field manager. On prune the fields owned by FieldManager
// are released (an empty SSA apply) so the target keeps every other field and
// is never deleted.
type Contribution struct {
	APIVersion   string `json:"apiVersion"`
	Kind         string `json:"kind"`
	Namespace    string `json:"namespace,omitempty"`
	Name         string `json:"name"`
	Subresource  string `json:"subresource,omitempty"`
	FieldManager string `json:"fieldManager"`
}

// ToleratedRejection describes a collection item whose server-side-apply UPDATE
// was rejected as Invalid/BadRequest on an existing object and tolerated. The
// live object is kept and the node still converges, so an immutable-field update
// does not wedge the instance. This signal does not affect readiness or requeue;
// other update failures hold the node not-ready instead.
type ToleratedRejection struct {
	NodeID     string // fully-qualified node path
	APIVersion string // target apiVersion ("apps/v1", "v1", ...)
	Kind       string // target kind
	Namespace  string
	Name       string
	// Reason classifies the validation rejection ("field immutable" or "invalid request").
	Reason string
	// Cause is the raw API error string, for the log/event detail.
	Cause string
}

// Interface is the cluster-I/O surface used by the Graph reconciler.
// Implementations should treat Apply as idempotent and Delete as tolerant
// of partial prior progress (NotFound is success).
type Interface interface {
	// Apply walks the runtime in topological order, resolves each node's
	// desired state, registers a watch with the supplied Watcher, and
	// applies the resource to the cluster.
	//
	// Soft errors (ErrDataPending from Resolve / IsIgnored,
	// ErrWaitingForReadiness from CheckReadiness) do not abort the walk
	// — they are recorded and returned wrapped as ErrNotReady, while
	// the walk continues so every reachable node still declares its
	// watch and contributes its identities to Applied. Hard errors
	// (apply 5xx, type errors, unsupported kinds) do not abort the walk
	// either: the failing node is recorded (and never marked ready, so
	// its dependents stay gated), independent nodes still run, and the
	// hard errors are joined and returned after the walk, dominating any
	// soft signal. Applied carries everything that reached the cluster.
	//
	// The Watcher is the per-Graph handle obtained from the dynamic
	// controller; pass watchrouter.NoopWatcher{} when drift
	// detection is not desired (CLI / dry runs).
	Apply(ctx context.Context, rt *runtime.Runtime, w watchrouter.Watcher) (ApplyResult, error)

	// Delete removes the supplied managed resources from the cluster in
	// the reverse of the slice's order. UID precondition is applied per
	// entry so we never remove an impostor that replaced our resource
	// out of band. NotFound is tolerated. Safe to call repeatedly.
	//
	// UID-free entries require a nonempty ownerUID and a readable object with
	// this Graph's template manager and no peer template manager. Deletion uses
	// both UID and resourceVersion from that snapshot; conflicts remain errors.
	// NotFound or NoMatch GETs skip the entry; other GET errors, including Forbidden,
	// propagate. DELETE NotFound is success; DELETE Forbidden and NoMatch are errors.
	//
	// Unlike Apply, Delete does not consult the runtime — it operates
	// purely from the persisted tracking record. This means a Graph
	// whose spec was edited (template renamed, forEach shrunk, node
	// removed) can still be deleted cleanly: the record knows what was
	// applied, regardless of what the current spec would re-derive.
	Delete(ctx context.Context, ownerUID types.UID, resources []expv1alpha1.ManagedResource) error

	// Release relinquishes the fields each Contribution's field manager
	// owns on its target by server-side applying an object that carries
	// only identity (apiVersion/kind/metadata.name[+namespace]) under that
	// manager. SSA drops every field the manager previously owned while
	// leaving the object and other managers' fields intact. A target that
	// no longer exists (NotFound) is tolerated. Safe to call repeatedly.
	Release(ctx context.Context, contributions []Contribution) error
}
