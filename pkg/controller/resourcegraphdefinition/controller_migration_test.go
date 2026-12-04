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

package resourcegraphdefinition

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
	ctrl "sigs.k8s.io/controller-runtime"

	featuregatetesting "k8s.io/component-base/featuregate/testing"

	"github.com/kubernetes-sigs/kro/api/v1alpha1"
	krofake "github.com/kubernetes-sigs/kro/pkg/client/fake"
	"github.com/kubernetes-sigs/kro/pkg/features"
	"github.com/kubernetes-sigs/kro/pkg/metadata"
	"github.com/kubernetes-sigs/kro/pkg/metrics"
	kwatch "github.com/kubernetes-sigs/kro/pkg/watch"
)

const migrationTestHub = "v1beta1"

func migrationTestName() string {
	return storageVersionMigrationName(migrationTestHub, "networks.example.io")
}

// migrationTestCRD is a two-version instance CRD that still stores objects
// under the retired version.
func migrationTestCRD() *extv1.CustomResourceDefinition {
	return &extv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{
			Name: "networks.example.io",
			Labels: map[string]string{
				metadata.OwnedLabel:                       "true",
				metadata.ResourceGraphDefinitionNameLabel: "network-graph",
			},
		},
		Spec: extv1.CustomResourceDefinitionSpec{
			Group: "example.io",
			Names: extv1.CustomResourceDefinitionNames{Kind: "Network", Plural: "networks"},
			Versions: []extv1.CustomResourceDefinitionVersion{
				{Name: migrationTestHub, Served: true, Storage: true},
				{Name: "v1alpha1", Served: true},
			},
		},
		Status: extv1.CustomResourceDefinitionStatus{
			StoredVersions: []string{"v1alpha1", migrationTestHub},
		},
	}
}

func migrationTestRGD() *v1alpha1.ResourceGraphDefinition {
	return &v1alpha1.ResourceGraphDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "network-graph", UID: "rgd-uid"},
		Spec: v1alpha1.ResourceGraphDefinitionSpec{
			Schema: &v1alpha1.Schema{Group: "example.io", APIVersion: migrationTestHub, Kind: "Network"},
		},
	}
}

// newMigrationReconciler wires a reconciler with one instance stored under the
// hub version. Its cluster serves the migration API when serveMigrationAPI is set.
func newMigrationReconciler(
	t testing.TB,
	serveMigrationAPI bool,
	migrations ...runtime.Object,
) (*ResourceGraphDefinitionReconciler, *stubCRDManager, *dynamicfake.FakeDynamicClient) {
	t.Helper()
	// The kro rewrite pass reads instances from the parent informer, which
	// only carries the seeded instance in full when revision pinning is on.
	featuregatetesting.SetFeatureGateDuringTest(t, features.FeatureGate, features.GraphRevisionPinning, true)

	hubGVR := instanceGVRFor(migrationTestHub)
	instance := newInstance("stored-instance", 0, "")
	instance.SetAPIVersion("example.io/" + migrationTestHub)

	objects := append([]runtime.Object{instance}, migrations...)
	dynamicClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(),
		map[schema.GroupVersionResource]string{
			hubGVR:                     "NetworkList",
			storageVersionMigrationGVR: "StorageVersionMigrationList",
		},
		objects...,
	)

	kubeClient := kubefake.NewSimpleClientset()
	if serveMigrationAPI {
		kubeClient.Resources = []*metav1.APIResourceList{{
			GroupVersion: storageVersionMigrationGroupVersion,
			APIResources: []metav1.APIResource{{Name: storageVersionMigrationGVR.Resource}},
		}}
	}

	clientSet := krofake.NewFakeSet(dynamicClient)
	clientSet.KubernetesClient = kubeClient

	dc := newRunningDynamicControllerWithInstances(t, hubGVR, instance)
	require.NoError(t, dc.Register(context.Background(), hubGVR, func(context.Context, ctrl.Request) error { return nil }))

	crdManager := &stubCRDManager{getReturn: migrationTestCRD()}
	reconciler := &ResourceGraphDefinitionReconciler{
		clientSet:         clientSet,
		crdManager:        crdManager,
		dynamicController: dc,
		metadataLabeler:   metadata.NewKROMetaLabeler(),
		cfg:               Config{StorageMigrationTimeout: time.Hour},
	}
	return reconciler, crdManager, dynamicClient
}

