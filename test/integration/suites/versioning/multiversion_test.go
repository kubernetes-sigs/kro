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

package versioning_test

import (
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/rand"
	"sigs.k8s.io/controller-runtime/pkg/client"

	krov1alpha1 "github.com/kubernetes-sigs/kro/api/v1alpha1"
)

// hubSpec is the instance spec of the hub version used by these specs.
var hubSpec = map[string]any{"value": "string | default=\"hello\""}

func previousVersion(apiVersion string, spec map[string]any) krov1alpha1.PreviousSchemaVersion {
	return krov1alpha1.PreviousSchemaVersion{APIVersion: apiVersion, Spec: toRawExtension(spec)}
}

// schemaVersions is an RGD edit that sets the hub version and replaces the
// previous versions.
func schemaVersions(hub string, previous ...krov1alpha1.PreviousSchemaVersion) func(*krov1alpha1.ResourceGraphDefinition) {
	return func(rgd *krov1alpha1.ResourceGraphDefinition) {
		rgd.Spec.Schema.APIVersion = hub
		rgd.Spec.Schema.PreviousVersions = previous
	}
}

// updateRGD applies mutate to the live RGD, retrying on conflict.
func updateRGD(ctx SpecContext, cl client.Client, name string, mutate func(*krov1alpha1.ResourceGraphDefinition)) {
	GinkgoHelper()
	Eventually(func(g Gomega, ctx SpecContext) {
		rgd := &krov1alpha1.ResourceGraphDefinition{}
		g.Expect(cl.Get(ctx, types.NamespacedName{Name: name}, rgd)).To(Succeed())
		mutate(rgd)
		g.Expect(cl.Update(ctx, rgd)).To(Succeed())
	}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
}

// createInstance creates an instance and waits for its ConfigMap.
func createInstance(ctx SpecContext, kind, namespace, name string) *unstructured.Unstructured {
	GinkgoHelper()
	instance := newInstance(kind, namespace, name)
	Expect(env.Client.Create(ctx, instance)).To(Succeed())
	cmKey := types.NamespacedName{Namespace: namespace, Name: name + "-cm"}
	Eventually(func(g Gomega, ctx SpecContext) {
		g.Expect(env.Client.Get(ctx, cmKey, &corev1.ConfigMap{})).To(Succeed())
	}, 60*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
	return instance
}

// expectUpdateRejected applies mutate to the RGD and expects the API server
// to refuse the update with the given message.
func expectUpdateRejected(ctx SpecContext, name string, mutate func(*krov1alpha1.ResourceGraphDefinition), message string) {
	GinkgoHelper()
	Eventually(func(g Gomega, ctx SpecContext) {
		rgd := &krov1alpha1.ResourceGraphDefinition{}
		g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: name}, rgd)).To(Succeed())
		mutate(rgd)
		err := env.Client.Update(ctx, rgd)
		g.Expect(apierrors.IsInvalid(err)).To(BeTrue(), "expected an Invalid error, got: %v", err)
		g.Expect(err.Error()).To(ContainSubstring(message))
	}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
}

// expectKindUnready waits for the RGD's KindReady condition to go false with
// the given reason, and returns the condition message.
func expectKindUnready(ctx SpecContext, name, reason string) string {
	GinkgoHelper()
	var message string
	Eventually(func(g Gomega, ctx SpecContext) {
		rgd := &krov1alpha1.ResourceGraphDefinition{}
		g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: name}, rgd)).To(Succeed())
		var found bool
		for _, condition := range rgd.Status.Conditions {
			if condition.Type != krov1alpha1.RGDConditionTypeKindReady {
				continue
			}
			found = true
			g.Expect(condition.Status).To(Equal(metav1.ConditionFalse))
			g.Expect(condition.Reason).NotTo(BeNil())
			g.Expect(*condition.Reason).To(Equal(reason))
			if condition.Message != nil {
				message = *condition.Message
			}
		}
		g.Expect(found).To(BeTrue(), "KindReady condition not present")
	}, 60*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
	return message
}

