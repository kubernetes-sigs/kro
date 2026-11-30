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

package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/klog/v2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	internalv1alpha1 "github.com/kubernetes-sigs/kro/api/internal.kro.run/v1alpha1"
	xv1alpha1 "github.com/kubernetes-sigs/kro/api/v1alpha1"
	kroclient "github.com/kubernetes-sigs/kro/pkg/client"
	graphrevisionctrl "github.com/kubernetes-sigs/kro/pkg/controller/graphrevision"
	resourcegraphdefinitionctrl "github.com/kubernetes-sigs/kro/pkg/controller/resourcegraphdefinition"
	"github.com/kubernetes-sigs/kro/pkg/dynamiccontroller"
	"github.com/kubernetes-sigs/kro/pkg/features"
	"github.com/kubernetes-sigs/kro/pkg/graph"
	"github.com/kubernetes-sigs/kro/pkg/graph/revisions"
	"github.com/kubernetes-sigs/kro/pkg/graphengine/compiler"
	"github.com/kubernetes-sigs/kro/pkg/metrics"
	// +kubebuilder:scaffold:imports
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))

	utilruntime.Must(internalv1alpha1.AddToScheme(scheme))
	utilruntime.Must(xv1alpha1.AddToScheme(scheme))
	utilruntime.Must(extv1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

func main() {
	metrics.Register(ctrlmetrics.Registry)

	var (
		metricsAddr                                 string
		enableLeaderElection                        bool
		enableControllerWarmup                      bool
		leaderElectionNamespace                     string
		probeAddr                                   string
		pprofAddr                                   string
		allowCRDDeletion                            bool
		graphRevisionConcurrentReconciles           int
		resourceGraphDefinitionConcurrentReconciles int
		dynamicControllerConcurrentReconciles       int
		graphConcurrentReconciles                   int
		// dynamic controller rate limiter parameters
		minRetryDelay time.Duration
		maxRetryDelay time.Duration
		rateLimit     int
		burstLimit    int
		// reconciler parameters
		instanceRequeueInterval time.Duration
		resyncPeriod            int
		watchSyncTimeout        time.Duration
		queueMaxRetries         int
		gracefulShutdownTimeout time.Duration
		// var dynamicControllerDefaultResyncPeriod int
		qps                           float64
		burst                         int
		rgdMaxCollectionSize          int
		rgdMaxCollectionDimensionSize int
		rgdMaxGraphRevisions          int
		applyConcurrency              int
		celCostLimit                  uint64
		rgdProgressRequeueDelay       time.Duration
		rgdStorageMigrationTimeout    time.Duration
		leaderElectionLeaseDuration   time.Duration
		leaderElectionRenewDeadline   time.Duration
		leaderElectionRetryPeriod     time.Duration
		featureGatesFlag              string
		controllerNamespace           string
		controllerServiceAccount      string
	)

	flag.StringVar(&metricsAddr, "metrics-bind-address", ":8078", "The address the metric endpoint binds to.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8079", "The address the probe endpoint binds to.")
	flag.StringVar(
		&pprofAddr,
		"pprof-bind-address",
		":6060",
		"The address the pprof endpoint binds to (only used in debug builds).",
	)
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.BoolVar(&enableControllerWarmup, "enable-controller-warmup", false,
		"Enable controller warmup to start controller sources (watches/informers) before "+
			"leader election is won. This pre-populates caches and improves leader failover time. "+
			"Requires --leader-elect to be set.")
	flag.StringVar(&leaderElectionNamespace, "leader-election-namespace", "",
		"Specific namespace that the controller will utilize to manage the coordination.k8s.io/lease object for"+
			"leader election. By default it will try to use the namespace of the service account mounted"+
			" to the controller pod.")
	flag.BoolVar(&allowCRDDeletion, "allow-crd-deletion", false, "allow kro to delete CRDs")
	flag.DurationVar(&gracefulShutdownTimeout, "graceful-shutdown-timeout", 60*time.Second,
		"maximum duration to wait for the controller manager to gracefully shutdown")
	flag.IntVar(&resourceGraphDefinitionConcurrentReconciles,
		"resource-graph-definition-concurrent-reconciles", 1,
		"The number of resource graph definition reconciles to run in parallel",
	)
	flag.IntVar(&graphRevisionConcurrentReconciles,
		"graph-revision-concurrent-reconciles", 1,
		"The number of graph revision reconciles to run in parallel",
	)
	flag.IntVar(&dynamicControllerConcurrentReconciles,
		"dynamic-controller-concurrent-reconciles", 1,
		"The number of dynamic controller reconciles to run in parallel",
	)
	flag.IntVar(&graphConcurrentReconciles,
		"graph-concurrent-reconciles", 1,
		"The number of graph reconciles to run in parallel",
	)
	flag.IntVar(&applyConcurrency,
		"apply-concurrency", 20,
		"Maximum number of concurrent SSA writes per collection node",
	)
	flag.Uint64Var(&celCostLimit,
		"cel-cost-limit", 0,
		"Cost limit for CEL expression evaluations. If set to 0, cost limit enforcement is disabled.",
	)

	// rate limiter parameters
	flag.DurationVar(&minRetryDelay, "dynamic-controller-rate-limiter-min-delay", 200*time.Millisecond,
		"Minimum delay for the dynamic controller rate limiter, in milliseconds.")
	flag.DurationVar(&maxRetryDelay, "dynamic-controller-rate-limiter-max-delay", 1000*time.Second,
		"Maximum delay for the dynamic controller rate limiter, in seconds.")
	flag.IntVar(&rateLimit, "dynamic-controller-rate-limiter-rate-limit", 10,
		"Rate limit to control how frequently events are allowed to happen for the dynamic controller.")
	flag.IntVar(&burstLimit, "dynamic-controller-rate-limiter-burst-limit", 100,
		"Burst size of events for the dynamic controller rate limiter.")

	// reconciler parameters
	flag.DurationVar(&instanceRequeueInterval, "instance-requeue-interval", 3*time.Second,
		"Fixed delay between delayed instance requeues while waiting for cluster state to settle.")
	flag.IntVar(&resyncPeriod, "dynamic-controller-default-resync-period", 36000,
		"interval at which the controller will re list resources even with no changes, in seconds.")
	flag.IntVar(&queueMaxRetries, "dynamic-controller-default-queue-max-retries", 20,
		"maximum number of retries for an item in the queue will be retried before being dropped")
	flag.DurationVar(&watchSyncTimeout, "watch-sync-timeout", 30*time.Second,
		"Maximum time ResourceGraphDefinition activation waits for the instance kind's watch to finish its "+
			"initial list. Child and externalRef watches never block a reconcile; they establish in the background. "+
			"Increase when a kind has very many instances.")
	// qps and burst
	flag.Float64Var(&qps, "client-qps", 100, "The number of queries per second to allow")
	flag.IntVar(&burst, "client-burst", 150,
		"The number of requests that can be stored for processing before the server starts enforcing the QPS limit")
	flag.IntVar(&rgdMaxCollectionSize, "rgd-max-collection-size", 1000,
		"Maximum size of collections generated by forEach in ResourceGraphDefinitions")
	flag.IntVar(&rgdMaxCollectionDimensionSize, "rgd-max-collection-dimension-size", 10,
		"Maximum size of collection dimension per forEach defined in ResourceGraphDefinitions")
	flag.StringVar(&featureGatesFlag, "feature-gates", "",
		"A set of key=value pairs that describe feature gates for alpha/experimental features. "+
			"For example: --feature-gates=InstanceConditionEvents=true. "+
			"Known features: "+strings.Join(features.FeatureGate.KnownFeatures(), ", "))
	flag.IntVar(&rgdMaxGraphRevisions, "rgd-max-graph-revisions", 5,
		"Maximum number of GraphRevisions to retain per ResourceGraphDefinition")
	flag.DurationVar(&rgdProgressRequeueDelay, "rgd-progress-requeue-delay", 3*time.Second,
		"Delay before requeuing while an RGD is waiting for asynchronous progress")
	flag.DurationVar(&rgdStorageMigrationTimeout, "rgd-storage-migration-timeout", 2*time.Minute,
		"How long to wait for the cluster's storage version migrator to pick a migration up "+
			"before kro rewrites the stored instances itself")
	flag.DurationVar(&leaderElectionLeaseDuration, "leader-election-lease-duration", 15*time.Second,
		"Duration that non-leader candidates will wait to force acquire leadership.")
	flag.DurationVar(&leaderElectionRenewDeadline, "leader-election-renew-deadline", 10*time.Second,
		"Duration the acting leader will retry refreshing leadership before giving up.")
	flag.DurationVar(&leaderElectionRetryPeriod, "leader-election-retry-period", 2*time.Second,
		"Duration between each leader election action.")

	opts := zap.Options{
		Development: true,
	}
	opts.BindFlags(flag.CommandLine)

	flag.StringVar(&controllerNamespace, "controller-namespace", "",
		"The namespace the kro controller runs in (from the downward API). Used with "+
			"--controller-service-account to refuse a Graph that would impersonate kro's own ServiceAccount.")
	flag.StringVar(&controllerServiceAccount, "controller-service-account", "",
		"The name of the kro controller's own ServiceAccount. Used with --controller-namespace "+
			"to refuse a Graph that would impersonate kro's own (privileged) identity.")

	flag.Parse()

	if featureGatesFlag != "" {
		if err := features.FeatureGate.Set(featureGatesFlag); err != nil {
			setupLog.Error(err, "unable to parse --feature-gates flag")
			os.Exit(1)
		}
	}

	rootLogger := zap.New(zap.UseFlagOptions(&opts))
	ctrl.SetLogger(rootLogger)
	klog.SetLogger(rootLogger)

	setupLog.Info("feature gates", "knownFeatures", features.FeatureGate.KnownFeatures())
	if pprofEnabled {
		setupLog.Info("Starting pprof server", "address", pprofAddr)
		startPprof(pprofAddr)
	}

	set, err := kroclient.NewSet(kroclient.Config{
		QPS:   float32(qps),
		Burst: burst,
	})
	if err != nil {
		setupLog.Error(err, "unable to create client set")
		os.Exit(1)
	}
	restConfig := set.RESTConfig()

	mgr, err := ctrl.NewManager(restConfig, ctrl.Options{
		Scheme: scheme,
		Metrics: metricsserver.Options{
			BindAddress: metricsAddr,
		},
		Client: client.Options{
			HTTPClient: set.HTTPClient(),
		},
		GracefulShutdownTimeout: &gracefulShutdownTimeout,
		HealthProbeBindAddress:  probeAddr,
		LeaderElection:          enableLeaderElection,
		LeaderElectionID:        "controller.kro.run",
		LeaderElectionNamespace: leaderElectionNamespace,
		LeaseDuration:           &leaderElectionLeaseDuration,
		RenewDeadline:           &leaderElectionRenewDeadline,
		RetryPeriod:             &leaderElectionRetryPeriod,
		Controller: ctrlconfig.Controller{
			// EnableWarmup allows controllers to start their sources (watches/informers) before
			// leader election is won. This pre-populates caches and improves leader failover time.
			EnableWarmup: &enableControllerWarmup,
		},
		// LeaderElectionReleaseOnCancel defines if the leader should step down voluntarily
		// when the Manager ends. This requires the binary to immediately end when the
		// Manager is stopped, otherwise, this setting is unsafe. Setting this significantly
		// speeds up voluntary leader transitions as the new leader don't have to wait
		// LeaseDuration time first.
		//
		// In the default scaffold provided, the program ends immediately after
		// the manager stops, so would be fine to enable this option. However,
		// if you are doing or is intended to do any operation such as perform cleanups
		// after the manager stops then its usage might be unsafe.
		LeaderElectionReleaseOnCancel: false,
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	dc := dynamiccontroller.NewDynamicController(rootLogger, dynamiccontroller.Config{
		Workers:          dynamicControllerConcurrentReconciles,
		ResyncPeriod:     time.Duration(resyncPeriod) * time.Second,
		QueueMaxRetries:  queueMaxRetries,
		MinRetryDelay:    minRetryDelay,
		MaxRetryDelay:    maxRetryDelay,
		RateLimit:        rateLimit,
		BurstLimit:       burstLimit,
		WatchSyncTimeout: watchSyncTimeout,
	}, set.Metadata(), set.Dynamic(), set.RESTMapper())

	resourceGraphDefinitionGraphBuilder, err := graph.NewBuilder(
		restConfig,
		set.HTTPClient(),
		graph.WithCostLimit(celCostLimit),
	)
	if err != nil {
		setupLog.Error(err, "unable to create resource graph definition graph builder")
		os.Exit(1)
	}
	graphRevisionRegistry := revisions.NewRegistry()

	rgd := resourcegraphdefinitionctrl.NewResourceGraphDefinitionReconciler(
		set,
		dc,
		resourceGraphDefinitionGraphBuilder,
		graphRevisionRegistry,
		resourcegraphdefinitionctrl.Config{
			AllowCRDDeletion:        allowCRDDeletion,
			InstanceRequeueInterval: instanceRequeueInterval,
			ProgressRequeueDelay:    rgdProgressRequeueDelay,
			MaxConcurrentReconciles: resourceGraphDefinitionConcurrentReconciles,
			MaxGraphRevisions:       rgdMaxGraphRevisions,
			ApplyConcurrency:        applyConcurrency,
			CELCostLimit:            celCostLimit,
			StorageMigrationTimeout: rgdStorageMigrationTimeout,
			RGDConfig: graph.Config{
				MaxCollectionSize:          rgdMaxCollectionSize,
				MaxCollectionDimensionSize: rgdMaxCollectionDimensionSize,
			},
		},
	)
	if err := rgd.SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "ResourceGraphDefinition")
		os.Exit(1)
	}

	// Build a graph-engine compiler and inject it into the RGD reconciler so
	// micro-controllers route instance reconciliation through the Graph engine.
	// The compiler is built here (post-SetupWithManager) so it shares restConfig
	// + httpClient with the rest of the manager process.
	setupLog.Info("injecting graph-engine compiler into RGD reconciler")
	geCmp, err := compiler.NewCompiler(restConfig, set.HTTPClient())
	if err != nil {
		setupLog.Error(err, "unable to build graph-engine compiler")
		os.Exit(1)
	}
	geCmp.WithCostLimit(celCostLimit)
	rgd.WithGraphEngineCompiler(geCmp)

	gv := graphrevisionctrl.NewGraphRevisionReconciler(
		resourceGraphDefinitionGraphBuilder,
		graphRevisionRegistry,
		graphRevisionConcurrentReconciles,
		graph.Config{
			MaxCollectionSize:          rgdMaxCollectionSize,
			MaxCollectionDimensionSize: rgdMaxCollectionDimensionSize,
		},
	)
	if err := gv.SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "GraphRevision")
		os.Exit(1)
	}

	// Graph controller (kro.run/v1alpha1) runs alongside the ResourceGraphDefinition
	// stack in the same manager. Gated behind the GraphKind feature (default off) so
	// it never starts in existing deployments unless explicitly enabled.
	if features.FeatureGate.Enabled(features.GraphKind) {
		setupLog.Info("GraphKind feature enabled; starting Graph controller")
		// Compose kro's own impersonation identity so the Graph controller can
		// refuse a Graph that would impersonate it. This guard is a security
		// control, not an optional nicety: without it a Graph could impersonate
		// the controller's own ServiceAccount and escalate. If GraphKind is on
		// but the deployment did not supply both identity parts, fail closed
		// rather than silently degrade the guard to a no-op.
		if controllerNamespace == "" || controllerServiceAccount == "" {
			setupLog.Error(nil, "GraphKind is enabled but the controller identity is incomplete; "+
				"both --controller-namespace and --controller-service-account must be set so the "+
				"self-impersonation guard is active (refusing to start fail-open)",
				"controllerNamespaceSet", controllerNamespace != "",
				"controllerServiceAccountSet", controllerServiceAccount != "")
			os.Exit(1)
		}
		controllerSA := fmt.Sprintf("system:serviceaccount:%s:%s", controllerNamespace, controllerServiceAccount)
		if err := setupGraphController(
			mgr,
			geCmp,
			set.Metadata(),
			rootLogger,
			graphConcurrentReconciles,
			rgdMaxCollectionSize,
			applyConcurrency,
			controllerSA,
			watchSyncTimeout,
		); err != nil {
			setupLog.Error(err, "unable to set up Graph controller")
			os.Exit(1)
		}
	}

	if err := mgr.Add(dc); err != nil {
		setupLog.Error(err, "unable to add dynamic controller to manager")
		os.Exit(1)
	}

	// +kubebuilder:scaffold:builder

	if err = mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}

	if err = mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}
