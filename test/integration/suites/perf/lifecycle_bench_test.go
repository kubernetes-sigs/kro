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

package perf_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	runtimemetrics "runtime/metrics"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	krov1alpha1 "github.com/kubernetes-sigs/kro/api/v1alpha1"
	ctrlinstance "github.com/kubernetes-sigs/kro/pkg/controller/instance"
	"github.com/kubernetes-sigs/kro/pkg/features"
	"github.com/kubernetes-sigs/kro/pkg/metadata"
	"github.com/kubernetes-sigs/kro/pkg/metrics"
	"github.com/kubernetes-sigs/kro/pkg/testutil/environment"
)

const (
	objectCount            = 500
	rgds                   = 50
	configMapCount         = 3
	defaultRequeueDuration = 500 * time.Millisecond
	rolloutPrefix          = "v2-"

	phaseTimeout  = 10 * time.Minute
	phasePollTime = 20 * time.Millisecond
	runLabel      = "perf-run"
)

var (
	rgdGVR   = krov1alpha1.GroupVersion.WithResource("resourcegraphdefinitions")
	graphGVR = krov1alpha1.GroupVersion.WithResource("graphs")

	setupOnce sync.Once
	env       *environment.Environment
	// The benchmark's own, unthrottled, client.
	objects dynamic.Interface
	// The metrics of kro go to a registry of its own, those of controller-runtime
	// and of the process to the default one.
	registry = prometheus.NewRegistry()
	gathered = prometheus.Gatherers{registry, ctrlmetrics.Registry}
)

// TestMain follows the same structure patch_envtest_test.go. It stops envtest after the
// lazy runners are both done.
func TestMain(m *testing.M) {
	code := m.Run()
	if env != nil {
		_ = env.Stop()
	}
	os.Exit(code)
}

// BenchmarkInstances runs the lifecycle of instances that are spread evenly over
// RGDs, which are created before and deleted after.
func BenchmarkInstances(b *testing.B) {
	b.Run(fmt.Sprintf("RGDs=%d/N=%d", rgds, objectCount), func(b *testing.B) {
		setup(b)
		totals := map[string]float64{}
		for b.Loop() {
			r := start(b)
			definitions := []cache.Store{r.watch(r.ctx, rgdGVR)}
			totals["rgd-create-sec/op"] += await(b, "create rgds", definitions, rgds, func(obj *unstructured.Unstructured) bool {
				state, _, _ := unstructured.NestedString(obj.Object, "status", "state")
				return state == string(krov1alpha1.ResourceGraphDefinitionStateActive)
			}, each(rgds, func(i int) error {
				return env.Client.Create(r.ctx, r.rgd(i, ""))
			}))

			// Their CRDs go away with the RGDs, so these informers stop before that.
			watching, stop := context.WithCancel(r.ctx)
			resources := make([]dynamic.ResourceInterface, rgds)
			instances := make([]cache.Store, rgds)
			for i := range resources {
				gvr := krov1alpha1.GroupVersion.WithResource(metadata.ResolvePlural(r.kind(i), ""))
				instances[i] = r.watch(watching, gvr)
				resources[i] = objects.Resource(gvr).Namespace(r.namespace)
			}
			r.lifecycle(workload{
				unit:       "instance",
				watched:    instances,
				reconciles: instanceReconciles,
				resource:   func(i int) dynamic.ResourceInterface { return resources[i%rgds] },
				object: func(i int, value string) *unstructured.Unstructured {
					return r.object(r.kind(i%rgds), name(i), map[string]any{"value": value})
				},
				settled: func(obj *unstructured.Unstructured, value string) bool {
					state, _, _ := unstructured.NestedString(obj.Object, "status", "state")
					got, _, _ := unstructured.NestedString(obj.Object, "status", "value")
					return state == string(krov1alpha1.InstanceStateActive) && got == strings.Join(slices.Repeat([]string{value}, configMapCount), "+")
				},
				rollout: each(rgds, func(i int) error {
					return env.Client.Patch(r.ctx, r.rgd(i, rolloutPrefix), client.MergeFrom(r.rgd(i, "")))
				}),
			}, totals)
			stop()

			await(b, "delete rgds", definitions, 0, nil, each(rgds, func(i int) error {
				return env.Client.Delete(r.ctx, r.rgd(i, ""))
			}))
			r.stop()
		}
		write(b, totals)
	})
}

