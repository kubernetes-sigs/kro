OCI_REPO ?= registry.k8s.io/kro

HELM_IMAGE ?= ${OCI_REPO}/charts/kro
KO_DOCKER_REPO ?= ${OCI_REPO}/kro

HELM ?= go run helm.sh/helm/v3/cmd/helm@v3.22.1

KOCACHE ?= ~/.ko
KO_PUSH ?= true
KO_LOCAL ?= true
export KIND_CLUSTER_NAME ?= kro

# Adapted from etcd-operator and k/k:
# Set the GOTOOLCHAIN to force the toolchain defined in go.mod
GOTOOLCHAIN ?= auto
ifeq (auto,$(GOTOOLCHAIN)) # User didn't specify the GOTOOLCHAIN, or is set to auto.
ifeq (,$(FORCE_HOST_GO)) # User didn't provide FORCE_HOST_GO, use go.mod's toolchain
    export GOTOOLCHAIN=$(shell grep '^toolchain go' go.mod | cut -d' ' -f2)
else # User provided FORCE_HOST_GO, use the local version
    export GOTOOLCHAIN=local
endif
endif

GIT_TAG ?= dirty-tag
GIT_VERSION ?= $(shell git describe --tags --always --dirty)
RELEASE_VERSION ?= $(GIT_VERSION)
GIT_HASH ?= $(shell git rev-parse HEAD)
DATE_FMT = +%Y-%m-%dT%H:%M:%SZ
SOURCE_DATE_EPOCH ?= $(shell git log -1 --no-show-signature --pretty=%ct)
ifdef SOURCE_DATE_EPOCH
    BUILD_DATE ?= $(shell date -u -d "@$(SOURCE_DATE_EPOCH)" "$(DATE_FMT)" 2>/dev/null || date -u -r "$(SOURCE_DATE_EPOCH)" "$(DATE_FMT)" 2>/dev/null || date -u "$(DATE_FMT)")
else
    BUILD_DATE ?= $(shell date "$(DATE_FMT)")
endif
GIT_TREESTATE = "clean"
DIFF = $(shell git diff --quiet >/dev/null 2>&1; if [ $$? -eq 1 ]; then echo "1"; fi)
ifeq ($(DIFF), 1)
    GIT_TREESTATE = "dirty"
endif

LDFLAGS="-buildid= -X sigs.k8s.io/release-utils/version.gitVersion=$(GIT_VERSION) \
        -X sigs.k8s.io/release-utils/version.gitCommit=$(GIT_HASH) \
        -X sigs.k8s.io/release-utils/version.gitTreeState=$(GIT_TREESTATE) \
        -X sigs.k8s.io/release-utils/version.buildDate=$(BUILD_DATE)"

WITH_GOFLAGS = GOFLAGS="$(GOFLAGS)"

KO_IMAGE_METADATA_FLAGS = \
	--image-label org.opencontainers.image.title=kro \
	--image-annotation org.opencontainers.image.title=kro \
	--image-label 'org.opencontainers.image.description=Kube Resource Orchestrator' \
	--image-annotation 'org.opencontainers.image.description=Kube Resource Orchestrator' \
	--image-label 'org.opencontainers.image.vendor=The Kubernetes Authors' \
	--image-annotation 'org.opencontainers.image.vendor=The Kubernetes Authors' \
	--image-label org.opencontainers.image.url=https://kro.run \
	--image-annotation org.opencontainers.image.url=https://kro.run \
	--image-label org.opencontainers.image.documentation=https://kro.run/docs/overview \
	--image-annotation org.opencontainers.image.documentation=https://kro.run/docs/overview \
	--image-label org.opencontainers.image.source=https://github.com/kubernetes-sigs/kro \
	--image-annotation org.opencontainers.image.source=https://github.com/kubernetes-sigs/kro \
	--image-label org.opencontainers.image.licenses=Apache-2.0 \
	--image-annotation org.opencontainers.image.licenses=Apache-2.0 \
	--image-label org.opencontainers.image.revision=$(GIT_HASH) \
	--image-annotation org.opencontainers.image.revision=$(GIT_HASH) \
	--image-label org.opencontainers.image.version=$(RELEASE_VERSION) \
	--image-annotation org.opencontainers.image.version=$(RELEASE_VERSION) \
	--image-label org.opencontainers.image.created=$(BUILD_DATE) \
	--image-annotation org.opencontainers.image.created=$(BUILD_DATE)

