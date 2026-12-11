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

package revisions

import (
	"strings"
	"sync"

	"k8s.io/apimachinery/pkg/runtime/schema"

	krov1alpha1 "github.com/kubernetes-sigs/kro/api/v1alpha1"
	"github.com/kubernetes-sigs/kro/pkg/graph"
	"github.com/kubernetes-sigs/kro/pkg/metrics"
)

// RevisionState is the runtime status of a revision in the in-memory cache.
//
// These values are internal scheduling signals between controllers. They are
// intentionally separate from GraphRevision API status, which is conditions-only.
type RevisionState string

const (
	// RevisionStatePending means the GraphRevision object exists but compilation
	// has not completed yet.
	RevisionStatePending RevisionState = "Pending"
	// RevisionStateActive means compilation succeeded and CompiledGraph is ready
	// for direct consumption by reconcilers.
	RevisionStateActive RevisionState = "Active"
	// RevisionStateFailed means compilation failed for this revision.
	RevisionStateFailed RevisionState = "Failed"
)

// OwnerKey is the logical ownership key that groups revisions, typically an
// owning object's name. It is a string alias.
type OwnerKey = string

// Entry is a single cached revision record for an owner.
type Entry struct {
	// OwnerKey is the logical ownership key. Revisions are grouped by it so a
	// re-created owner can still reuse existing GraphRevisions.
	OwnerKey OwnerKey
	// Revision is the monotonic revision number under OwnerKey.
	Revision int64
	// SpecHash is copied from GraphRevision spec and used by callers for
	// issuance decisions.
	SpecHash string
	// State is the runtime readiness signal for this entry.
	State RevisionState
	// CompiledGraph is populated for active revisions.
	// Registry writes enforce that Active never exists without a graph.
	CompiledGraph *graph.Graph
	// IgnoreStatusUpdates names managed scalar children with independent CEL
	// reads and a verified CRD status subresource in this revision.
	IgnoreStatusUpdates map[string]schema.GroupVersionResource

	// RGDSpec is an optional copy of the source RGD spec at the time this
	// revision was compiled. Populated by the graphrevision controller so
	// consumers can reconstruct a full *v1alpha1.ResourceGraphDefinition without
	// a separate API fetch. May be nil; callers must tolerate nil.
	RGDSpec *krov1alpha1.ResourceGraphDefinitionSpec
}

// rgdBucket holds all revisions for a single RGD name.
type rgdBucket struct {
	// entries is keyed by revision number.
	entries map[int64]Entry
	// latestRevision/hasLatest keep Latest() O(1) without scanning entries on
	// read paths.
	latestRevision int64
	hasLatest      bool
}

// Registry is an in-memory cache shared by reconcilers.
//
// The API server remains the source of truth. This cache exists to avoid
// recompiling graphs and to coordinate revision readiness between controllers.
type Registry struct {
	// mu protects byRGD and all nested bucket state.
	mu    sync.RWMutex
	byRGD map[string]*rgdBucket
}

// NewRegistry creates an empty registry for compiled graph revisions.
func NewRegistry() *Registry {
	return &Registry{
		byRGD: make(map[string]*rgdBucket),
	}
}

// Put inserts or replaces a revision entry.
//
// Behavior:
// - idempotent overwrite for the same (OwnerKey, Revision)
// - advances latest pointer only when a strictly newer revision is written
//
// Contract:
// - Callers always provide explicit State
func (r *Registry) Put(entry Entry) {
	r.mu.Lock()
	defer r.mu.Unlock()

	bucket, ok := r.byRGD[entry.OwnerKey]
	if !ok {
		bucket = &rgdBucket{
			entries: make(map[int64]Entry),
		}
		r.byRGD[entry.OwnerKey] = bucket
	}

	if existing, ok := bucket.entries[entry.Revision]; ok {
		metrics.GraphRevisionRegistryEntries.WithLabelValues(revisionStateLabel(existing.State)).Dec()
		if existing.State != entry.State {
			metrics.GraphRevisionRegistryTransitions.WithLabelValues(
				revisionStateLabel(existing.State),
				revisionStateLabel(entry.State),
			).Inc()
		}
	}

	bucket.entries[entry.Revision] = entry
	metrics.GraphRevisionRegistryEntries.WithLabelValues(revisionStateLabel(entry.State)).Inc()
	if !bucket.hasLatest || entry.Revision > bucket.latestRevision {
		bucket.latestRevision = entry.Revision
		bucket.hasLatest = true
	}
}