// BenchmarkGraphs runs the lifecycle of Graphs.
func BenchmarkGraphs(b *testing.B) {
	b.Run(fmt.Sprintf("N=%d", objectCount), func(b *testing.B) {
		setup(b)
		totals := map[string]float64{}
		for b.Loop() {
			r := start(b)
			watched := []cache.Store{r.watch(r.ctx, graphGVR)}
			graphs := objects.Resource(graphGVR).Namespace(r.namespace)
			r.lifecycle(workload{
				unit:       "graph",
				watched:    watched,
				reconciles: graphReconciles,
				resource:   func(int) dynamic.ResourceInterface { return graphs },
				object:     r.graph,
				settled: func(obj *unstructured.Unstructured, value string) bool {
					// Ready alone can be the Ready of the spec before the update.
					return graphValue(obj) == value && isReady(obj)
				},
			}, totals)
			r.stop()
		}
		write(b, totals)
	})
}

// run is one iteration of a benchmark. With a unique set for amespace, label and informers.
type run struct {
	b         *testing.B
	id        string
	namespace string
	ctx       context.Context
	stop      context.CancelFunc
}

// workload is the kind of object a lifecycle runs on.
type workload struct {
	// unit of the metrics per object: reconciles/instance, requests/graph.
	unit string
	// watched are the caches that hold the objects.
	watched []cache.Store
	// reconciles reads what the controller of the objects did so far: its
	// reconciles, their seconds and their errors.
	reconciles func(b *testing.B) (n, seconds, errors float64)
	resource   func(i int) dynamic.ResourceInterface
	object     func(i int, value string) *unstructured.Unstructured
	// settled is whether the controller is done with an object that has this value.
	settled func(obj *unstructured.Unstructured, value string) bool
	// rollout changes the definition of the objects, if they have one: their
	// value gets the rollout prefix.
	rollout func() error
}

// usage is what the controller and the process consumed so far.
type usage struct {
	reconciles, reconcileSeconds, errors, requests, cpuSeconds, celSeconds float64
}

// watch caches the objects of this run. A phase polls that cache, not the API
// server that the controllers are measured against.
func (r *run) watch(ctx context.Context, gvr schema.GroupVersionResource) cache.Store {
	r.b.Helper()
	informer := dynamicinformer.NewFilteredDynamicInformer(objects, gvr, metav1.NamespaceAll, 0, cache.Indexers{},
		func(options *metav1.ListOptions) { options.LabelSelector = runLabel + "=" + r.id },
	).Informer()
	go informer.Run(ctx.Done())
	// Bounded: a resource that the base does not serve never syncs.
	syncing, cancel := context.WithTimeout(ctx, phaseTimeout)
	defer cancel()
	if !cache.WaitForCacheSync(syncing.Done(), informer.HasSynced) {
		r.b.Fatalf("informer for %s did not sync", gvr.Resource)
	}
	return informer.GetStore()
}

// kind is the kind of the i-th RGD: unique per run, as CRDs outlive their RGD a little.
func (r *run) kind(i int) string {
	return fmt.Sprintf("Perf%s%d", r.id, i)
}

// rgd defines instances that manage the bundle. The prefix goes before their value.
func (r *run) rgd(i int, prefix string) *unstructured.Unstructured {
	rgd := r.object("ResourceGraphDefinition", fmt.Sprintf("perf-%s-%d", r.id, i), map[string]any{
		"schema": map[string]any{
			"kind":       r.kind(i),
			"apiVersion": "v1alpha1",
			"spec": map[string]any{
				"value":  "string",
				"tier":   "string | default=standard",
				"shards": fmt.Sprintf("integer | default=%d", configMapCount),
				"debug":  "boolean | default=false",
			},
			"status": map[string]any{"value": "${last.data.value}"},
		},
		"resources": bundle("schema.spec", "${schema.metadata.name}", "${schema.metadata.namespace}", prefix),
	})
	rgd.SetNamespace("")
	return rgd
}

// graph manages the bundle as a Graph: its inputs are a node, not a spec.
func (r *run) graph(i int, value string) *unstructured.Unstructured {
	input := map[string]any{"id": "input", "def": map[string]any{
		"value": value, "tier": "standard", "shards": int64(configMapCount), "debug": false,
	}}
	return r.object("Graph", name(i), map[string]any{
		"nodes": append([]any{input}, bundle("input", name(i), r.namespace, "")...),
	})
}