PPROF_GOFLAGS ?= -tags=pprof
PPROF_IMAGE_TAG_SUFFIX ?= -debug

HELM_STATIC_MANIFESTS_FLAGS ?= --set metadata.includeHelmChart=false --set metadata.includeManagedBy=false --include-crds --namespace kro-system
HELM_STATIC_MANIFEST_IMAGE_FLAGS ?= --set image.tag=${RELEASE_VERSION}

ifeq ($(shell uname -s),Darwin)
	SED_INPLACE_FLAGS ?= -i ''
else
	SED_INPLACE_FLAGS ?= -i
endif

HELM_DIR = ./helm
WHAT ?= unit

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

# CONTAINER_TOOL defines the container tool to be used for building images.
# Be aware that the target commands are only tested with Docker which is
# scaffolded by default. However, you might want to replace it to use other
# tools. (i.e. finch)
CONTAINER_TOOL ?= finch

# Setting SHELL to bash allows bash commands to be executed by recipes.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

.PHONY: all
all: build

##@ General

# The help target prints out all targets with their descriptions organized
# beneath their categories. The categories are represented by '##@' and the
# target descriptions by '##'. The awk command is responsible for reading the
# entire set of makefiles included in this invocation, looking for lines of the
# file as xyz: ## something, and then pretty-format the target and help. Then,
# if there's a line with ##@ something, that gets pretty-printed as a category.
# More info on the usage of ANSI control characters for terminal formatting:
# https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters
# More info on the awk command:
# http://linuxcommand.org/lc3_adv_awk.php

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	$(CONTROLLER_GEN) crd webhook paths="./..." output:crd:artifacts:config=helm/crds
	@echo "Copying CRDs to website docs..."
	@mkdir -p website/docs/api/crds
	@cp helm/crds/kro.run_resourcegraphdefinitions.yaml website/docs/api/crds/kro.run_resourcegraphdefinitions.yaml
	@cp helm/crds/internal.kro.run_graphrevisions.yaml website/docs/api/crds/internal.kro.run_graphrevisions.yaml
	@cp helm/crds/kro.run_graphs.yaml website/docs/api/crds/kro.run_graphs.yaml
	@echo "CRDs copied successfully"

.PHONY: generate
generate: controller-gen ## Generate code containing DeepCopy, DeepCopyInto, and DeepCopyObject method implementations.
	$(CONTROLLER_GEN) object paths="./..."

tt:
	$(CONTROLLER_GEN) object paths="./pkg/controller/resourcegraphdefinition"

.PHONY: verify-codegen
verify-codegen: ## Verify generated code is up-to-date.
	./scripts/hack/verify-codegen.sh

.PHONY: generate-api-docs
generate-api-docs: crd-ref-docs ## Generate the API reference for kro's CRDs from the Go types in ./api.
	CRD_REF_DOCS_VERSION=$(CRD_REF_DOCS_VERSION) CRD_REF_DOCS=$(CRD_REF_DOCS) ./scripts/hack/generate-api-docs.sh

.PHONY: verify-api-docs
verify-api-docs: verify-codegen ## Verify generated code, including the API reference, is up-to-date (alias for verify-codegen).

.PHONY: fmt
fmt: go-generate ## Run go fmt against code and add licenses.
	go fmt ./...

.PHONY: go-generate
go-generate: ## Run go generate against code.
	go generate

.PHONY: vet
vet: ## Run go vet against code.
	go vet ./...

.PHONY: test
test: manifests generate fmt vet envtest ## Run tests. Use WHAT=unit or WHAT=integration, pass extra args after --
ifeq ($(WHAT),integration)
	KUBEBUILDER_ASSETS="$(shell $(ENVTEST) use $(ENVTEST_VERSION) --bin-dir $(LOCALBIN) -p path)" \
		go tool ginkgo -p \
		--timeout=8m \
		--cover \
		--coverprofile=integration-cover.out \
		-coverpkg=github.com/kubernetes-sigs/kro/pkg/... \
		$(filter-out $@,$(MAKECMDGOALS)) \
		./test/integration/suites/...