func migrationObject(age time.Duration, conditionType string) *unstructured.Unstructured {
	migration := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": storageVersionMigrationGroupVersion,
		"kind":       "StorageVersionMigration",
		"metadata": map[string]any{
			"name":              migrationTestName(),
			"creationTimestamp": metav1.NewTime(time.Now().Add(-age)).UTC().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"resource": map[string]any{"group": "example.io", "resource": "networks"},
		},
	}}
	if conditionType != "" {
		setMigrationCondition(migration, conditionType, age)
	}
	return migration
}

func setMigrationCondition(migration *unstructured.Unstructured, conditionType string, age time.Duration) {
	_ = unstructured.SetNestedSlice(migration.Object, []any{map[string]any{
		"type": conditionType, "status": "True", "message": "from test",
		"lastTransitionTime": metav1.NewTime(time.Now().Add(-age)).UTC().Format(time.RFC3339),
	}}, "status", "conditions")
}

func getMigration(dynamicClient *dynamicfake.FakeDynamicClient) (*unstructured.Unstructured, error) {
	return dynamicClient.Resource(storageVersionMigrationGVR).Get(context.Background(), migrationTestName(), metav1.GetOptions{})
}

func TestStorageMigrationCreatesMigrationObject(t *testing.T) {
	reconciler, crdManager, dynamicClient := newMigrationReconciler(t, true)

	done, err := reconciler.reconcileStorageMigration(context.Background(), migrationTestRGD())
	require.NoError(t, err)
	assert.False(t, done, "migration is still in flight")
	assert.Empty(t, crdManager.storedVersions, "stored versions must not be trimmed before the migration finishes")

	created, err := getMigration(dynamicClient)
	require.NoError(t, err)
	resource, found, err := unstructured.NestedMap(created.Object, "spec", "resource")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, map[string]any{"group": "example.io", "resource": "networks"}, resource)
	assert.Equal(t, "network-graph", created.GetLabels()[metadata.ResourceGraphDefinitionNameLabel])
}

func TestStorageMigrationRemovesObjectWhenTheMigratorTrimsStoredVersions(t *testing.T) {
	reconciler, crdManager, dynamicClient := newMigrationReconciler(t, true)

	done, err := reconciler.reconcileStorageMigration(context.Background(), migrationTestRGD())
	require.NoError(t, err)
	require.False(t, done)

	// The cluster's migrator finishes and trims storedVersions before kro looks again.
	crdManager.getReturn.Status.StoredVersions = []string{migrationTestHub}

	done, err = reconciler.reconcileStorageMigration(context.Background(), migrationTestRGD())
	require.NoError(t, err)
	assert.True(t, done)
	assert.Empty(t, crdManager.storedVersions, "the migrator already trimmed, nothing to write")

	_, err = getMigration(dynamicClient)
	assert.True(t, apierrors.IsNotFound(err), "the finished migration object is removed")
}

func TestStorageMigrationSucceeded(t *testing.T) {
	reconciler, crdManager, dynamicClient := newMigrationReconciler(t, true,
		migrationObject(time.Minute, "Succeeded"))

	done, err := reconciler.reconcileStorageMigration(context.Background(), migrationTestRGD())
	require.NoError(t, err)
	assert.True(t, done)
	assert.Equal(t, []string{migrationTestHub}, crdManager.storedVersions["networks.example.io"])

	_, err = getMigration(dynamicClient)
	assert.True(t, apierrors.IsNotFound(err), "a finished migration object is removed")
}

func TestStorageMigrationFallsBackWhenTheMigratorStalls(t *testing.T) {
	reconciler, crdManager, dynamicClient := newMigrationReconciler(t, true,
		migrationObject(time.Hour, ""))
	reconciler.cfg.StorageMigrationTimeout = time.Minute

	done, err := reconciler.reconcileStorageMigration(context.Background(), migrationTestRGD())
	require.NoError(t, err)
	assert.True(t, done, "kro migrates the objects itself once the migrator misses its deadline")
	assert.Equal(t, []string{migrationTestHub}, crdManager.storedVersions["networks.example.io"])

	_, err = getMigration(dynamicClient)
	assert.True(t, apierrors.IsNotFound(err), "the stalled migration object is removed")

	// A later migration of the same CRD does not wait for the migrator again.
	assert.True(t, reconciler.migrationStalled("networks.example.io"))
}