func (r *run) object(kind, name string, spec map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": krov1alpha1.GroupVersion.String(),
		"kind":       kind,
		"metadata": map[string]any{
			"name":      name,
			"namespace": r.namespace,
			"labels":    map[string]any{runLabel: r.id},
		},
		"spec": spec,
	}}
}

// lifecycle goes through the phases for a single workload, which represents a kind
// of object (instances or Graphs).
func (r *run) lifecycle(w workload, totals map[string]float64) {
	r.b.Helper()
	before, heap := w.usage(r.b), liveHeap()
	settled := func(value string) func(*unstructured.Unstructured) bool {
		return func(obj *unstructured.Unstructured) bool { return w.settled(obj, value) }
	}
	// A phase ends when its objects are completely done. The controller reconciles them once
	// more after that (outlined in isControllerDoneReconciling). That is the tail end count.
	phase := func(name string, want int, matches func(*unstructured.Unstructured) bool, change func() error) {
		totals[name+"-sec/op"] += await(r.b, name, w.watched, want, matches, change)
		totals["tail-sec/op"] += r.isControllerDoneReconciling(w)
	}

	phase("create", objectCount, settled("one"), each(objectCount, func(i int) error {
		_, err := w.resource(i).Create(r.ctx, w.object(i, "one"), metav1.CreateOptions{})
		return err
	}))
	totals["heap-bytes/"+w.unit] += (liveHeap() - heap) / objectCount

	phase("update", objectCount, settled("two"), each(objectCount, func(i int) error {
		patch, err := json.Marshal(map[string]any{"spec": w.object(i, "two").Object["spec"]})
		if err != nil {
			return err
		}
		_, err = w.resource(i).Patch(r.ctx, name(i), types.MergePatchType, patch, metav1.PatchOptions{})
		return err
	}))
	if w.rollout != nil {
		phase("rollout", objectCount, settled(rolloutPrefix+"two"), w.rollout)
	}
	phase("delete", 0, nil, each(objectCount, func(i int) error {
		return w.resource(i).Delete(r.ctx, name(i), metav1.DeleteOptions{})
	}))

	after := w.usage(r.b)
	reconciles := after.reconciles - before.reconciles
	if reconciles == 0 {
		r.b.Fatalf("no reconciles counted for the %s controller", w.unit)
	}
	totals["reconciles/"+w.unit] += reconciles / objectCount
	totals["sec/reconcile"] += (after.reconcileSeconds - before.reconcileSeconds) / reconciles
	totals["reconcile-errors/op"] += after.errors - before.errors
	totals["requests/"+w.unit] += (after.requests - before.requests) / objectCount
	totals["cpu-sec/op"] += after.cpuSeconds - before.cpuSeconds
	totals["cel-sec/op"] += after.celSeconds - before.celSeconds
}

// isControllerDoneReconciling waits until the controller finished reconciling. This is needed because the
// controller, once a phase is done, does another reconcile: the SSA writes of the first one come
// back to kro as watch events and trigger it. That has no change, so no further events follow.
// If we do something before it finishes, the counted time goes into the wrong bucket.
// Basically: is the controller done yet?
// Note: once kro no longer reconciles on the events of its own writes, this
// wait should be close to zero: tail-sec/op will show that.
func (r *run) isControllerDoneReconciling(w workload) float64 {
	r.b.Helper()
	start, last := time.Now(), time.Now()
	reconciles, _, _ := w.reconciles(r.b)
	gomega.NewWithT(r.b).Eventually(func() time.Duration {
		if now, _, _ := w.reconciles(r.b); now != reconciles {
			reconciles, last = now, time.Now()
		}
		return time.Since(last)
	}, phaseTimeout, 100*time.Millisecond).Should(gomega.BeNumerically(">=", time.Second),
		"the controller still reconciles")
	return last.Sub(start).Seconds()
}

func (w workload) usage(b *testing.B) usage {
	b.Helper()
	u := usage{}
	u.reconciles, u.reconcileSeconds, u.errors = w.reconciles(b)
	u.requests, _ = read(b, "rest_client_request_duration_seconds", "", "")
	u.cpuSeconds, _ = read(b, "process_cpu_seconds_total", "", "")
	_, u.celSeconds = read(b, "cel_expr_eval_duration_seconds", "", "")
	return u
}