else ifeq ($(WHAT),unit)
	KUBEBUILDER_ASSETS="$(shell $(ENVTEST) use $(ENVTEST_VERSION) --bin-dir $(LOCALBIN) -p path)" \
		go test -race ./pkg/... -coverprofile unit-cover.out $(filter-out $@,$(MAKECMDGOALS))
else ifeq ($(WHAT),upgrade)
	KRO_UPGRADE_FROM_VERSION=$(KRO_UPGRADE_FROM_VERSION) \
	KRO_UPGRADE_MODE=$(MODE) \
	KRO_UPGRADE_SKIP_GR_ASSERTIONS=$(KRO_UPGRADE_SKIP_GR_ASSERTIONS) \
		go tool ginkgo -v $(filter-out $@,$(MAKECMDGOALS)) ./test/upgrade/...
else
	@echo "Error: WHAT must be either 'unit', 'integration', or 'upgrade'"
	@echo "Usage: make test WHAT=unit|integration|upgrade"
	@exit 1
endif

.PHONY: test-coverage
test-coverage: ## Run all tests and report coverage
	@$(MAKE) test WHAT=unit
	@$(MAKE) test WHAT=integration
	@head -1 unit-cover.out > combined-cover.out
	@tail -n +2 unit-cover.out >> combined-cover.out
	@tail -n +2 integration-cover.out >> combined-cover.out
	@echo ""
	@echo "=== Coverage Summary ==="
	@echo "Unit:        $$(go tool cover -func=unit-cover.out | grep total | awk '{print $$NF}')"
	@echo "Integration: $$(go tool cover -func=integration-cover.out | grep total | awk '{print $$NF}')"
	@echo "Combined:    $$(go tool cover -func=combined-cover.out | grep total | awk '{print $$NF}')"

GOLANGCI_LINT = $(shell pwd)/bin/golangci-lint
GOLANGCI_LINT_VERSION ?= v2.15.0
golangci-lint:
	@[ -f $(GOLANGCI_LINT) ] || GOBIN=$(shell dirname $(GOLANGCI_LINT)) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

.PHONY: lint
lint: golangci-lint verify-boilerplate ## Run golangci-lint linter, yamllint and the license header check
	$(GOLANGCI_LINT) run
	cd cmd/kro && $(GOLANGCI_LINT) run

.PHONY: verify-boilerplate
verify-boilerplate: $(LOCALBIN) ## Verify Go files carry the Kubernetes license header (config: .nwa-config.yaml).
	@go tool nwa config -c check || { \
		sed '/^  mute:/d' .nwa-config.yaml > $(LOCALBIN)/nwa-check.yaml; \
		go tool nwa config -c check $(LOCALBIN)/nwa-check.yaml | grep -v 'generated file'; \
		echo "Run 'make fmt' to add missing headers; fix a wrong holder or year by hand."; \
		exit 1; }

.PHONY: lint-fix
lint-fix: golangci-lint ## Run golangci-lint linter and perform fixes
	$(GOLANGCI_LINT) run --fix
	cd cmd/kro && $(GOLANGCI_LINT) run --fix

##@ Build

.PHONY: build
build: manifests generate fmt vet ## Build controller binary.
	go build -ldflags=${LDFLAGS} -o bin/controller ./cmd/controller

.PHONY: run
run: manifests generate fmt vet ## Run a controller from your host.
	go run ./cmd/controller

##@ Build Dependencies

## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

## Tool Binaries
KUBECTL ?= kubectl
KIND ?= kind
KUSTOMIZE ?= $(LOCALBIN)/kustomize
KO ?= $(LOCALBIN)/ko
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
ENVTEST ?= $(LOCALBIN)/setup-envtest
CHAINSAW ?= $(LOCALBIN)/chainsaw
CRD_REF_DOCS ?= $(LOCALBIN)/crd-ref-docs
BENCHSTAT ?= $(LOCALBIN)/benchstat

