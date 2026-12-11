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
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	apimachineryruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/kubernetes-sigs/kro/pkg/graph/revisions"
	"github.com/kubernetes-sigs/kro/pkg/graphengine/executor"
	"github.com/kubernetes-sigs/kro/pkg/metadata"
)

// controllerTestParentGVRBeta is the same instance resource served under a
// later version, as a multi-version CRD does.
var controllerTestParentGVRBeta = schema.GroupVersionResource{
	Group: "kro.run", Version: "v1beta1", Resource: "webapps",
}

// TestInstanceWritesGoThroughTheHub: an instance read under another served
// version is written through the hub, where the API server prunes nothing.
func TestInstanceWritesGoThroughTheHub(t *testing.T) {
	stored := newInstanceObject("demo", "default")
	require.NoError(t, unstructured.SetNestedField(stored.Object, "hub-only", "spec", "extra"))
	raw := newControllerTestDynamicClient(t, stored)
	c, _ := newGraphEngineControllerUnderTest(t, raw, testEmptyRGDSpec(), revisions.RevisionStateActive, nil, nil)

	held := newInstanceObject("demo", "default")
	held.SetAPIVersion(controllerTestParentGVRBeta.GroupVersion().String())

	assert.Equal(t, controllerTestParentGVR.GroupVersion().String(), c.instancePatch(held).GetAPIVersion())

	require.NoError(t, c.stampInstanceMetadata(context.Background(), held))
	var patched []schema.GroupVersionResource
	for _, action := range raw.Actions() {
		if patch, ok := action.(k8stesting.PatchAction); ok {
			patched = append(patched, patch.GetResource())
		}
	}
	assert.Equal(t, []schema.GroupVersionResource{controllerTestParentGVR}, patched)

	assert.True(t, metadata.HasInstanceFinalizer(held), "the stamped metadata is taken from the hub's answer")
	assert.Equal(t, controllerTestParentGVRBeta.GroupVersion().String(), held.GetAPIVersion())
	_, found, err := unstructured.NestedString(held.Object, "spec", "extra")
	require.NoError(t, err)
	assert.False(t, found, "the hub's answer must not hand its fields to a graph held on another version")
}

// TestOwnStatusAtReaddressesTheAuthorStatusEntry: the ledger entry follows the
// hub, so it is never released through the version it was first written under.
func TestOwnStatusAtReaddressesTheAuthorStatusEntry(t *testing.T) {
	inst := newInstanceObject("demo", "default")
	own := executor.Contribution{
		APIVersion: "kro.run/v1alpha1", Kind: "WebApp", Namespace: "default", Name: "demo",
		Subresource: "status", FieldManager: "m",
	}
	other := executor.Contribution{APIVersion: "v1", Kind: "ConfigMap", Namespace: "default", Name: "demo", FieldManager: "m"}
	sibling := own
	sibling.Name = "other"

	prior := []executor.Contribution{own, other, sibling}
	got := ownStatusAt(prior, inst, "kro.run/v1beta1")

	moved := own
	moved.APIVersion = "kro.run/v1beta1"
	assert.Equal(t, []executor.Contribution{moved, other, sibling}, got)
	assert.Equal(t, "kro.run/v1alpha1", prior[0].APIVersion, "the input is not modified")
	assert.False(t, contributedBeyondOwnStatus([]executor.Contribution{moved}, inst),
		"the writeback through the hub is still the instance's own status")
}

// TestGetInstanceAtVersionReadsThroughTheRequestedVersion covers the re-read
// the engine does when a graph revision was compiled against a different
// version than the one the instance arrived on.
func TestGetInstanceAtVersionReadsThroughTheRequestedVersion(t *testing.T) {
	stored := newInstanceObject("demo", "default")
	stored.SetAPIVersion("kro.run/v1beta1")
	require.NoError(t, unstructured.SetNestedField(stored.Object, "beta-only", "spec", "extra"))

	scheme := apimachineryruntime.NewScheme()
	raw := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		scheme,
		map[schema.GroupVersionResource]string{
			controllerTestParentGVR:     "WebAppList",
			controllerTestParentGVRBeta: "WebAppList",
			controllerTestDeployGVR:     "DeploymentList",
			controllerTestCMGVR:         "ConfigMapList",
		},
		stored,
	)
	c, _ := newGraphEngineControllerUnderTest(t, raw, testEmptyRGDSpec(), revisions.RevisionStateActive, nil, nil)

	fetched, err := c.getInstanceAtVersion(context.Background(), newInstanceObject("demo", "default"), "v1beta1")
	require.NoError(t, err)
	value, found, err := unstructured.NestedString(fetched.Object, "spec", "extra")
	require.NoError(t, err)
	require.True(t, found, "the field only the later version declares must be visible")
	assert.Equal(t, "beta-only", value)

	var requested []schema.GroupVersionResource
	for _, action := range raw.Actions() {
		if get, ok := action.(k8stesting.GetAction); ok {
			requested = append(requested, get.GetResource())
		}
	}
	assert.Contains(t, requested, controllerTestParentGVRBeta)

	_, err = c.getInstanceAtVersion(context.Background(), newInstanceObject("missing", "default"), "v1beta1")
	assert.True(t, apierrors.IsNotFound(err),
		"a version that does not serve the instance surfaces NotFound so the caller can hold the revision")
}