// setup starts envtest and the controllers once, and only when a benchmark runs.
func setup(b *testing.B) {
	b.Helper()
	setupOnce.Do(func() {
		metrics.Register(registry)
		// Off by default: without it the Graph controller does not start.
		if err := features.FeatureGate.Set("GraphKind=true"); err != nil {
			b.Fatalf("enabling the GraphKind feature gate: %v", err)
		}

		var err error
		env, err = environment.New(context.Background(), environment.ControllerConfig{
			AllowCRDDeletion: true,
			ReconcileConfig:  ctrlinstance.ReconcileConfig{DefaultRequeueDuration: defaultRequeueDuration},
		})
		if err != nil {
			b.Fatalf("starting environment: %v", err)
		}

		cfg := rest.CopyConfig(env.ClientSet.RESTConfig())
		cfg.QPS = -1
		objects, err = dynamic.NewForConfig(cfg)
		if err != nil {
			b.Fatalf("creating client: %v", err)
		}
	})
	if objects == nil {
		b.Fatal("environment setup failed in an earlier benchmark")
	}
}

func start(b *testing.B) *run {
	b.Helper()
	id := rand.String(8)
	ctx, stop := context.WithCancel(env.Context())
	r := &run{b: b, id: id, namespace: "perf-" + id, ctx: ctx, stop: stop}

	// clean up the informers
	b.Cleanup(stop)
	ns := &corev1.Namespace{Name: r.namespace}
	if err := env.Client.Create(ctx, ns); err != nil {
		b.Fatalf("creating namespace: %v", err)
	}
	return r
}

// bundle is nine resources of four kinds, in the form that Graph nodes and RGD
// resources share. They read value, tier, shards and debug at the CEL path in.
func bundle(in, name, namespace, prefix string) []any {
	meta := func(suffix string) map[string]any {
		return map[string]any{"name": name + "-" + suffix, "namespace": namespace}
	}
	configMap := func(suffix string, data map[string]any) map[string]any {
		return map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": meta(suffix), "data": data}
	}
	return []any{
		map[string]any{"id": "config", "template": configMap("config", map[string]any{
			"value":  fmt.Sprintf("${'%s' + %s.value}", prefix, in),
			"cpu":    fmt.Sprintf("${%s.tier == 'premium' ? '500m' : '100m'}", in),
			"shards": fmt.Sprintf("${string(%s.shards)}", in),
		})},
		map[string]any{"id": "account", "template": map[string]any{
			"apiVersion": "v1", "kind": "ServiceAccount", "metadata": meta("account"),
			"automountServiceAccountToken": fmt.Sprintf("${%s.tier == 'premium'}", in),
		}},
		map[string]any{"id": "role", "template": map[string]any{
			"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role", "metadata": meta("role"),
			"rules": []any{map[string]any{
				"apiGroups":     []any{""},
				"resources":     []any{"configmaps"},
				"resourceNames": []any{"${config.metadata.name}"},
				"verbs":         []any{"get", "watch"},
			}},
		}},
		map[string]any{"id": "binding", "template": map[string]any{
			"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding", "metadata": meta("binding"),
			"subjects": []any{map[string]any{
				"kind": "ServiceAccount", "name": "${account.metadata.name}", "namespace": namespace,
			}},
			"roleRef": map[string]any{
				"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": "${role.metadata.name}",
			},
		}},
		map[string]any{
			"id":      "shards",
			"forEach": []any{map[string]any{"shard": fmt.Sprintf("${lists.range(%s.shards)}", in)}},
			"template": configMap("shard-${string(shard)}", map[string]any{
				"value": "${config.data.value}",
				"index": "${string(shard)}",
				// Only the API server knows it: the shards wait for the account to exist.
				"account": "${account.metadata.uid}",
			}),
		},
		map[string]any{
			"id":        "summary",
			"readyWhen": []any{"${summary.data.value != ''}"},
			"template": configMap("summary", map[string]any{
				"value": "${shards.map(s, s.data.value).join('+')}",
				"count": "${string(size(shards))}",
			}),
		},
		map[string]any{
			"id":          "debug",
			"includeWhen": []any{fmt.Sprintf("${%s.debug}", in)},
			"template":    configMap("debug", map[string]any{"value": "${summary.data.value}"}),
		},
		map[string]any{"id": "last", "template": configMap("last", map[string]any{
			"value":   "${summary.data.value}",
			"binding": "${binding.metadata.name}",
		})},
	}
}