## Tool Versions
KO_VERSION ?= v0.19.1
KUSTOMIZE_VERSION ?= v5.8.2
CONTROLLER_TOOLS_VERSION ?= v0.21.0
SETUP_ENVTEST_VERSION ?= v0.24.1
CHAINSAW_VERSION ?= v0.2.15
# When bumping CRD_REF_DOCS_VERSION, re-check scripts/hack/crd-ref-docs/templates.patch still applies to the upstream templates.
CRD_REF_DOCS_VERSION ?= v0.3.0
# golang.org/x/perf has no releases.
BENCHSTAT_VERSION ?= v0.0.0-20261209194708-331cfee220ce

.PHONY: chainsaw
chainsaw: $(CHAINSAW) ## Download chainsaw locally if necessary. If wrong version is installed, it will be removed before downloading.
$(CHAINSAW): $(LOCALBIN)
	@if test -x $(LOCALBIN)/chainsaw && ! $(LOCALBIN)/chainsaw version | grep -q $(CHAINSAW_VERSION); then \
		echo "$(LOCALBIN)/chainsaw version is not expected $(CHAINSAW_VERSION). Removing it before installing."; \
		rm -rf $(LOCALBIN)/chainsaw; \
	fi
	test -s $(LOCALBIN)/chainsaw || GOBIN=$(LOCALBIN) GO111MODULE=on go install github.com/kyverno/chainsaw@$(CHAINSAW_VERSION)

# 1.37 is the first version whose apiserver serves storagemigration.k8s.io/v1,
# which the MultiVersionSchema storage migration path drives.
ENVTEST_VERSION ?= 1.37.x

.PHONY: ko
ko: $(KO) ## Download ko locally if necessary. If wrong version is installed, it will be removed before downloading.
$(KO): $(LOCALBIN)
	@if test -x $(LOCALBIN)/ko && ! $(LOCALBIN)/ko version | grep -q $(KO_VERSION); then \
		echo "$(LOCALBIN)/ko version is not expected $(KO_VERSION). Removing it before installing."; \
		rm -rf $(LOCALBIN)/ko; \
	fi
	test -s $(LOCALBIN)/ko || GOBIN=$(LOCALBIN) GO111MODULE=on go install github.com/google/ko@$(KO_VERSION)

.PHONY: kustomize
kustomize: $(KUSTOMIZE) ## Download kustomize locally if necessary. If wrong version is installed, it will be removed before downloading.
$(KUSTOMIZE): $(LOCALBIN)
	@if test -x $(LOCALBIN)/kustomize && ! $(LOCALBIN)/kustomize version | grep -q $(KUSTOMIZE_VERSION); then \
		echo "$(LOCALBIN)/kustomize version is not expected $(KUSTOMIZE_VERSION). Removing it before installing."; \
		rm -rf $(LOCALBIN)/kustomize; \
	fi
	test -s $(LOCALBIN)/kustomize || GOBIN=$(LOCALBIN) GO111MODULE=on go install sigs.k8s.io/kustomize/kustomize/v5@$(KUSTOMIZE_VERSION)

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Download controller-gen locally if necessary. If wrong version is installed, it will be overwritten.
$(CONTROLLER_GEN): $(LOCALBIN)
	test -s $(LOCALBIN)/controller-gen && $(LOCALBIN)/controller-gen --version | grep -q $(CONTROLLER_TOOLS_VERSION) || \
	GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION)

.PHONY: crd-ref-docs
crd-ref-docs: $(CRD_REF_DOCS) ## Download crd-ref-docs locally if necessary.
$(CRD_REF_DOCS): $(LOCALBIN)
	test -s $(LOCALBIN)/crd-ref-docs && $(LOCALBIN)/crd-ref-docs --version | grep -qF "Version: $(CRD_REF_DOCS_VERSION)" || \
	GOBIN=$(LOCALBIN) go install github.com/elastic/crd-ref-docs@$(CRD_REF_DOCS_VERSION)