func TestStorageMigrationWaitsWhileTheMigratorIsWithinItsDeadline(t *testing.T) {
	reconciler, crdManager, _ := newMigrationReconciler(t, true,
		migrationObject(time.Second, ""))

	done, err := reconciler.reconcileStorageMigration(context.Background(), migrationTestRGD())
	require.NoError(t, err)
	assert.False(t, done)
	assert.Empty(t, crdManager.storedVersions)
	assert.False(t, reconciler.migrationStalled("networks.example.io"))
}

func TestStorageMigrationWaitsForARunningMigratorPastTheDeadline(t *testing.T) {
	migration := migrationObject(2*runningStorageMigrationTimeout, "")
	setMigrationCondition(migration, "Running", 10*time.Minute)
	reconciler, crdManager, dynamicClient := newMigrationReconciler(t, true, migration)
	reconciler.cfg.StorageMigrationTimeout = time.Minute

	done, err := reconciler.reconcileStorageMigration(context.Background(), migrationTestRGD())
	require.NoError(t, err)
	assert.False(t, done)
	assert.Empty(t, crdManager.storedVersions)
	assert.False(t, reconciler.migrationStalled("networks.example.io"))

	_, err = getMigration(dynamicClient)
	assert.NoError(t, err, "a migration the migrator is working on is left alone")
}

func TestStorageMigrationFallsBackWhenARunningMigratorGoesSilent(t *testing.T) {
	reconciler, crdManager, dynamicClient := newMigrationReconciler(t, true,
		migrationObject(2*runningStorageMigrationTimeout, "Running"))

	done, err := reconciler.reconcileStorageMigration(context.Background(), migrationTestRGD())
	require.NoError(t, err)
	assert.True(t, done, "kro migrates the objects itself once a running migration reports nothing new for too long")
	assert.Equal(t, []string{migrationTestHub}, crdManager.storedVersions["networks.example.io"])

	_, err = getMigration(dynamicClient)
	assert.True(t, apierrors.IsNotFound(err), "the abandoned migration object is removed")
	assert.True(t, reconciler.migrationStalled("networks.example.io"))
}

func TestStorageMigrationWithoutClusterAPI(t *testing.T) {
	reconciler, crdManager, dynamicClient := newMigrationReconciler(t, false)

	done, err := reconciler.reconcileStorageMigration(context.Background(), migrationTestRGD())
	require.NoError(t, err)
	assert.True(t, done)
	assert.Equal(t, []string{migrationTestHub}, crdManager.storedVersions["networks.example.io"])

	// Every stored instance is rewritten through the hub version.
	assert.True(t, instancePatched(dynamicClient, "stored-instance"),
		"the kro pass must rewrite each instance through the hub version")
}

func TestStorageMigrationLeavesACRDTheRGDDoesNotOwnAlone(t *testing.T) {
	tests := []struct {
		name   string
		labels map[string]string
	}{
		{name: "not owned by kro"},
		{name: "owned by another RGD", labels: map[string]string{
			metadata.OwnedLabel:                       "true",
			metadata.ResourceGraphDefinitionNameLabel: "other-graph",
		}},
	}
	for _, tt := range tests {
		for _, serveMigrationAPI := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, migration API served %t", tt.name, serveMigrationAPI), func(t *testing.T) {
				reconciler, crdManager, dynamicClient := newMigrationReconciler(t, serveMigrationAPI)
				crdManager.getReturn.Labels = tt.labels

				done, err := reconciler.reconcileStorageMigration(context.Background(), migrationTestRGD())
				require.NoError(t, err)
				assert.True(t, done)
				assert.Empty(t, crdManager.storedVersions, "stored versions of a foreign CRD must not be trimmed")
				assert.Empty(t, dynamicClient.Actions(), "no migration object and no instance rewrite for a foreign CRD")
			})
		}
	}
}