// instanceCRD reads the generated CRD for a kind. The isolating client maps
// the per-process group back to kro.run on the way out.
func instanceCRD(g Gomega, ctx SpecContext, kind string) *apiextensionsv1.CustomResourceDefinition {
	crd := &apiextensionsv1.CustomResourceDefinition{}
	name := strings.ToLower(kind) + "s.kro.run"
	g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: name}, crd)).To(Succeed())
	return crd
}

func storageVersionOf(crd *apiextensionsv1.CustomResourceDefinition) string {
	for _, version := range crd.Spec.Versions {
		if version.Storage {
			return version.Name
		}
	}
	return ""
}

func servedVersionsOf(crd *apiextensionsv1.CustomResourceDefinition) []string {
	var served []string
	for _, version := range crd.Spec.Versions {
		if version.Served {
			served = append(served, version.Name)
		}
	}
	return served
}

var _ = Describe("MultiVersion", func() {
	var namespace string

	BeforeEach(func(ctx SpecContext) {
		namespace = fmt.Sprintf("test-%s", rand.String(5))
		Expect(env.Client.Create(ctx, &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: namespace},
		})).To(Succeed())
	})

	It("moves the hub forward, keeps serving the previous version and migrates storage", func(ctx SpecContext) {
		kind := "HubMoveApp"
		rgd := configMapRGD("test-hub-move-"+rand.String(5), kind, nil)
		createRGD(ctx, rgd)
		createInstance(ctx, kind, namespace, "legacy")

		// Move the hub to v1beta1, keeping v1alpha1 as a served spoke.
		updateRGD(ctx, env.Client, rgd.Name, schemaVersions("v1beta1", previousVersion("v1alpha1", hubSpec)))
		waitForRGDActive(ctx, env.Client, rgd)

		Eventually(func(g Gomega, ctx SpecContext) {
			crd := instanceCRD(g, ctx, kind)
			g.Expect(storageVersionOf(crd)).To(Equal("v1beta1"))
			g.Expect(servedVersionsOf(crd)).To(ConsistOf("v1beta1", "v1alpha1"))
			g.Expect(crd.Spec.Conversion).NotTo(BeNil())
			g.Expect(crd.Spec.Conversion.Strategy).To(Equal(apiextensionsv1.NoneConverter))
		}, 60*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

		getBeta := func(g Gomega, ctx SpecContext) *unstructured.Unstructured {
			beta := &unstructured.Unstructured{}
			beta.SetAPIVersion("kro.run/v1beta1")
			beta.SetKind(kind)
			g.Expect(env.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "legacy"}, beta)).To(Succeed())
			return beta
		}

		// The object created as v1alpha1 is readable as v1beta1 and keeps
		// reconciling under the new hub.
		Eventually(func(g Gomega, ctx SpecContext) {
			value, found, err := unstructured.NestedString(getBeta(g, ctx).Object, "spec", "value")
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(found).To(BeTrue())
			g.Expect(value).To(Equal("hello"))
		}, 60*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

		// It is not stuck in an error either: an edit made through the new hub
		// reaches the ConfigMap.
		Eventually(func(g Gomega, ctx SpecContext) {
			beta := getBeta(g, ctx)
			g.Expect(unstructured.SetNestedField(beta.Object, "moved", "spec", "value")).To(Succeed())
			g.Expect(env.Client.Update(ctx, beta)).To(Succeed())
		}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
		Eventually(func(g Gomega, ctx SpecContext) {
			cm := &corev1.ConfigMap{}
			g.Expect(env.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "legacy-cm"}, cm)).To(Succeed())
			g.Expect(cm.Data).To(HaveKeyWithValue("value", "moved"))

			state, _, _ := unstructured.NestedString(getBeta(g, ctx).Object, "status", "state")
			g.Expect(state).To(Equal("ACTIVE"))
		}, 60*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

		// Storage migration trims status.storedVersions to the hub alone.
		Eventually(func(g Gomega, ctx SpecContext) {
			crd := instanceCRD(g, ctx, kind)
			g.Expect(crd.Status.StoredVersions).To(Equal([]string{"v1beta1"}))
		}, 90*time.Second, 500*time.Millisecond).WithContext(ctx).Should(Succeed())

		// Once nothing is stored under v1alpha1, it can be dropped.
		updateRGD(ctx, env.Client, rgd.Name, schemaVersions("v1beta1"))
		Eventually(func(g Gomega, ctx SpecContext) {
			crd := instanceCRD(g, ctx, kind)
			g.Expect(servedVersionsOf(crd)).To(ConsistOf("v1beta1"))
		}, 60*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
	})

	It("retires a previous version that objects are still stored under", func(ctx SpecContext) {
		kind := "RetireRaceApp"
		rgd := configMapRGD("test-retire-race-"+rand.String(5), kind, nil)
		createRGD(ctx, rgd)
		createInstance(ctx, kind, namespace, "stored-as-alpha")

		// Retire the old version as soon as the CRD serves the new one. The
		// storage migration runs while that edit is blocked, and unblocks it.
		updateRGD(ctx, env.Client, rgd.Name, schemaVersions("v1beta1", previousVersion("v1alpha1", hubSpec)))
		Eventually(func(g Gomega, ctx SpecContext) {
			crd := instanceCRD(g, ctx, kind)
			g.Expect(servedVersionsOf(crd)).To(ConsistOf("v1beta1", "v1alpha1"))
		}, 60*time.Second, 100*time.Millisecond).WithContext(ctx).Should(Succeed())

		updateRGD(ctx, env.Client, rgd.Name, schemaVersions("v1beta1"))

		Eventually(func(g Gomega, ctx SpecContext) {
			crd := instanceCRD(g, ctx, kind)
			g.Expect(servedVersionsOf(crd)).To(ConsistOf("v1beta1"))
			g.Expect(crd.Status.StoredVersions).To(Equal([]string{"v1beta1"}))
		}, 120*time.Second, 500*time.Millisecond).WithContext(ctx).Should(Succeed())
		waitForRGDActive(ctx, env.Client, rgd)
	})

	It("rejects moving the hub without keeping the old one as a previous version", func(ctx SpecContext) {
		kind := "DropHubApp"
		rgd := configMapRGD("test-drop-hub-"+rand.String(5), kind, nil)
		createRGD(ctx, rgd)

		// The old hub is always listed in status.storedVersions, so this edit
		// could never be applied. The API server refuses it up front.
		expectUpdateRejected(ctx, rgd.Name, schemaVersions("v1beta1"),
			"apiVersion may only change when its previous value is listed under previousVersions")

		// Declaring the old hub as a previous version in the same edit is accepted.
		updateRGD(ctx, env.Client, rgd.Name, schemaVersions("v1beta1", previousVersion("v1alpha1", hubSpec)))
		waitForRGDActive(ctx, env.Client, rgd)
		Eventually(func(g Gomega, ctx SpecContext) {
			crd := instanceCRD(g, ctx, kind)
			g.Expect(storageVersionOf(crd)).To(Equal("v1beta1"))
		}, 60*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
	})

	It("rejects a breaking edit to a previous version and a previous version the hub cannot store", func(ctx SpecContext) {
		kind := "SpokeDriftApp"
		wideSpec := map[string]any{
			"value": "string | default=\"hello\"",
			"extra": "string | default=\"present\"",
		}
		rgd := configMapRGD("test-spoke-"+rand.String(5), kind, nil)
		rgd.Spec.Schema.APIVersion = "v1beta1"
		rgd.Spec.Schema.Spec = toRawExtension(wideSpec)
		rgd.Spec.Schema.PreviousVersions = []krov1alpha1.PreviousSchemaVersion{previousVersion("v1alpha1", wideSpec)}
		createRGD(ctx, rgd)

		// Dropping a field from the spoke breaks its own clients, like any breaking change.
		updateRGD(ctx, env.Client, rgd.Name, schemaVersions("v1beta1", previousVersion("v1alpha1", hubSpec)))

		message := expectKindUnready(ctx, rgd.Name, "Failed")
		Expect(message).To(ContainSubstring("version v1alpha1 differs incompatibly"))

		// A spoke field the hub does not declare cannot be stored.
		updateRGD(ctx, env.Client, rgd.Name, schemaVersions("v1beta1", previousVersion("v1alpha1", map[string]any{
			"value":  "string | default=\"hello\"",
			"extra":  "string | default=\"present\"",
			"legacy": "string | default=\"old\"",
		})))

		message = expectKindUnready(ctx, rgd.Name, "SpokeSchemaMismatch")
		Expect(message).To(ContainSubstring("v1alpha1 cannot be converted to v1beta1"))
	})

	It("rejects moving the hub backwards", func(ctx SpecContext) {
		kind := "BackwardsApp"
		rgd := configMapRGD("test-backwards-"+rand.String(5), kind, nil)
		rgd.Spec.Schema.APIVersion = "v1beta1"
		createRGD(ctx, rgd)

		expectUpdateRejected(ctx, rgd.Name, schemaVersions("v1alpha1"),
			"apiVersion may only change when its previous value is listed under previousVersions")

		// Keeping the old hub as a previous version passes admission, and then
		// fails the graph: a previous version may not outrank the hub.
		updateRGD(ctx, env.Client, rgd.Name, schemaVersions("v1alpha1", previousVersion("v1beta1", hubSpec)))

		Eventually(func(g Gomega, ctx SpecContext) {
			live := &krov1alpha1.ResourceGraphDefinition{}
			g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, live)).To(Succeed())
			var message string
			for _, condition := range live.Status.Conditions {
				if condition.Type == krov1alpha1.RGDConditionTypeGraphAccepted && condition.Status == metav1.ConditionFalse && condition.Message != nil {
					message = *condition.Message
				}
			}
			g.Expect(message).To(ContainSubstring("must have lower priority than schema.apiVersion v1alpha1"))
		}, 60*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

		Consistently(func(g Gomega, ctx SpecContext) {
			crd := instanceCRD(g, ctx, kind)
			g.Expect(storageVersionOf(crd)).To(Equal("v1beta1"))
		}, 3*time.Second, 1*time.Second).WithContext(ctx).Should(Succeed())

		// The rejected edit can be taken back as it was made.
		updateRGD(ctx, env.Client, rgd.Name, schemaVersions("v1beta1"))
		waitForRGDActive(ctx, env.Client, rgd)
	})

	It("rejects a hub move that changes a default while the strategy is Manual", func(ctx SpecContext) {
		kind := "HeldDefaultApp"
		rgd := manualRGD("test-held-default-"+rand.String(5), kind, nil)
		createRGD(ctx, rgd)
		createInstance(ctx, kind, namespace, "held")

		// Held instances are stored under the hub too, so they would get its default.
		updateRGD(ctx, env.Client, rgd.Name, func(rgd *krov1alpha1.ResourceGraphDefinition) {
			schemaVersions("v1beta1", previousVersion("v1alpha1", hubSpec))(rgd)
			rgd.Spec.Schema.Spec = toRawExtension(map[string]any{"value": "string | default=\"changed\""})
		})

		message := expectKindUnready(ctx, rgd.Name, "Failed")
		Expect(message).To(ContainSubstring(
			"default changes are not allowed with rollout strategy Manual: storage version v1alpha1 to v1beta1"))
		Consistently(func(g Gomega, ctx SpecContext) {
			g.Expect(storageVersionOf(instanceCRD(g, ctx, kind))).To(Equal("v1alpha1"))
		}, 3*time.Second, 1*time.Second).WithContext(ctx).Should(Succeed())

		updateRGD(ctx, env.Client, rgd.Name, func(rgd *krov1alpha1.ResourceGraphDefinition) {
			schemaVersions("v1alpha1")(rgd)
			rgd.Spec.Schema.Spec = toRawExtension(hubSpec)
		})
		waitForRGDActive(ctx, env.Client, rgd)
	})

	It("keeps a field only the new hub declares on an instance held on the old hub", func(ctx SpecContext) {
		kind := "HeldHubFieldApp"
		rgd := manualRGD("test-held-hub-field-"+rand.String(5), kind, nil)
		createRGD(ctx, rgd)
		held := createInstance(ctx, kind, namespace, "held")

		updateRGD(ctx, env.Client, rgd.Name, func(rgd *krov1alpha1.ResourceGraphDefinition) {
			schemaVersions("v1beta1", previousVersion("v1alpha1", hubSpec))(rgd)
			rgd.Spec.Schema.Spec = toRawExtension(map[string]any{
				"value":    hubSpec["value"],
				"replicas": "integer | default=1",
			})
		})
		waitForRGDActive(ctx, env.Client, rgd)
		Eventually(func(g Gomega, ctx SpecContext) {
			g.Expect(storageVersionOf(instanceCRD(g, ctx, kind))).To(Equal("v1beta1"))
		}, 60*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

		beta := held.DeepCopy()
		beta.SetAPIVersion("kro.run/v1beta1")
		updateInstance(ctx, env.Client, beta, func(live *unstructured.Unstructured) {
			Expect(unstructured.SetNestedField(live.Object, int64(9), "spec", "replicas")).To(Succeed())
			Expect(unstructured.SetNestedField(live.Object, "edited", "spec", "value")).To(Succeed())
		})

		// The held revision still reconciles the edit it knows about.
		Eventually(func(g Gomega, ctx SpecContext) {
			cm := &corev1.ConfigMap{}
			g.Expect(env.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "held-cm"}, cm)).To(Succeed())
			g.Expect(cm.Data).To(HaveKeyWithValue("value", "edited"))
		}, 60*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

		Consistently(func(g Gomega, ctx SpecContext) {
			live := beta.DeepCopy()
			g.Expect(env.Client.Get(ctx, client.ObjectKeyFromObject(beta), live)).To(Succeed())
			replicas, _, err := unstructured.NestedInt64(live.Object, "spec", "replicas")
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(replicas).To(Equal(int64(9)))
			g.Expect(instanceGraphRevision(g, ctx, beta)).To(Equal(int64(1)))
		}, 5*time.Second, 500*time.Millisecond).WithContext(ctx).Should(Succeed())
	})

	It("takes a rejected hub move back", func(ctx SpecContext) {
		kind := "RevertMoveApp"
		rgd := configMapRGD("test-revert-move-"+rand.String(5), kind, nil)
		createRGD(ctx, rgd)
		instance := createInstance(ctx, kind, namespace, "app")
		cmKey := types.NamespacedName{Namespace: namespace, Name: "app-cm"}

		// The previous version declares a field the new hub cannot store.
		updateRGD(ctx, env.Client, rgd.Name, schemaVersions("v1beta1", previousVersion("v1alpha1", map[string]any{
			"value":  "string | default=\"hello\"",
			"legacy": "string | default=\"old\"",
		})))
		expectKindUnready(ctx, rgd.Name, "SpokeSchemaMismatch")
		Expect(env.Client.Delete(ctx, &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "app-cm"},
		})).To(Succeed())

		// Reverts and clears previous versions. This should be okay, because we want
		// to be able to go back cleanly instead of blocking forever.
		updateRGD(ctx, env.Client, rgd.Name, schemaVersions("v1alpha1"))
		waitForRGDActive(ctx, env.Client, rgd)

		// The instance reconciles again under the restored hub.
		Eventually(func(g Gomega, ctx SpecContext) {
			g.Expect(env.Client.Get(ctx, cmKey, &corev1.ConfigMap{})).To(Succeed())
			live := instance.DeepCopy()
			g.Expect(env.Client.Get(ctx, client.ObjectKeyFromObject(instance), live)).To(Succeed())
			state, _, _ := unstructured.NestedString(live.Object, "status", "state")
			g.Expect(state).To(Equal("ACTIVE"))
		}, 60*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
	})
})
