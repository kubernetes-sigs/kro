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
	"fmt"

	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/kubernetes-sigs/kro/api/v1alpha1"
	"github.com/kubernetes-sigs/kro/pkg/features"
	"github.com/kubernetes-sigs/kro/pkg/metadata"
	"github.com/kubernetes-sigs/kro/pkg/metrics"
)

// cleanupResourceGraphDefinition handles the deletion of a ResourceGraphDefinition by shutting down its associated
// microcontroller and cleaning up the CRD if enabled. It executes cleanup operations in order:
// 1. Shuts down the microcontroller
// 2. Evicts all cached graph revisions from the in-memory registry
// 3. Deletes the associated CRD (if CRD deletion is enabled)
func (r *ResourceGraphDefinitionReconciler) cleanupResourceGraphDefinition(ctx context.Context, rgd *v1alpha1.ResourceGraphDefinition) error {
	ctrl.LoggerFrom(ctx).V(1).Info("cleaning up resource graph definition", "name", rgd.Name)

	gvr := metadata.GetResourceGraphDefinitionInstanceGVR(rgd.Spec.Schema)
	r.migrationPolls.Delete(rgd.UID)

	// Check in-memory map to avoid stale status data. The registered GVR is
	// authoritative: with multi-version schemas the spec's hub version may
	// already have moved past the version instances are served under.
	if registered, ok := r.registeredGVR(rgd.UID); ok {
		gvr = registered
		// shutdown microcontroller
		if err := r.shutdownResourceGraphDefinitionMicroController(ctx, &gvr); err != nil {
			return fmt.Errorf("failed to shutdown microcontroller: %w", err)
		}
	} else {
		ctrl.LoggerFrom(ctx).V(1).Info("skipping controller shutdown, controller was never registered", "name", rgd.Name)
	}

	// Clean up all instance-level condition metrics for this GVR.
	if features.FeatureGate.Enabled(features.InstanceConditionMetrics) {
		metrics.DeleteGVRMetrics(gvr)
	}

	// Registry eviction is NOT done here. The GraphRevision controller evicts
	// individual entries as each revision is deleted by GC, and the bucket is
	// automatically removed when the last entry is evicted.
	//
	// This is safe because:
	// - The micro-controller is already stopped above, so no instance
	//   reconciles can read from the registry for this RGD.
	// - listGraphRevisions filters out terminating revisions.
	// - New revision numbers are always higher than existing ones.
	//
	// Not evicting here allows orphaned revisions (cascade=orphan) to remain
	// in the registry and be re-adopted by a recreated RGD with the same name.

	// cleanup CRD
	crdName := extractCRDName(rgd.Spec.Schema)
	if err := r.cleanupResourceGraphDefinitionCRD(ctx, rgd.Name, crdName); err != nil {
		return fmt.Errorf("failed to cleanup CRD %s: %w", crdName, err)
	}

	return nil
}

// shutdownResourceGraphDefinitionMicroController stops the dynamic controller associated with the given GVR.
// This ensures no new reconciliations occur for this resource type.
func (r *ResourceGraphDefinitionReconciler) shutdownResourceGraphDefinitionMicroController(ctx context.Context, gvr *schema.GroupVersionResource) error {
	if err := r.dynamicController.Deregister(ctx, *gvr); err != nil {
		return fmt.Errorf("error stopping service: %w", err)
	}
	return nil
}

// cleanupResourceGraphDefinitionCRD deletes the CRD if CRD deletion is enabled and this RGD owns it.
func (r *ResourceGraphDefinitionReconciler) cleanupResourceGraphDefinitionCRD(ctx context.Context, rgdName, crdName string) error {
	if !r.cfg.AllowCRDDeletion {
		ctrl.LoggerFrom(ctx).Info(
			"skipping CRD deletion because allowCRDDeletion is disabled",
			"crd", crdName,
		)
		return nil
	}

	// Check if we own this CRD by reading its labels
	crd, err := r.crdManager.Get(ctx, crdName)
	if err != nil {
		// CRD already deleted or never existed
		return nil
	}

	owner, ok := crd.GetLabels()[metadata.ResourceGraphDefinitionNameLabel]
	if !ok || owner != rgdName {
		ctrl.LoggerFrom(ctx).V(1).Info(
			"skipping CRD deletion, not owned by this RGD",
			"crd", crdName,
			"rgd", rgdName,
			"owner", owner,
		)
		return nil
	}

	if err := r.crdManager.Delete(ctx, crdName); err != nil {
		return fmt.Errorf("error deleting CRD: %w", err)
	}
	return nil
}

// extractCRDName generates the CRD name from a given schema by resolving its
// plural form and appending the API group.
func extractCRDName(s *v1alpha1.Schema) string {
	return fmt.Sprintf("%s.%s", metadata.ResolvePlural(s.Kind, s.Plural), s.Group)
}