.PHONY: envtest
envtest: $(ENVTEST) ## Download envtest-setup locally if necessary.
$(ENVTEST): $(LOCALBIN)
	test -s $(LOCALBIN)/setup-envtest || GOBIN=$(LOCALBIN) $(GOPREFIX) go install sigs.k8s.io/controller-runtime/tools/setup-envtest@$(SETUP_ENVTEST_VERSION)

.PHONY: benchstat
benchstat: $(BENCHSTAT) ## Download benchstat locally if necessary.
$(BENCHSTAT): $(LOCALBIN)
	test -s $(LOCALBIN)/benchstat || GOBIN=$(LOCALBIN) go install golang.org/x/perf/cmd/benchstat@$(BENCHSTAT_VERSION)

.PHONY: build-image
build-image: ko ## Build kro controller image.
	@echo "Building kro image ${RELEASE_VERSION}..."
	$(WITH_GOFLAGS) KOCACHE=$(KOCACHE) KO_DOCKER_REPO=$(KO_DOCKER_REPO) \
		$(KO) build --bare github.com/kubernetes-sigs/kro/cmd/controller \
		$(if $(filter true,$(KO_LOCAL)),--local,--oci-layout-path rendered/oci/layout) \
		--push=false --tags ${RELEASE_VERSION} --sbom=none $(KO_IMAGE_METADATA_FLAGS)

.PHONY: build-debug-image
build-debug-image: ## Build kro controller debug image with pprof enabled.
	$(MAKE) build-image GOFLAGS="$(PPROF_GOFLAGS)" RELEASE_VERSION=${RELEASE_VERSION}${PPROF_IMAGE_TAG_SUFFIX}

.PHONY: publish-image
publish-image: ko ## Publish kro controller image.
	$(WITH_GOFLAGS) KOCACHE=$(KOCACHE) KO_DOCKER_REPO=$(KO_DOCKER_REPO) \
		$(KO) publish --bare github.com/kubernetes-sigs/kro/cmd/controller \
		--tags ${RELEASE_VERSION} --sbom=none $(KO_IMAGE_METADATA_FLAGS)

.PHONY: publish-debug-image
publish-debug-image: ## Publish kro controller debug image with pprof enabled.
	$(MAKE) publish-image GOFLAGS="$(PPROF_GOFLAGS)" RELEASE_VERSION=${RELEASE_VERSION}${PPROF_IMAGE_TAG_SUFFIX}

.PHONY: inject-helm-version
inject-helm-version:
	sed $(SED_INPLACE_FLAGS) 's/tag: .*/tag: "$(RELEASE_VERSION)"/' helm/values.yaml
	sed $(SED_INPLACE_FLAGS) 's/version: .*/version: $(RELEASE_VERSION)/' helm/Chart.yaml
	sed $(SED_INPLACE_FLAGS) 's/appVersion: .*/appVersion: "$(RELEASE_VERSION)"/' helm/Chart.yaml

.PHONY: package-helm
package-helm: inject-helm-version ## Package Helm chart
	${HELM} package helm

.PHONY: publish-helm
publish-helm: ## Helm publish
	${HELM} push ./kro-${RELEASE_VERSION}.tgz oci://${HELM_IMAGE}

.PHONY: render-static-manifests
render-static-manifests: inject-helm-version
	mkdir -p manifests/rendered
	@command -v yq >/dev/null 2>&1 || { echo >&2 "yq is required but not installed. Please install yq v4+"; exit 1; }
	@variants=$$(yq -r '.variants[].name' manifests/variants.yaml); \
	for v in $$variants; do \
		echo "Rendering variant: $$v"; \
		tmpfile=$$(mktemp); \
		yq -r ".variants[] | select(.name==\"$${v}\") | .values" manifests/variants.yaml > $$tmpfile; \
		${HELM} template ${HELM_STATIC_MANIFESTS_FLAGS} ${HELM_STATIC_MANIFEST_IMAGE_FLAGS} -f $$tmpfile kro ./helm > manifests/rendered/$${v}.yaml; \
		rm -f $$tmpfile; \
	done

