# Testing strategy for kro

This document outlines the testing strategy for **kro**, focusing on
**integration tests** and **end-to-end testing**. It defines the purpose,
approach and boundaries of each type of testing, providing clear guidelines for
contributors and maintainers.

kro is a complex controller that interacts with multiple Kubernetes resources
and depends on various Kubernetes features, such as custom resources, custom
controllers, informers, and client-go. The testing strategy aims to ensure that
kro works as expected in a Kubernetes environment, and that it can be safely
deployed in production clusters.

## Technical principles for testing

1. Use existing Kubernetes testing frameworks (when possible): Don't reinvent
   the wheel. If a feature is not covered by existing frameworks, contribute to
   them.
2. Focus on kro's logic, not on other controllers or Kubernetes components. e.g
   avoid testing native controllers, ACK or Karpenter's behaviour...
3. Prioritize integration tests, validate with end to end tests.
4. Maintain separation of concerns, controller logic, integration tests, and e2e
   tests
5. Ensure readability: similar to the codebase, tests should be easy to read,
   understand and maintain.

## Directory structure

- `integration/`: Contains integration test suites for kro.
- `e2e/`: Contains e2e test suites for kro.
- `testdata/`: Directory for test data, such as Kubernetes manifests,
  resourcegraphdefinitions ...

## Integration tests

In integration tests, the focus should be on your custom controller's logic and
its interactions with the Kubernetes API server. Instead of emulating other
controllers, you should:

1. Mock the Kubernetes API server responses
2. Verify that your controller makes the correct API calls
3. Test your controller's reconciliation logic
4. Check status updates on your custom resources

### Example testing ResourceGraphDefinitions

1. Create a ResourceGraphDefinition
2. Trigger ResourceGraphDefinition reconciliation
3. Check that the ResourceGraphDefinition status was updated correctly
4. Verify that the correct Create (CRD) call was made to the API server
5. Check that the controller is watching the correct RGD instances
6. Create a ResourceGraphDefinition instance
7. Trigger the ResourceGraphDefinition instance reconciliation
8. Check that the ResourceGraphDefinition instance status was updated correctly
9. Verify that the some resources were created in the cluster
10. Trigger a second reconciliation and check that the status was updated
    correctly
11. Repeat until all the RGD instances are created
12. Do the same for updates and deletions

## E2e tests

E2E tests for kro should focus on validating the entire system's behavior in a
real Kubernetes environment. These tests ensure that kro works correctly with
actual Kubernetes resources and other controllers. The approach for E2E tests
should:

1. Use a real Kubernetes cluster (e.g. kind, minikube, or EKS)
2. Deploy kro controller and it's CRDs
3. Deploy other controllers or resources that will interact with kro resources.
4. Create kro ResourceGraphDefinitions and ResourceGraphDefinitionInstances and verify their full
   lifecycle.

### E2e test example

1. Deploy kro controller and CRDs
2. Deploy a sample application that uses kro
3. Create a `ResourceGraphDefinition` custom resource
4. Verify that the corresponding CRD is created in the cluster
5. Create an instance of the `ResourceGraphDefinition`
6. Wait for all resources defined in the `ResourceGraphDefinition` to be created
7. Verify that all resources are correctly created and configured
8. Update the `ResourceGraphDefinition` instance
9. Verify that the changes are correctly propagated to the managed resources
10. Delete the `ResourceGraphDefinition` instance
11. Verify that all managed resources are correctly deleted
12. Delete the `ResourceGraphDefinition` custom resource
13. Verify that the corresponding CRD is removed from the cluster

### Additional scenarios

1. Cross namespace resource management
2. Scaling testing: Create a large number of ResourceGraphDefinitions and ResourceGraphDefinition
   instances to test kro at scale.
3. Failure recovery: Simulate failures in the controller or the Kubernetes API
   server and verify that kro recovers correctly
4. Controller upgrade testing: Deploy a new version of kro and verify that it
   can handle existing `ResourceGraphDefinitions` and `ResourceGraphDefinition` instances