func name(i int) string {
	return fmt.Sprintf("app-%d", i)
}

// graphValue is the value in the inputs of a Graph.
func graphValue(obj *unstructured.Unstructured) string {
	// Without a copy, here and in isReady: a phase polls this for every object.
	field, _, _ := unstructured.NestedFieldNoCopy(obj.Object, "spec", "nodes")
	nodes, _ := field.([]any)
	if len(nodes) == 0 {
		return ""
	}
	input, _ := nodes[0].(map[string]any)
	value, _, _ := unstructured.NestedString(input, "def", "value")
	return value
}

// isReady is whether the Ready condition is true for the current generation.
func isReady(obj *unstructured.Unstructured) bool {
	field, _, _ := unstructured.NestedFieldNoCopy(obj.Object, "status", "conditions")
	conditions, _ := field.([]any)
	for _, condition := range conditions {
		c, _ := condition.(map[string]any)
		if c["type"] == string(krov1alpha1.GraphConditionTypeReady) {
			generation, _ := c["observedGeneration"].(int64)
			return c["status"] == string(metav1.ConditionTrue) && generation == obj.GetGeneration()
		}
	}
	return false
}

// liveHeap is the heap that the collection it forces marked as live.
func liveHeap() float64 {
	runtime.GC()
	sample := []runtimemetrics.Sample{{Name: "/gc/heap/live:bytes"}}
	runtimemetrics.Read(sample)
	return float64(sample[0].Value.Uint64())
}

// each is a change that runs for each of n objects, 50 at a time.
func each(n int, change func(i int) error) func() error {
	return func() error {
		var g errgroup.Group
		g.SetLimit(50)
		for i := range n {
			g.Go(func() error { return change(i) })
		}
		return g.Wait()
	}
}

// await makes a change and returns the seconds until exactly want of the
// watched objects match. Without matches every object counts: for a deletion.
func await(
	b *testing.B, name string, watched []cache.Store, want int,
	matches func(obj *unstructured.Unstructured) bool,
	change func() error,
) float64 {
	b.Helper()
	start := time.Now()
	if err := change(); err != nil {
		b.Fatalf("%s: %v", name, err)
	}
	gomega.NewWithT(b).Eventually(func() int {
		n := 0
		for _, store := range watched {
			for _, obj := range store.List() {
				if u, ok := obj.(*unstructured.Unstructured); ok && (matches == nil || matches(u)) {
					n++
				}
			}
		}
		return n
	}, phaseTimeout, phasePollTime).Should(gomega.Equal(want), name)
	return time.Since(start).Seconds()
}

// write reports each custom metric as its mean over the iterations of a benchmark.
func write(b *testing.B, totals map[string]float64) {
	for unit, total := range totals {
		b.ReportMetric(total/float64(b.N), unit)
	}
}

// instanceReconciles reads the families that kro keeps for the instance controller.
func instanceReconciles(b *testing.B) (n, seconds, errors float64) {
	b.Helper()
	n, seconds = read(b, "instance_reconcile_duration_seconds", "", "")
	errors, _ = read(b, "instance_reconcile_errors_total", "", "")
	return n, seconds, errors
}

// graphReconciles reads the Graph controller's series in the families that all
// controller-runtime controllers share.
func graphReconciles(b *testing.B) (n, seconds, errors float64) {
	b.Helper()
	n, seconds = read(b, "controller_runtime_reconcile_time_seconds", "controller", "graph")
	errors, _ = read(b, "controller_runtime_reconcile_errors_total", "controller", "graph")
	return n, seconds, errors
}

// read sums a metric family over its series, or over those with the given label
// when one is set: the value of a counter, the samples and their sum of a histogram.
func read(b *testing.B, family, label, value string) (n, sum float64) {
	b.Helper()
	families, err := gathered.Gather()
	if err != nil {
		b.Fatalf("gathering metrics: %v", err)
	}
	for _, f := range families {
		if f.GetName() != family {
			continue
		}
		for _, m := range f.GetMetric() {
			matches := label == ""
			for _, l := range m.GetLabel() {
				matches = matches || (l.GetName() == label && l.GetValue() == value)
			}
			if matches {
				n += m.GetCounter().GetValue() + float64(m.GetHistogram().GetSampleCount())
				sum += m.GetHistogram().GetSampleSum()
			}
		}
	}
	return n, sum
}