.PHONY: release
release: ko package-helm ## Full release pipeline (images + pprof images + helm)
	@echo "Building and publishing standard image..."
	$(MAKE) build-image publish-image
	@echo "Building and publishing pprof image..."
	$(MAKE) build-debug-image publish-debug-image
	$(MAKE) publish-helm

##@ Deployment

ifndef ignore-not-found
  ignore-not-found = true
endif

.PHONY: install
install: manifests ## Install CRDs into the K8s cluster specified in ~/.kube/config.
	$(KUBECTL) apply -f ./helm/crds

.PHONY: uninstall
uninstall: manifests kustomize ## Uninstall CRDs from the K8s cluster specified in ~/.kube/config
	$(KUBECTL) delete --ignore-not-found=$(ignore-not-found) -f ./helm/crds

.PHONY: start-kind
start-kind:
	$(KIND) delete cluster --name ${KIND_CLUSTER_NAME} || true
	$(KIND) create cluster --name ${KIND_CLUSTER_NAME}
	$(KUBECTL) --context kind-${KIND_CLUSTER_NAME} create namespace kro-system

# allowCRDDeletion controls whether kro deletes an instance CRD when its RGD is
# deleted. Defaults to true for the dev deploy-kind convenience; the e2e chainsaw
# lane overrides it to false (the helm default) so check-rgd-deletion holds.
ALLOW_CRD_DELETION ?= true

# Feature gates for the kind deploy, as helm --set flags. The e2e chainsaw lane
# enables the gates its suites exercise.
KIND_FEATURE_GATE_FLAGS ?=

.PHONY: deploy-kind-helm
deploy-kind-helm: export KO_DOCKER_REPO=kind.local
deploy-kind-helm: ko start-kind
	make install
	# This generates deployment with ko://... used in image.
	# ko then intercepts it builds image, pushes to kind node, replaces the image in deployment and applies it
	${HELM} template kro ./helm --namespace kro-system --set image.pullPolicy=Never --set image.ko=true --set config.allowCRDDeletion=$(ALLOW_CRD_DELETION) $(KIND_FEATURE_GATE_FLAGS) | $(WITH_GOFLAGS) $(KO) apply -f -
	kubectl wait --for=condition=ready --timeout=1m pod -n kro-system -l app.kubernetes.io/component=controller
	$(KUBECTL) --context kind-${KIND_CLUSTER_NAME} get pods -A

.PHONY: deploy-kind-%
deploy-kind-%: export KO_DOCKER_REPO=kind.local
deploy-kind-%: export HELM_STATIC_MANIFEST_IMAGE_FLAGS=--set image.pullPolicy=Never --set image.ko=true
deploy-kind-%: export RELEASE_VERSION=v0.0.0-dev
deploy-kind-%: ko start-kind render-static-manifests ## Apply the static manifests for the given variant
	@ko_goflags='$(GOFLAGS)'; \
	if [[ "$*" == *pprof* ]]; then \
		ko_goflags="$${ko_goflags:+$${ko_goflags} }$(PPROF_GOFLAGS)"; \
	fi; \
	GOFLAGS="$$ko_goflags" $(KO) apply -f manifests/rendered/kro-$*.yaml
	kubectl wait --for=condition=ready --timeout=1m pod -n kro-system -l app.kubernetes.io/component=controller
	$(KUBECTL) --context kind-${KIND_CLUSTER_NAME} get pods -A

.PHONY: ko-apply
ko-apply: ko
	${HELM} template kro ./helm --namespace kro-system --set image.pullPolicy=Never --set image.ko=true | $(WITH_GOFLAGS) $(KO) apply -f -

## CLI
.PHONY: cli
cli:
	go build -C cmd/kro -buildvcs=false -ldflags=${LDFLAGS} -o $(LOCALBIN)/kro .
	sudo mv bin/kro /usr/local/bin
	@echo "CLI built successfully"

%:
	@:

##@ E2E Tests

.PHONY: test-e2e
test-e2e: chainsaw ## Run e2e tests
	$(CHAINSAW) test ./test/e2e/chainsaw


.PHONY: test-e2e-kind-%
test-e2e-kind-%: deploy-kind-%
	make test-e2e


# Default deployment uses helm deployments

