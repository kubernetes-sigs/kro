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

package core_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/rand"
	"sigs.k8s.io/controller-runtime/pkg/client"

	krov1alpha1 "github.com/kubernetes-sigs/kro/api/v1alpha1"
	"github.com/kubernetes-sigs/kro/pkg/metadata"
	"github.com/kubernetes-sigs/kro/pkg/testutil/generator"
)

var _ = Describe("CRD selectable fields", func() {
	var namespace string

	BeforeEach(func(ctx SpecContext) {
		namespace = "test-" + rand.String(5)
		Expect(env.Client.Create(ctx, &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: namespace},
		})).To(Succeed())
	})

	AfterEach(func(ctx SpecContext) {
		Expect(env.Client.Delete(ctx, &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: namespace},
		})).To(Succeed())
	})

	It("copies marked fields onto the CRD and serves field selectors", func(ctx SpecContext) {
		kind := "Sel" + rand.String(5)
		rgd := generator.NewResourceGraphDefinition("selectable-"+rand.String(5),
			generator.WithSchema(kind, "v1alpha1", map[string]any{
				"environment": "string | required=true selectable=true",
				"region":      `string | enum="us,eu" selectable=true`,
				"replicas":    "integer | default=1 selectable=true",
				"enabled":     "boolean | default=false selectable=true",
				"name":        "string | required=true",
				"tier":        "Tier",
				"placement": map[string]any{
					"zone": "string | selectable=true",
				},
			}, nil, generator.WithTypes(map[string]any{
				"Tier": `string | enum="free,paid" selectable=true`,
			})),
		)
		Expect(env.Client.Create(ctx, rgd)).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			err := env.Client.Delete(ctx, rgd)
			if err != nil && !apierrors.IsNotFound(err) {
				Expect(err).NotTo(HaveOccurred())
			}
		})

		crdName := metadata.ResolvePlural(kind, "") + ".kro.run"
		crd := &apiextensionsv1.CustomResourceDefinition{}
		Eventually(func(g Gomega, ctx SpecContext) {
			g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)).To(Succeed())
			g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))
			g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: crdName}, crd)).To(Succeed())
			g.Expect(crd.Spec.Versions).To(HaveLen(1))
			g.Expect(crd.Spec.Versions[0].SelectableFields).To(Equal([]apiextensionsv1.SelectableField{
				{JSONPath: ".spec.enabled"},
				{JSONPath: ".spec.environment"},
				{JSONPath: ".spec.placement.zone"},
				{JSONPath: ".spec.region"},
				{JSONPath: ".spec.replicas"},
				{JSONPath: ".spec.tier"},
			}))
		}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

		prod := newSelectableInstance(kind, namespace, "prod-app", map[string]any{
			"environment": "prod",
			"region":      "us",
			"replicas":    int64(2),
			"enabled":     true,
			"name":        "frontend",
			"tier":        "paid",
			"placement":   map[string]any{"zone": "east"},
		})
		dev := newSelectableInstance(kind, namespace, "dev-app", map[string]any{
			"environment": "dev",
			"region":      "eu",
			"replicas":    int64(1),
			"enabled":     false,
			"name":        "frontend",
			"tier":        "free",
			"placement":   map[string]any{"zone": "west"},
		})
		Expect(env.Client.Create(ctx, prod)).To(Succeed())
		Expect(env.Client.Create(ctx, dev)).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			_ = env.Client.Delete(ctx, prod)
			_ = env.Client.Delete(ctx, dev)
		})

		group := prod.GroupVersionKind().Group
		expectFieldSelector := func(selector fields.Selector, names ...string) {
			Eventually(func(g Gomega, ctx SpecContext) {
				list := &unstructured.UnstructuredList{}
				list.SetGroupVersionKind(schema.GroupVersionKind{
					Group:   group,
					Version: "v1alpha1",
					Kind:    kind + "List",
				})
				g.Expect(env.Client.List(ctx, list, &client.ListOptions{
					Namespace:     namespace,
					FieldSelector: selector,
				})).To(Succeed())
				got := make([]string, 0, len(list.Items))
				for _, item := range list.Items {
					got = append(got, item.GetName())
				}
				g.Expect(got).To(ConsistOf(names))
			}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
		}

		expectFieldSelector(fields.OneTermEqualSelector("spec.environment", "prod"), "prod-app")
		expectFieldSelector(fields.OneTermEqualSelector("spec.region", "eu"), "dev-app")
		expectFieldSelector(fields.OneTermEqualSelector("spec.replicas", "2"), "prod-app")
		expectFieldSelector(fields.OneTermEqualSelector("spec.enabled", "false"), "dev-app")
		expectFieldSelector(fields.OneTermEqualSelector("spec.tier", "paid"), "prod-app")
		expectFieldSelector(fields.OneTermEqualSelector("spec.placement.zone", "west"), "dev-app")

		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(schema.GroupVersionKind{
			Group:   group,
			Version: "v1alpha1",
			Kind:    kind + "List",
		})
		err := env.Client.List(ctx, list, &client.ListOptions{
			Namespace:     namespace,
			FieldSelector: fields.OneTermEqualSelector("spec.name", "frontend"),
		})
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("spec.name"))
	})

	It("updates selectable fields when the ResourceGraphDefinition changes", func(ctx SpecContext) {
		kind := "Selup" + rand.String(5)
		rgd := generator.NewResourceGraphDefinition("selectable-update-"+rand.String(5),
			generator.WithSchema(kind, "v1alpha1", map[string]any{
				"environment": "string",
			}, nil),
		)
		Expect(env.Client.Create(ctx, rgd)).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			_ = env.Client.Delete(ctx, rgd)
		})

		crdName := metadata.ResolvePlural(kind, "") + ".kro.run"
		crd := &apiextensionsv1.CustomResourceDefinition{}
		Eventually(func(g Gomega, ctx SpecContext) {
			g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)).To(Succeed())
			g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))
			g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: crdName}, crd)).To(Succeed())
			g.Expect(crd.Spec.Versions[0].SelectableFields).To(BeEmpty())
		}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

		Eventually(func(g Gomega, ctx SpecContext) {
			g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)).To(Succeed())
			rgd.Spec.Schema.Spec = toRawExtension(map[string]any{
				"environment": "string | selectable=true",
			})
			g.Expect(env.Client.Update(ctx, rgd)).To(Succeed())
		}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

		Eventually(func(g Gomega, ctx SpecContext) {
			g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: crdName}, crd)).To(Succeed())
			g.Expect(crd.Spec.Versions[0].SelectableFields).To(Equal([]apiextensionsv1.SelectableField{
				{JSONPath: ".spec.environment"},
			}))
		}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
	})

	It("rejects a selectable field nested under an array", func(ctx SpecContext) {
		kind := "Selarr" + rand.String(5)
		rgd := generator.NewResourceGraphDefinition("selectable-array-"+rand.String(5),
			generator.WithSchema(kind, "v1alpha1", map[string]any{
				"items": "[]Item",
			}, nil, generator.WithTypes(map[string]any{
				"Item": map[string]any{
					"name": "string | selectable=true",
				},
			})),
		)
		Expect(env.Client.Create(ctx, rgd)).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			_ = env.Client.Delete(ctx, rgd)
		})
		expectRGDInactiveWithError(ctx, rgd, "cannot be nested under an array")
	})

	It("rejects more than 8 selectable fields", func(ctx SpecContext) {
		kind := "Selmax" + rand.String(5)
		spec := map[string]any{}
		for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"} {
			spec[name] = "string | selectable=true"
		}
		rgd := generator.NewResourceGraphDefinition("selectable-max-"+rand.String(5),
			generator.WithSchema(kind, "v1alpha1", spec, nil),
		)
		Expect(env.Client.Create(ctx, rgd)).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			_ = env.Client.Delete(ctx, rgd)
		})
		expectRGDInactiveWithError(ctx, rgd, "at most 8 selectable fields are allowed, found 9")
	})
})

func newSelectableInstance(kind, namespace, name string, spec map[string]any) *unstructured.Unstructured {
	instance := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kro.run/v1alpha1",
		"kind":       kind,
		"metadata": map[string]any{
			"name":      name,
			"namespace": namespace,
		},
		"spec": spec,
	}}
	return instance
}