// Get returns the entry for a specific (OwnerKey, Revision) pair.
func (r *Registry) Get(rgdName string, revision int64) (Entry, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	bucket, ok := r.byRGD[rgdName]
	if !ok {
		return Entry{}, false
	}

	entry, ok := bucket.entries[revision]
	if !ok {
		return Entry{}, false
	}

	return entry, true
}

// HasAll returns true when all listed revision numbers are present for rgdName.
//
// This is a membership check only. Callers handle entry state separately.
func (r *Registry) HasAll(rgdName string, revisions []int64) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if len(revisions) == 0 {
		return true
	}

	bucket, ok := r.byRGD[rgdName]
	if !ok {
		return false
	}

	for _, revision := range revisions {
		if _, ok := bucket.entries[revision]; !ok {
			return false
		}
	}

	return true
}

// Latest returns the highest revision entry for rgdName.
//
// It returns false when there is no bucket, no latest marker, or if bucket
// metadata points to a missing entry.
func (r *Registry) Latest(rgdName string) (Entry, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	bucket, ok := r.byRGD[rgdName]
	if !ok || !bucket.hasLatest {
		return Entry{}, false
	}

	entry, ok := bucket.entries[bucket.latestRevision]
	if !ok {
		return Entry{}, false
	}

	return entry, true
}

// Delete removes one revision entry for rgdName.
//
// The method is idempotent and safe to call for absent buckets/revisions.
func (r *Registry) Delete(rgdName string, revision int64) {
	r.mu.Lock()
	defer r.mu.Unlock()

	bucket, ok := r.byRGD[rgdName]
	if !ok {
		return
	}

	entry, ok := bucket.entries[revision]
	if !ok {
		return
	}

	delete(bucket.entries, revision)
	metrics.GraphRevisionRegistryEntries.WithLabelValues(revisionStateLabel(entry.State)).Dec()
	metrics.GraphRevisionRegistryEvictions.WithLabelValues().Inc()
	if len(bucket.entries) == 0 {
		delete(r.byRGD, rgdName)
		return
	}

	if bucket.latestRevision != revision {
		// Fast path: deleting a non-latest revision cannot affect Latest().
		return
	}

	recomputeLatest(bucket)
}

// DeleteAll removes every revision entry for rgdName.
//
// This is used during RGD deletion to eagerly evict all cached revisions so
// that a recreated RGD with the same name cannot resolve stale compiled graphs.
func (r *Registry) DeleteAll(rgdName string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	bucket, ok := r.byRGD[rgdName]
	if !ok {
		return
	}

	for _, entry := range bucket.entries {
		metrics.GraphRevisionRegistryEntries.WithLabelValues(revisionStateLabel(entry.State)).Dec()
	}
	metrics.GraphRevisionRegistryEvictions.WithLabelValues().Add(float64(len(bucket.entries)))
	delete(r.byRGD, rgdName)
}

// DeleteRevisionsBefore removes all entries with revision strictly lower than minRevision.
//
// This is used by retention GC to keep only recent revisions per RGD.
func (r *Registry) DeleteRevisionsBefore(rgdName string, minRevision int64) {
	r.mu.Lock()
	defer r.mu.Unlock()

	bucket, ok := r.byRGD[rgdName]
	if !ok {
		return
	}

	deleted := 0
	for revision := range bucket.entries {
		if revision < minRevision {
			metrics.GraphRevisionRegistryEntries.WithLabelValues(revisionStateLabel(bucket.entries[revision].State)).Dec()
			delete(bucket.entries, revision)
			deleted++
		}
	}
	if deleted > 0 {
		metrics.GraphRevisionRegistryEvictions.WithLabelValues().Add(float64(deleted))
	}

	if len(bucket.entries) == 0 {
		delete(r.byRGD, rgdName)
		return
	}

	if bucket.latestRevision >= minRevision {
		// Fast path: latest is still retained.
		return
	}

	recomputeLatest(bucket)
}

// revisionStateLabel converts a RevisionState to a lowercase string suitable
// for use as a Prometheus label value.
func revisionStateLabel(state RevisionState) string {
	return strings.ToLower(string(state))
}

func recomputeLatest(bucket *rgdBucket) {
	// Rebuild latest pointer from current entries after a deletion path invalidates
	// the previous marker.
	var (
		latestRevision int64
		hasLatest      bool
	)
	for revision := range bucket.entries {
		if !hasLatest || revision > latestRevision {
			latestRevision = revision
			hasLatest = true
		}
	}

	bucket.latestRevision = latestRevision
	bucket.hasLatest = hasLatest
}