.PHONY: deploy-kind
deploy-kind: export KO_DOCKER_REPO=kind.local
deploy-kind: ko deploy-kind-helm ## Deploy kro to a kind cluster

# Default end to end tests uses helm deployments.
# The chainsaw suite (e.g. check-rgd-deletion) asserts the helm DEFAULT behavior
# (config.allowCRDDeletion=false: an instance CRD must survive RGD deletion), so
# the e2e lane deploys with defaults rather than the dev deploy's true.
.PHONY: test-e2e-kind
test-e2e-kind: ALLOW_CRD_DELETION=false
test-e2e-kind: KIND_FEATURE_GATE_FLAGS=--set config.featureGates.DeletionPolicy=true --set config.featureGates.GraphRevisionPinning=true --set config.featureGates.MultiVersionSchema=true
test-e2e-kind: chainsaw deploy-kind-helm
	$(CHAINSAW) test ./test/e2e/chainsaw

##@ Upgrade Tests

MODE ?= post-upgrade
KRO_UPGRADE_FROM_VERSION ?= $(shell curl -sL https://api.github.com/repos/kubernetes-sigs/kro/releases/latest | jq -r '.tag_name')
KRO_UPGRADE_SKIP_GR_ASSERTIONS ?= $(shell \
	minor=$$(echo "$(KRO_UPGRADE_FROM_VERSION)" | sed 's/v0\.\([0-9]*\).*/\1/'); \
	if [ "$$minor" -lt 9 ] 2>/dev/null; then echo true; else echo false; fi)

.PHONY: test-e2e-upgrade-kind
test-e2e-upgrade-kind: start-kind install-old-kro ## Run upgrade tests: install old version, setup+test, upgrade, test
	@echo "=== Pre-upgrade: setup fixtures + validation ==="
	$(MAKE) test WHAT=upgrade MODE=pre-upgrade
	@echo "=== Upgrading kro ==="
	$(MAKE) upgrade-kro
	@echo "=== Post-upgrade validation ==="
	$(MAKE) test WHAT=upgrade MODE=post-upgrade

.PHONY: install-old-kro
install-old-kro: ## Install old kro version from OCI registry and apply upgrade fixtures
	@echo "Installing kro $(KRO_UPGRADE_FROM_VERSION)..."
	$(HELM) install kro oci://registry.k8s.io/kro/charts/kro \
		--version $(KRO_UPGRADE_FROM_VERSION:v%=%) \
		--namespace kro-system \
		--set config.allowCRDDeletion=false \
		--set config.resourceGraphDefinitionConcurrentReconciles=10 \
		--set config.dynamicControllerConcurrentReconciles=10
	kubectl wait --for=condition=available --timeout=3m deployment/kro -n kro-system
	@echo "Old kro $(KRO_UPGRADE_FROM_VERSION) installed"

.PHONY: upgrade-kro
upgrade-kro: export KO_DOCKER_REPO=kind.local
upgrade-kro: ko ## Build current kro and upgrade the running deployment (no cluster wipe)
	$(MAKE) install
	${HELM} template kro ./helm --namespace kro-system \
		--set image.pullPolicy=Never --set image.ko=true \
		--set config.allowCRDDeletion=false \
		--set config.resourceGraphDefinitionConcurrentReconciles=10 \
		--set config.dynamicControllerConcurrentReconciles=10 | $(WITH_GOFLAGS) $(KO) apply -f -
	kubectl wait --for=condition=available --timeout=3m deployment/kro -n kro-system

##@ Benchmarks

BENCH_BASE ?= main
# benchstat needs 6 runs for its 95% confidence interval.
BENCH_COUNT ?= 6

.PHONY: bench-compare
bench-compare: envtest benchstat ## Compare the benchmarks of the working tree with those of BENCH_BASE.
	KUBEBUILDER_ASSETS="$(shell $(ENVTEST) use $(ENVTEST_VERSION) --bin-dir $(LOCALBIN) -p path)" \
	BENCH_BASE=$(BENCH_BASE) BENCH_COUNT=$(BENCH_COUNT) BENCHSTAT=$(BENCHSTAT) \
		scripts/hack/bench-compare.sh
