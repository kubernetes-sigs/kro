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

package core_test

import (
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/rand"

	krov1alpha1 "github.com/kubernetes-sigs/kro/api/v1alpha1"
	"github.com/kubernetes-sigs/kro/pkg/metadata"
	"github.com/kubernetes-sigs/kro/pkg/testutil/generator"
)

var _ = Describe("CRD", func() {
	var (
		namespace string
	)

	BeforeEach(func(ctx SpecContext) {
		namespace = fmt.Sprintf("test-%s", rand.String(5))
		// Create namespace
		Expect(env.Client.Create(ctx, &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name: namespace,
			},
		})).To(Succeed())
	})

	AfterEach(func(ctx SpecContext) {
		Expect(env.Client.Delete(ctx, &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name: namespace,
			},
		})).To(Succeed())
	})

	Context("CRD Creation", func() {
		DescribeTable("should validate instance metadata.name for both CRD scopes",
			func(ctx SpecContext, scope krov1alpha1.ResourceScope) {
				suffix := strings.ToLower(string(scope))
				kind := "NameValidation" + string(scope)
				rgd := generator.NewResourceGraphDefinition("test-name-validation-"+suffix,
					generator.WithSchema(kind, "v1alpha1", map[string]any{}, nil),
				)
				rgd.Spec.Schema.Scope = scope
				rgd.Spec.Schema.Metadata = &krov1alpha1.CRDMetadata{
					Validation: krov1alpha1.MetadataValidation{
						Name: `maxLength=30 validation="self.startsWith('a')"`,
					},
				}
				Expect(env.Client.Create(ctx, rgd)).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(env.Client.Delete(ctx, rgd)).To(Succeed())
				})

				Eventually(func(g Gomega, ctx SpecContext) {
					g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)).To(Succeed())
					g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))
				}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

				newInstance := func(name, generateName string) *unstructured.Unstructured {
					instance := &unstructured.Unstructured{Object: map[string]any{
						"apiVersion": "kro.run/v1alpha1",
						"kind":       kind,
						"metadata":   map[string]any{},
						"spec":       map[string]any{},
					}}
					instance.SetName(name)
					instance.SetGenerateName(generateName)
					if scope == krov1alpha1.ResourceScopeNamespaced {
						instance.SetNamespace(namespace)
					}
					return instance
				}

				valid := newInstance(strings.Repeat("a", 30), "")
				Expect(env.Client.Create(ctx, valid)).To(Succeed())
				Expect(env.Client.Delete(ctx, valid)).To(Succeed())
				Expect(env.Client.Create(ctx, newInstance(strings.Repeat("a", 31), ""))).ToNot(Succeed())
				Expect(env.Client.Create(ctx, newInstance("blocked", ""))).ToNot(Succeed())
				Expect(env.Client.Create(ctx, newInstance("Invalid_Name", ""))).ToNot(Succeed())
				Expect(env.Client.Create(ctx, newInstance("", strings.Repeat("a", 25)+"-"))).ToNot(Succeed())
			},
			Entry("namespaced", krov1alpha1.ResourceScopeNamespaced),
			Entry("cluster scoped", krov1alpha1.ResourceScopeCluster),
		)

		It("should create CRD when ResourceGraphDefinition is created", func(ctx SpecContext) {
			// Create a simple ResourceGraphDefinition
			rgd := generator.NewResourceGraphDefinition("test-crd",
				generator.WithSchema(
					"TestResource", "v1alpha1",
					map[string]any{
						"field1": "string",
						"field2": "integer | default=42",
					},
					nil,
				),
				generator.WithResource("res1", map[string]any{
					"apiVersion": "v1",
					"kind":       "ConfigMap",
					"metadata": map[string]any{
						"name": "${schema.spec.field1}",
					},
					"data": map[string]any{
						"key":  "value",
						"key2": "${string(schema.spec.field2)}",
					},
				}, nil, nil),
			)

			Expect(env.Client.Create(ctx, rgd)).To(Succeed())

			// Verify CRD is created
			crd := &apiextensionsv1.CustomResourceDefinition{}
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{
					Name: "testresources.kro.run",
				}, crd)
				g.Expect(err).ToNot(HaveOccurred())

				// Verify CRD spec
				g.Expect(crd.Spec.Group).To(Equal("kro.run"))
				g.Expect(crd.Spec.Names.Kind).To(Equal("TestResource"))
				g.Expect(crd.Spec.Names.Plural).To(Equal("testresources"))

				// Verify schema
				props := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties

				// Check spec schema
				g.Expect(props["spec"].Properties["field1"].Type).To(Equal("string"))
				g.Expect(props["spec"].Properties["field2"].Type).To(Equal("integer"))
				g.Expect(props["spec"].Properties["field2"].Default.Raw).To(Equal([]byte("42")))
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			Expect(env.Client.Delete(ctx, rgd)).To(Succeed())
		})

		It("should not keep updating the CRD when a float default is a whole number", func(ctx SpecContext) {
			rgd := generator.NewResourceGraphDefinition("test-crd-float-default",
				generator.WithSchema(
					"TestFloatDefault", "v1alpha1",
					map[string]any{
						"ratio": "float | default=1.0",
					},
					nil,
				),
			)

			Expect(env.Client.Create(ctx, rgd)).To(Succeed())

			crd := &apiextensionsv1.CustomResourceDefinition{}
			var generation int64
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{
					Name: "testfloatdefaults.kro.run",
				}, crd)
				g.Expect(err).ToNot(HaveOccurred())

				props := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties
				g.Expect(props["spec"].Properties["ratio"].Default.Raw).To(Equal([]byte("1")))
				generation = crd.Generation
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			Consistently(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{
					Name: "testfloatdefaults.kro.run",
				}, crd)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(crd.Generation).To(Equal(generation))
			}, 5*time.Second, 500*time.Millisecond).WithContext(ctx).Should(Succeed())

			Expect(env.Client.Delete(ctx, rgd)).To(Succeed())
		})

		It("should update CRD when ResourceGraphDefinition is updated", func(ctx SpecContext) {
			// Create initial ResourceGraphDefinition
			rgd := generator.NewResourceGraphDefinition("test-crd-update",
				generator.WithSchema(
					"TestUpdate", "v1alpha1",
					map[string]any{
						"field1": "string",
						"field2": "integer | default=42",
					},
					nil,
				),
			)
			Expect(env.Client.Create(ctx, rgd)).To(Succeed())

			// Wait for initial CRD
			crd := &apiextensionsv1.CustomResourceDefinition{}
			Eventually(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, types.NamespacedName{
					Name: "testupdates.kro.run",
				}, crd)).To(Succeed())
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Update ResourceGraphDefinition with new fields
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{
					Name: rgd.Name,
				}, rgd)
				g.Expect(err).ToNot(HaveOccurred())

				rgd.Spec.Schema.Spec = toRawExtension(map[string]any{
					"field1": "string",
					"field2": "integer | default=42",
					"field3": "boolean",
				})

				err = env.Client.Update(ctx, rgd)
				g.Expect(err).ToNot(HaveOccurred())
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Verify CRD is updated
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{
					Name: "testupdates.kro.run",
				}, crd)
				g.Expect(err).ToNot(HaveOccurred())

				props := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties
				g.Expect(props["spec"].Properties).To(HaveLen(3))
				g.Expect(props["spec"].Properties["field3"].Type).To(Equal("boolean"))
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			Expect(env.Client.Delete(ctx, rgd)).To(Succeed())
		})

		It("should reconcile metadata-only CRD changes", func(ctx SpecContext) {
			rgd := generator.NewResourceGraphDefinition("test-crd-metadata",
				generator.WithSchema("TestMetadata", "v1alpha1", map[string]any{"field": "string"}, nil),
			)
			Expect(env.Client.Create(ctx, rgd)).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(env.Client.Delete(ctx, rgd)).To(Succeed())
			})

			crd := &apiextensionsv1.CustomResourceDefinition{}
			crdKey := types.NamespacedName{Name: "testmetadata.kro.run"}
			Eventually(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, crdKey, crd)).To(Succeed())
				g.Expect(crd.Annotations).To(HaveKey(metadata.CRDMetadataAnnotation))
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
			originalSpec := crd.Spec.DeepCopy()

			Eventually(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, crdKey, crd)).To(Succeed())
				crd.Labels["other.example.com/label"] = "preserved"
				crd.Annotations["other.example.com/annotation"] = "preserved"
				g.Expect(env.Client.Update(ctx, crd)).To(Succeed())
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			for _, phase := range []struct {
				name        string
				labels      map[string]string
				annotations map[string]string
			}{
				{
					name:        "add metadata without changing the schema",
					labels:      map[string]string{"example.com/ingest": "true"},
					annotations: map[string]string{"example.com/description": "original"},
				},
				{
					name:        "update metadata without changing the schema",
					labels:      map[string]string{"example.com/ingest": "false"},
					annotations: map[string]string{"example.com/description": "updated"},
				},
				{name: "remove metadata without changing the schema"},
			} {
				By(phase.name)
				Eventually(func(g Gomega, ctx SpecContext) {
					g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)).To(Succeed())
					rgd.Spec.Schema.Metadata = &krov1alpha1.CRDMetadata{Labels: phase.labels, Annotations: phase.annotations}
					g.Expect(env.Client.Update(ctx, rgd)).To(Succeed())
				}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

				Eventually(func(g Gomega, ctx SpecContext) {
					g.Expect(env.Client.Get(ctx, crdKey, crd)).To(Succeed())
					if phase.labels == nil {
						g.Expect(crd.Labels).NotTo(HaveKey("example.com/ingest"))
						g.Expect(crd.Annotations).NotTo(HaveKey("example.com/description"))
					} else {
						g.Expect(crd.Labels).To(HaveKeyWithValue("example.com/ingest", phase.labels["example.com/ingest"]))
						g.Expect(crd.Annotations).To(HaveKeyWithValue("example.com/description", phase.annotations["example.com/description"]))
					}
					g.Expect(crd.Labels).To(HaveKeyWithValue("other.example.com/label", "preserved"))
					g.Expect(crd.Annotations).To(HaveKeyWithValue("other.example.com/annotation", "preserved"))
					g.Expect(crd.Labels).To(HaveKeyWithValue(metadata.OwnedLabel, "true"))
					g.Expect(crd.Labels).To(HaveKeyWithValue(metadata.ResourceGraphDefinitionNameLabel, rgd.Name))
					g.Expect(crd.Spec).To(Equal(*originalSpec))
				}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
			}

			resourceVersion := crd.ResourceVersion
			Consistently(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, crdKey, crd)).To(Succeed())
				g.Expect(crd.ResourceVersion).To(Equal(resourceVersion))
			}, 3*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
		})

		It("should update CRD short names and categories", func(ctx SpecContext) {
			rgd := generator.NewResourceGraphDefinition("test-crd-names",
				generator.WithSchema(
					"TestNames", "v1alpha1",
					map[string]any{
						"field": "string",
					},
					nil,
				),
			)
			rgd.Spec.Schema.ShortNames = []string{"tn", "tname"}
			rgd.Spec.Schema.Categories = []string{"kro", "platform"}

			Expect(env.Client.Create(ctx, rgd)).To(Succeed())

			crd := &apiextensionsv1.CustomResourceDefinition{}
			Eventually(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: "testnames.kro.run"}, crd)).To(Succeed())
				g.Expect(crd.Spec.Names.ShortNames).To(ConsistOf("tn", "tname"))
				g.Expect(crd.Spec.Names.Categories).To(ConsistOf("kro", "platform"))
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			Eventually(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)).To(Succeed())
				rgd.Spec.Schema.ShortNames = []string{"tn2"}
				rgd.Spec.Schema.Categories = []string{"platform"}
				g.Expect(env.Client.Update(ctx, rgd)).To(Succeed())
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			Eventually(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: "testnames.kro.run"}, crd)).To(Succeed())
				g.Expect(crd.Spec.Names.ShortNames).To(ConsistOf("tn2"))
				g.Expect(crd.Spec.Names.Categories).To(ConsistOf("platform"))
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			Eventually(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)).To(Succeed())
				rgd.Spec.Schema.ShortNames = nil
				rgd.Spec.Schema.Categories = nil
				g.Expect(env.Client.Update(ctx, rgd)).To(Succeed())
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			Eventually(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: "testnames.kro.run"}, crd)).To(Succeed())
				g.Expect(crd.Spec.Names.ShortNames).To(BeEmpty())
				g.Expect(crd.Spec.Names.Categories).To(BeEmpty())
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			Expect(env.Client.Delete(ctx, rgd)).To(Succeed())
		})

		It("should delete CRD when ResourceGraphDefinition is deleted", func(ctx SpecContext) {
			// Create ResourceGraphDefinition
			rgd := generator.NewResourceGraphDefinition("test-crd-delete",
				generator.WithSchema(
					"TestDelete", "v1alpha1",
					map[string]any{
						"field1": "string",
					},
					nil,
				),
			)
			Expect(env.Client.Create(ctx, rgd)).To(Succeed())

			// Wait for CRD creation
			crdName := "testdeletes.kro.run"
			Eventually(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: crdName},
					&apiextensionsv1.CustomResourceDefinition{})).To(Succeed())
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Delete ResourceGraphDefinition
			Expect(env.Client.Delete(ctx, rgd)).To(Succeed())

			// Wait for the RGD to be fully gone — this proves the controller
			// processed the deletion, removed its finalizer (which includes
			// issuing the CRD Delete), and the object was garbage collected.
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).To(MatchError(errors.IsNotFound, "rgd should be deleted"))
			}, 20*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Now verify the CRD is also gone. Under heavy parallel CRD churn the
			// apiserver's customresourcecleanup finalizer can lag for tens of
			// seconds; unstick it (this CRD has no custom resources) so the
			// deletion the controller initiated completes promptly.
			unstickTerminatingCRD(ctx, crdName)
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: crdName},
					&apiextensionsv1.CustomResourceDefinition{})
				g.Expect(err).To(MatchError(errors.IsNotFound, "crd should be deleted"))
			}, 20*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
		})
	})

	Context("CRD Ownership Conflicts", func() {
		It("should prevent multiple ResourceGraphDefinitions from managing the same CRD", func(ctx SpecContext) {
			// Create first RGD
			rgd1 := generator.NewResourceGraphDefinition("test-crd-owner-1",
				generator.WithSchema(
					"ConflictTest", "v1alpha1",
					map[string]any{
						"field1": "string",
					},
					nil,
				),
			)
			Expect(env.Client.Create(ctx, rgd1)).To(Succeed())

			// Wait for CRD to be created by RGD1
			crdName := "conflicttests.kro.run"
			crd := &apiextensionsv1.CustomResourceDefinition{}
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: crdName}, crd)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(metadata.IsKROOwned(&crd.ObjectMeta)).To(BeTrue())
				g.Expect(crd.Labels[metadata.ResourceGraphDefinitionNameLabel]).To(Equal("test-crd-owner-1"))
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Create second RGD trying to manage the same CRD
			rgd2 := generator.NewResourceGraphDefinition("test-crd-owner-2",
				generator.WithSchema(
					"ConflictTest", "v1alpha1",
					map[string]any{
						"field1": "string",
						"field2": "integer",
					},
					nil,
				),
			)
			Expect(env.Client.Create(ctx, rgd2)).To(Succeed())

			// Verify RGD2 fails to reconcile due to ownership conflict
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: "test-crd-owner-2"}, rgd2)
				g.Expect(err).ToNot(HaveOccurred())
				// RGD2 should remain in Inactive state due to CRD ownership conflict
				g.Expect(rgd2.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateInactive))
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Cleanup
			Expect(env.Client.Delete(ctx, rgd1)).To(Succeed())
			Expect(env.Client.Delete(ctx, rgd2)).To(Succeed())
		})

		It("should not disrupt first RGD's controller when deleting a conflicting RGD", func(ctx SpecContext) {
			// Create first RGD with a resource
			rgd1 := generator.NewResourceGraphDefinition("test-controller-preserve-1",
				generator.WithSchema(
					"PreserveTest", "v1alpha1",
					map[string]any{
						"name": "string",
					},
					nil,
				),
				generator.WithResource("cm", map[string]any{
					"apiVersion": "v1",
					"kind":       "ConfigMap",
					"metadata": map[string]any{
						"name":      "${schema.metadata.name}-cm",
						"namespace": namespace,
					},
					"data": map[string]any{
						"key": "${schema.spec.name}",
					},
				}, nil, nil),
			)
			Expect(env.Client.Create(ctx, rgd1)).To(Succeed())

			// Wait for RGD1 to be Active
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: "test-controller-preserve-1"}, rgd1)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(rgd1.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))
			}, 20*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Create an instance of RGD1
			instance1 := &unstructured.Unstructured{
				Object: map[string]any{
					"apiVersion": "kro.run/v1alpha1",
					"kind":       "PreserveTest",
					"metadata": map[string]any{
						"name":      "test-instance-1",
						"namespace": namespace,
					},
					"spec": map[string]any{
						"name": "value1",
					},
				},
			}
			Expect(env.Client.Create(ctx, instance1)).To(Succeed())

			// Wait for instance to reconcile and create ConfigMap
			Eventually(func(g Gomega, ctx SpecContext) {
				cm := &corev1.ConfigMap{}
				err := env.Client.Get(ctx, types.NamespacedName{
					Name:      "test-instance-1-cm",
					Namespace: namespace,
				}, cm)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(cm.Data["key"]).To(Equal("value1"))
			}, 20*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Create second RGD with same CRD (will conflict)
			rgd2 := generator.NewResourceGraphDefinition("test-controller-preserve-2",
				generator.WithSchema(
					"PreserveTest", "v1alpha1",
					map[string]any{
						"name": "string",
					},
					nil,
				),
			)
			Expect(env.Client.Create(ctx, rgd2)).To(Succeed())

			// Wait for RGD2 to be Inactive due to conflict
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: "test-controller-preserve-2"}, rgd2)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(rgd2.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateInactive))
			}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Delete RGD2 (the conflicting one)
			Expect(env.Client.Delete(ctx, rgd2)).To(Succeed())

			// Wait for RGD2 to be fully deleted
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: "test-controller-preserve-2"}, rgd2)
				g.Expect(err).To(MatchError(errors.IsNotFound, "rgd2 should be deleted"))
			}, 20*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Verify RGD1 is still Active
			err := env.Client.Get(ctx, types.NamespacedName{Name: "test-controller-preserve-1"}, rgd1)
			Expect(err).ToNot(HaveOccurred())
			Expect(rgd1.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))

			// Create a new instance of RGD1 to verify controller still works
			instance2 := &unstructured.Unstructured{
				Object: map[string]any{
					"apiVersion": "kro.run/v1alpha1",
					"kind":       "PreserveTest",
					"metadata": map[string]any{
						"name":      "test-instance-2",
						"namespace": namespace,
					},
					"spec": map[string]any{
						"name": "value2",
					},
				},
			}
			Expect(env.Client.Create(ctx, instance2)).To(Succeed())

			// Verify the new instance reconciles successfully
			Eventually(func(g Gomega, ctx SpecContext) {
				cm := &corev1.ConfigMap{}
				err := env.Client.Get(ctx, types.NamespacedName{
					Name:      "test-instance-2-cm",
					Namespace: namespace,
				}, cm)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(cm.Data["key"]).To(Equal("value2"))
			}, 20*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Cleanup
			Expect(env.Client.Delete(ctx, instance1)).To(Succeed())
			Expect(env.Client.Delete(ctx, instance2)).To(Succeed())
			Expect(env.Client.Delete(ctx, rgd1)).To(Succeed())
		})
	})

	Context("CRD Breaking Changes", func() {
		It("should block RGD update when schema has breaking changes", func(ctx SpecContext) {
			// Create initial ResourceGraphDefinition with two fields
			rgd := generator.NewResourceGraphDefinition("test-breaking-change",
				generator.WithSchema(
					"BreakingTest", "v1alpha1",
					map[string]any{
						"field1": "string",
						"field2": "integer | default=42",
					},
					nil,
				),
			)
			Expect(env.Client.Create(ctx, rgd)).To(Succeed())

			// Wait for CRD and RGD to become active
			crdName := "breakingtests.kro.run"
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: crdName},
					&apiextensionsv1.CustomResourceDefinition{})
				g.Expect(err).ToNot(HaveOccurred())

				err = env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))
			}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Update RGD with breaking change: remove field2
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).ToNot(HaveOccurred())

				// Remove field2 - this is a breaking change
				rgd.Spec.Schema.Spec = toRawExtension(map[string]any{
					"field1": "string",
				})

				err = env.Client.Update(ctx, rgd)
				g.Expect(err).ToNot(HaveOccurred())
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Verify RGD becomes inactive with breaking change error
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).ToNot(HaveOccurred())

				g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateInactive))

				// Check that the condition mentions breaking changes
				var foundCondition bool
				for _, cond := range rgd.Status.Conditions {
					if cond.Type == "KindReady" &&
						cond.Status == metav1.ConditionFalse {
						g.Expect(cond.Message).ToNot(BeNil())
						g.Expect(*cond.Message).To(ContainSubstring("breaking"))
						foundCondition = true
						break
					}
				}
				g.Expect(foundCondition).To(BeTrue(), "Expected to find KindReady=False condition")
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Now add the allow-breaking-changes annotation and touch spec to trigger reconcile
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).ToNot(HaveOccurred())

				if rgd.Annotations == nil {
					rgd.Annotations = make(map[string]string)
				}
				rgd.Annotations[krov1alpha1.AllowBreakingChangesAnnotation] = "true"

				// Touch spec to trigger reconcile (annotation changes don't increment generation)
				rgd.Spec.Schema.Spec = toRawExtension(map[string]any{
					"field1": "string",
				})

				err = env.Client.Update(ctx, rgd)
				g.Expect(err).ToNot(HaveOccurred())
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Verify RGD becomes active and CRD is updated with breaking change
			crd := &apiextensionsv1.CustomResourceDefinition{}
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))

				err = env.Client.Get(ctx, types.NamespacedName{Name: crdName}, crd)
				g.Expect(err).ToNot(HaveOccurred())

				// Verify field2 was removed from CRD (breaking change applied)
				props := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties
				g.Expect(props["spec"].Properties).ToNot(HaveKey("field2"))
				g.Expect(props["spec"].Properties).To(HaveKey("field1"))
			}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Cleanup
			Expect(env.Client.Delete(ctx, rgd)).To(Succeed())
		})

		It("should allow RGD update when schema changes are non-breaking", func(ctx SpecContext) {
			// Create initial ResourceGraphDefinition
			rgd := generator.NewResourceGraphDefinition("test-nonbreaking-change",
				generator.WithSchema(
					"NonBreakingTest", "v1alpha1",
					map[string]any{
						"field1": "string",
					},
					nil,
				),
			)
			Expect(env.Client.Create(ctx, rgd)).To(Succeed())

			// Wait for RGD to become active
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))
			}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Update RGD with non-breaking change: add optional field2
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).ToNot(HaveOccurred())

				// Add field2 - this is a non-breaking change
				rgd.Spec.Schema.Spec = toRawExtension(map[string]any{
					"field1": "string",
					"field2": "integer | default=42",
				})

				err = env.Client.Update(ctx, rgd)
				g.Expect(err).ToNot(HaveOccurred())
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Verify RGD stays active and CRD is updated
			crd := &apiextensionsv1.CustomResourceDefinition{}
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))

				err = env.Client.Get(ctx, types.NamespacedName{
					Name: "nonbreakingtests.kro.run",
				}, crd)
				g.Expect(err).ToNot(HaveOccurred())

				// Verify new field exists in CRD
				props := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties
				g.Expect(props["spec"].Properties).To(HaveKey("field2"))
				g.Expect(props["spec"].Properties["field2"].Type).To(Equal("integer"))
			}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Update RGD with non-breaking change: change the default value
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).ToNot(HaveOccurred())

				// Add field2 - this is a non-breaking change
				rgd.Spec.Schema.Spec = toRawExtension(map[string]any{
					"field1": "string",
					"field2": "integer | default=52",
				})

				err = env.Client.Update(ctx, rgd)
				g.Expect(err).ToNot(HaveOccurred())
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Verify RGD stays active and CRD is updated
			crd = &apiextensionsv1.CustomResourceDefinition{}
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))

				err = env.Client.Get(ctx, types.NamespacedName{
					Name: "nonbreakingtests.kro.run",
				}, crd)
				g.Expect(err).ToNot(HaveOccurred())

				// Verify new field exists in CRD
				props := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties
				g.Expect(props["spec"].Properties).To(HaveKey("field2"))
				g.Expect(props["spec"].Properties["field2"].Type).To(Equal("integer"))
				g.Expect(props["spec"].Properties["field2"].Default.Raw).To(Equal([]byte("52")))
			}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Cleanup
			Expect(env.Client.Delete(ctx, rgd)).To(Succeed())
		})

		It("should treat validation.spec required=true as a breaking change", func(ctx SpecContext) {
			rgd := generator.NewResourceGraphDefinition("test-spec-validation",
				generator.WithSchema(
					"SpecValidationTest", "v1alpha1",
					map[string]any{
						"name": "string",
						"foo":  "string",
						"bar":  "string",
					},
					nil,
				),
			)
			Expect(env.Client.Create(ctx, rgd)).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(env.Client.Delete(ctx, rgd)).To(Succeed())
			})

			Eventually(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)).To(Succeed())
				g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))
			}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			Eventually(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)).To(Succeed())
				rgd.Spec.Schema.Validation.Spec = `required=true validation="!has(self.foo) || self.bar == 'baz'"`
				g.Expect(env.Client.Update(ctx, rgd)).To(Succeed())
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Requiring spec is a breaking change, so kro blocks it.
			crdName := types.NamespacedName{Name: "specvalidationtests.kro.run"}
			crd := &apiextensionsv1.CustomResourceDefinition{}
			Eventually(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)).To(Succeed())
				g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateInactive))
				g.Expect(env.Client.Get(ctx, crdName, crd)).To(Succeed())
				g.Expect(crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Required).ToNot(ContainElement("spec"))
			}, 20*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// With the allow-breaking-changes annotation, kro applies it.
			Eventually(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)).To(Succeed())
				if rgd.Annotations == nil {
					rgd.Annotations = map[string]string{}
				}
				rgd.Annotations[krov1alpha1.AllowBreakingChangesAnnotation] = "true"
				g.Expect(env.Client.Update(ctx, rgd)).To(Succeed())
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			Eventually(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, crdName, crd)).To(Succeed())
				root := crd.Spec.Versions[0].Schema.OpenAPIV3Schema
				g.Expect(root.Required).To(ContainElement("spec"))
				g.Expect(root.Properties["spec"].XValidations).To(HaveLen(1))
			}, 20*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			newInstance := func(name string, spec map[string]any) *unstructured.Unstructured {
				instance := &unstructured.Unstructured{Object: map[string]any{
					"apiVersion": "kro.run/v1alpha1",
					"kind":       "SpecValidationTest",
					"metadata": map[string]any{
						"name":      name,
						"namespace": namespace,
					},
				}}
				if spec != nil {
					instance.Object["spec"] = spec
				}
				return instance
			}

			// Instances without spec, or breaking the rule, are rejected.
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Create(ctx, newInstance("missing-spec", nil))
				g.Expect(errors.IsInvalid(err)).To(BeTrue(), "expected an invalid error, got %v", err)
				g.Expect(err.Error()).To(ContainSubstring("spec: Required value"))
			}, 20*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			err := env.Client.Create(ctx, newInstance("broken-rule", map[string]any{"foo": "x", "bar": "nope"}))
			Expect(errors.IsInvalid(err)).To(BeTrue(), "expected an invalid error, got %v", err)

			valid := newInstance("valid", map[string]any{"name": "valid", "foo": "x", "bar": "baz"})
			Expect(env.Client.Create(ctx, valid)).To(Succeed())
			Expect(env.Client.Delete(ctx, valid)).To(Succeed())
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: valid.GetName(), Namespace: namespace}, valid)
				g.Expect(err).To(MatchError(errors.IsNotFound, "instance should be deleted"))
			}, 20*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
		})

		It("should reject instances without spec when all spec fields have defaults", func(ctx SpecContext) {
			// All fields are optional and have defaults, so kro would normally
			// give spec a default of {} and the API server would fill it in.
			rgd := generator.NewResourceGraphDefinition("test-spec-required-defaults",
				generator.WithSchema(
					"SpecRequiredDefaultsTest", "v1alpha1",
					map[string]any{
						"replicas": "integer | default=1",
					},
					nil,
				),
			)
			rgd.Spec.Schema.Validation.Spec = "required=true"
			Expect(env.Client.Create(ctx, rgd)).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(env.Client.Delete(ctx, rgd)).To(Succeed())
			})

			Eventually(func(g Gomega, ctx SpecContext) {
				g.Expect(env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)).To(Succeed())
				g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))
			}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			newInstance := func(name string, spec map[string]any) *unstructured.Unstructured {
				instance := &unstructured.Unstructured{Object: map[string]any{
					"apiVersion": "kro.run/v1alpha1",
					"kind":       "SpecRequiredDefaultsTest",
					"metadata": map[string]any{
						"name":      name,
						"namespace": namespace,
					},
				}}
				if spec != nil {
					instance.Object["spec"] = spec
				}
				return instance
			}

			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Create(ctx, newInstance("missing-spec", nil))
				g.Expect(errors.IsInvalid(err)).To(BeTrue(), "expected an invalid error, got %v", err)
				g.Expect(err.Error()).To(ContainSubstring("spec: Required value"))
			}, 20*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// An empty spec is accepted and its field defaults are still applied.
			empty := newInstance("empty-spec", map[string]any{})
			Expect(env.Client.Create(ctx, empty)).To(Succeed())
			replicas, found, err := unstructured.NestedInt64(empty.Object, "spec", "replicas")
			Expect(err).ToNot(HaveOccurred())
			Expect(found).To(BeTrue())
			Expect(replicas).To(BeEquivalentTo(1))

			Expect(env.Client.Delete(ctx, empty)).To(Succeed())
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: empty.GetName(), Namespace: namespace}, empty)
				g.Expect(err).To(MatchError(errors.IsNotFound, "instance should be deleted"))
			}, 20*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())
		})

		It("should update CRD when minimum/maximum markers are removed", func(ctx SpecContext) {
			rgd := generator.NewResourceGraphDefinition("test-constraint-removal",
				generator.WithSchema(
					"ConstraintRemoval", "v1alpha1",
					map[string]any{
						"replicas": "integer | default=3 minimum=1 maximum=10",
					},
					nil,
				),
			)
			Expect(env.Client.Create(ctx, rgd)).To(Succeed())

			// Wait for RGD to become active and CRD to have constraints
			crd := &apiextensionsv1.CustomResourceDefinition{}
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))

				err = env.Client.Get(ctx, types.NamespacedName{
					Name: "constraintremovals.kro.run",
				}, crd)
				g.Expect(err).ToNot(HaveOccurred())

				props := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties
				g.Expect(props["spec"].Properties["replicas"].Minimum).ToNot(BeNil())
				g.Expect(*props["spec"].Properties["replicas"].Minimum).To(Equal(1.0))
				g.Expect(props["spec"].Properties["replicas"].Maximum).ToNot(BeNil())
				g.Expect(*props["spec"].Properties["replicas"].Maximum).To(Equal(10.0))
			}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Remove minimum and maximum markers
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).ToNot(HaveOccurred())

				rgd.Spec.Schema.Spec = toRawExtension(map[string]any{
					"replicas": "integer | default=3",
				})

				err = env.Client.Update(ctx, rgd)
				g.Expect(err).ToNot(HaveOccurred())
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Verify CRD constraints are removed
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))

				err = env.Client.Get(ctx, types.NamespacedName{
					Name: "constraintremovals.kro.run",
				}, crd)
				g.Expect(err).ToNot(HaveOccurred())

				props := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties
				g.Expect(props["spec"].Properties["replicas"].Minimum).To(BeNil())
				g.Expect(props["spec"].Properties["replicas"].Maximum).To(BeNil())
			}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Cleanup
			Expect(env.Client.Delete(ctx, rgd)).To(Succeed())
		})
	})

	Context("CRD Watch Reconciliation", func() {
		It("should reconcile the ResourceGraphDefinition back when CRD is manually modified", func(ctx SpecContext) {
			rgdName := "test-crd-watch"
			rgd := generator.NewResourceGraphDefinition(rgdName,
				generator.WithSchema(
					"TestWatch", "v1alpha1",
					map[string]any{
						"field1": "string",
						"field2": "integer | default=42",
					},
					nil,
				),
			)

			Expect(env.Client.Create(ctx, rgd)).To(Succeed())

			// wait for CRD to be created and verify its initial state
			crdName := "testwatches.kro.run"
			crd := &apiextensionsv1.CustomResourceDefinition{}
			var originalCRDVersion string

			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{
					Name: crdName,
				}, crd)
				g.Expect(err).ToNot(HaveOccurred())

				g.Expect(metadata.IsKROOwned(&crd.ObjectMeta)).To(BeTrue())
				g.Expect(crd.Labels[metadata.ResourceGraphDefinitionNameLabel]).To(Equal(rgdName))

				// store the original schema for later comparison
				originalSchema := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties
				g.Expect(originalSchema["field1"].Type).To(Equal("string"))
				g.Expect(originalSchema["field2"].Type).To(Equal("integer"))
				g.Expect(originalSchema["field2"].Default.Raw).To(Equal([]byte("42")))

				// store the original resource version
				originalCRDVersion = crd.ResourceVersion
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Manually modify the CRD to simulate external modification
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{
					Name: crdName,
				}, crd)
				g.Expect(err).ToNot(HaveOccurred())

				// modify the schema (removing field2)
				delete(crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties, "field2")

				err = env.Client.Update(ctx, crd)
				g.Expect(err).ToNot(HaveOccurred())
			}, 10*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// verify that the ResourceGraphDefinition controller reconciles the CRD
			// back to its original state
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{
					Name: crdName,
				}, crd)
				g.Expect(err).ToNot(HaveOccurred())

				// expect resource version to be different (indicating an update)
				g.Expect(crd.ResourceVersion).NotTo(Equal(originalCRDVersion))

				schemaProps := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties
				g.Expect(schemaProps["field1"].Type).To(Equal("string"))
				g.Expect(schemaProps["field2"].Type).To(Equal("integer")) // Should be restored
				g.Expect(schemaProps["field2"].Default.Raw).To(Equal([]byte("42")))
			}, 20*time.Second, 2*time.Second).WithContext(ctx).Should(Succeed())

			Expect(env.Client.Delete(ctx, rgd)).To(Succeed())
		})

		It("should detect externally deleted CRD and recreate it", func(ctx SpecContext) {
			rgdName := "test-crd-ext-deletion"
			rgd := generator.NewResourceGraphDefinition(rgdName,
				generator.WithSchema(
					"TestExtDeletion", "v1alpha1",
					map[string]any{
						"field1": "string",
						"field2": "integer | default=42",
					},
					nil,
				),
				generator.WithResource("res1", map[string]any{
					"apiVersion": "v1",
					"kind":       "ConfigMap",
					"metadata": map[string]any{
						"name": "${schema.spec.field1}",
					},
					"data": map[string]any{
						"key":  "value",
						"key2": "${string(schema.spec.field2)}",
					},
				}, nil, nil),
			)

			Expect(env.Client.Create(ctx, rgd)).To(Succeed())

			// Wait for RGD to become Active and CRD to be created
			crdName := "testextdeletions.kro.run"
			crd := &apiextensionsv1.CustomResourceDefinition{}
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))

				err = env.Client.Get(ctx, types.NamespacedName{Name: crdName}, crd)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(metadata.IsKROOwned(&crd.ObjectMeta)).To(BeTrue())
				g.Expect(crd.Labels[metadata.ResourceGraphDefinitionNameLabel]).To(Equal(rgdName))
			}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			// Record the original CRD UID so we can verify it gets recreated
			// (not just the old one surviving deletion).
			originalUID := crd.UID

			// Externally delete the managed CRD to simulate an out-of-band deletion.
			Expect(env.Client.Delete(ctx, crd)).To(Succeed())

			// Complete the (externally initiated) deletion promptly so the
			// controller can recreate the CRD; under parallel churn the apiserver
			// cleanup finalizer can otherwise leave it Terminating for tens of
			// seconds. This CRD has no custom resources.
			unstickTerminatingCRD(ctx, crdName)

			// The controller's CRD metadata watch should detect the deletion event and
			// trigger a reconciliation of the owning RGD, which calls crdManager.Ensure()
			// to recreate the CRD.
			//
			// The old CRD may linger briefly with a customresourcecleanup finalizer
			// while the apiserver garbage-collects stored CR data; skip polls where
			// the old UID is still present with a deletionTimestamp.
			recreatedCRD := &apiextensionsv1.CustomResourceDefinition{}
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: crdName}, recreatedCRD)
				g.Expect(err).ToNot(HaveOccurred())

				g.Expect(
					recreatedCRD.UID != originalUID ||
						recreatedCRD.DeletionTimestamp != nil,
				).To(BeTrue(), "old CRD still present without deletionTimestamp — waiting for new CRD")
				g.Expect(recreatedCRD.UID).ToNot(Equal(originalUID),
					"old CRD still terminating (customresourcecleanup finalizer)")

				g.Expect(metadata.IsKROOwned(&recreatedCRD.ObjectMeta)).To(BeTrue())
				g.Expect(recreatedCRD.Labels[metadata.ResourceGraphDefinitionNameLabel]).To(Equal(rgdName))

				schemaProps := recreatedCRD.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties
				g.Expect(schemaProps["field1"].Type).To(Equal("string"))
				g.Expect(schemaProps["field2"].Type).To(Equal("integer"))
				g.Expect(schemaProps["field2"].Default.Raw).To(Equal([]byte("42")))
			}, 30*time.Second, 2*time.Second).WithContext(ctx).Should(Succeed())

			// Verify the RGD recovers to Active state after CRD recreation
			Eventually(func(g Gomega, ctx SpecContext) {
				err := env.Client.Get(ctx, types.NamespacedName{Name: rgd.Name}, rgd)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(rgd.Status.State).To(Equal(krov1alpha1.ResourceGraphDefinitionStateActive))
			}, 30*time.Second, 250*time.Millisecond).WithContext(ctx).Should(Succeed())

			Expect(env.Client.Delete(ctx, rgd)).To(Succeed())
		})
	})
})