func TestStorageMigrationRetriesAFailedDiscovery(t *testing.T) {
	reconciler, crdManager, dynamicClient := newMigrationReconciler(t, true)
	discoveryFails := true
	kubeClient := reconciler.clientSet.Kubernetes().(*kubefake.Clientset)
	kubeClient.PrependReactor("get", "resource", func(clienttesting.Action) (bool, runtime.Object, error) {
		if discoveryFails {
			return true, nil, errors.New("discovery unavailable")
		}
		return false, nil, nil
	})

	done, err := reconciler.reconcileStorageMigration(context.Background(), migrationTestRGD())
	require.Error(t, err)
	assert.False(t, done)
	assert.Empty(t, crdManager.storedVersions)
	assert.False(t, instancePatched(dynamicClient, "stored-instance"),
		"a failed discovery call must not send the migration through kro")

	discoveryFails = false
	done, err = reconciler.reconcileStorageMigration(context.Background(), migrationTestRGD())
	require.NoError(t, err)
	assert.False(t, done, "migration is still in flight")

	_, err = getMigration(dynamicClient)
	assert.NoError(t, err, "the cluster's migrator is used once discovery answers")
}

// instancePatched reports whether the fake dynamic client saw a patch of the
// named instance on the hub version's resource.
func instancePatched(dynamicClient *dynamicfake.FakeDynamicClient, name string) bool {
	hubGVR := instanceGVRFor(migrationTestHub)
	for _, action := range dynamicClient.Actions() {
		patch, ok := action.(clienttesting.PatchAction)
		if !ok {
			continue
		}
		if patch.GetResource() == hubGVR && patch.GetName() == name {
			return true
		}
	}
	return false
}

func TestStorageMigrationNoopWhenOnlyTheHubIsStored(t *testing.T) {
	reconciler, crdManager, dynamicClient := newMigrationReconciler(t, true)
	crdManager.getReturn.Status.StoredVersions = []string{migrationTestHub}

	done, err := reconciler.reconcileStorageMigration(context.Background(), migrationTestRGD())
	require.NoError(t, err)
	assert.True(t, done)
	assert.Empty(t, crdManager.storedVersions, "nothing to migrate, nothing to write")
	assert.Empty(t, dynamicClient.Actions(), "this path runs on every reconcile and must make no API calls")
}

// A pending storage migration requeues the RGD every few seconds. Those passes
// must not send every instance through a reconcile again.
func TestReconcileDoesNotReenqueueInstancesWhilePollingAStorageMigration(t *testing.T) {
	featuregatetesting.SetFeatureGateDuringTest(t, features.FeatureGate, features.GraphRevisionPinning, true)
	featuregatetesting.SetFeatureGateDuringTest(t, features.FeatureGate, features.MultiVersionSchema, true)

	rgd := newTestRGD("network-graph")
	rgd.UID = "rgd-uid"
	rgd.Generation = 1
	liveRevision, entry := newActiveGraphRevisionFixture(t, rgd, 1)
	gvr := entry.CompiledGraph.Instance.Meta.GVR

	clientSet := krofake.NewFakeSet(dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(),
		map[schema.GroupVersionResource]string{storageVersionMigrationGVR: "StorageVersionMigrationList"},
	))
	kubeClient := kubefake.NewSimpleClientset()
	kubeClient.Resources = []*metav1.APIResourceList{{
		GroupVersion: storageVersionMigrationGroupVersion,
		APIResources: []metav1.APIResource{{Name: storageVersionMigrationGVR.Resource}},
	}}
	clientSet.KubernetesClient = kubeClient

	dc := newRunningDynamicControllerWithInstances(t, gvr, newInstance("one", 0, ""), newInstance("two", 0, ""))
	reconciler := newServingReconciler(t, &stubCRDManager{getReturn: migrationTestCRD()}, dc, liveRevision)
	reconciler.clientSet = clientSet
	reconciler.revisionsRegistry.Put(entry)
	reconciler.cfg.StorageMigrationTimeout = time.Hour

	enqueued := metrics.DynInformerEventsTotal.WithLabelValues(gvr.String(), string(kwatch.EventUpdate))
	before := testutil.ToFloat64(enqueued)
	reconcile := func() float64 {
		t.Helper()
		result, _, _, err := reconciler.reconcileResourceGraphDefinition(context.Background(), rgd)
		require.NoError(t, err)
		require.Equal(t, 3*time.Second, result.RequeueAfter, "the migration is still pending")
		return testutil.ToFloat64(enqueued) - before
	}

	assert.Equal(t, 2.0, reconcile(), "registering the controller enqueues both instances")
	assert.Equal(t, 2.0, reconcile(), "a pass that only polls the migration enqueues nothing")
	assert.Equal(t, 2.0, reconcile(), "nor does the one after it")

	rgd.Generation = 2
	assert.Equal(t, 4.0, reconcile(), "an edit made while the migration is pending still reaches the instances")
}