5. ResourceGraphDefinition conflict testing: Create multiple `ResourceGraphDefinitions` with
   conflicting resources and verify that kro handles the conflicts correctly
6. Integration with other controllers: Deploy other controllers that interact
   with kro resources and verify that they work correctly together

## Benchmarks

`make bench-compare` runs every Go benchmark on `BENCH_BASE` (default `main`)
and on the working tree, in alternating rounds on the same machine, and prints
the `benchstat` comparison. Its last lines are a digest: what changed for the
instances, for the Graphs and in `./pkg`. The raw output is kept in `_artifacts/bench`.

The multiple, alternating rounds assure a stable diff.

The benchmarks are the `Benchmark*` functions in `./pkg` and the lifecycles in
`integration/suites/perf`. A lifecycle runs the controllers against envtest on
500 objects that each manage the same objects. Nine resources of four kinds, with
a collection, `includeWhen`, `readyWhen` and a value.

- `BenchmarkInstances`: instances spread over 50 `ResourceGraphDefinition`s.
- `BenchmarkGraphs`: `Graph` objects.

The phases are `create`, `update`, `rollout` of a changed
`ResourceGraphDefinition` (`BenchmarkInstances` only) and `delete`. Each phase
reports the seconds until _every_ object is done. The following metrics are reported by the benchmark:

| Metric                     | Meaning                                                                                 |
|----------------------------|-----------------------------------------------------------------------------------------|
| `rgd-create-sec/op`        | seconds until the 50 `ResourceGraphDefinition`s were active (`BenchmarkInstances` only) |
| `tail-sec/op`              | seconds the controller kept reconciling after the objects settled                       |
| `reconciles/<object>`      | reconciles per object over the whole lifecycle                                          |
| `sec/reconcile`            | mean duration of one reconcile                                                          |
| `reconcile-errors/op`      | reconcile errors                                                                        |
| `cel-sec/op`               | seconds spent evaluating CEL expressions                                                |
| `requests/<object>`        | API requests per object                                                                 |
| `cpu-sec/op`               | CPU seconds                                                                             |
| `heap-bytes/<object>`      | live heap per object, once all are created                                              |

`<object>` is `instance` or `graph`. The last three rows are process wide (including the benchmark process).

`BENCH_BASE` and the working tree both run the lifecycle benchmarks of the
working tree, so that they do the same work.

`benchstat` reports a difference when it is 95% sure of it. So about 1 row in
20 shows one by chance, even between two runs of the same code. A few %s off has no meaning.

On a pull request, `/test presubmits-perf` runs the same comparison in Prow.
The job is optional and only runs on that command and does _not_ block.

```mermaid
flowchart TD
    A["/test presubmits-perf<br/>(comment on a PR)"] --> B["Prow job presubmits-perf<br/>(test-infra, optional, on demand)"]
    B --> C["scripts/ci/presubmits/perf"]
    C --> D["make bench-compare<br/>BENCH_BASE=PULL_BASE_SHA"]
    L["local: make bench-compare"] --> D
    D --> E["scripts/hack/bench-compare.sh"]

    E --> F["base: git worktree of BENCH_BASE<br/>+ lifecycle benchmark copied from head"]
    E --> G["head: working tree"]

    F --> H["6 alternating rounds<br/>go test -bench . ./pkg/... ./test/integration/suites/perf/"]
    G --> H

    H --> I["Benchmarks in pkg<br/>(single functions)"]
    H --> J["Lifecycles: BenchmarkInstances, BenchmarkGraphs<br/>envtest + kro controllers in-process<br/>500 objects: create, update, rollout, delete"]

    I --> K["base.txt / head.txt"]
    J --> K
    K --> M["benchstat"]
    M --> N["benchstat.txt<br/>(full table)"]
    N --> O["awk digest"]
    O --> P["summary.txt<br/>Instances / Graphs / Benchmarks in pkg"]
    N --> Q["ARTIFACTS/bench<br/>(uploaded by Prow)"]
    P --> Q
```