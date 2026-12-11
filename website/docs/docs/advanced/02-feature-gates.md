---
sidebar_position: 2
---

# Feature Gates

kro uses Kubernetes-style
[feature gates](https://kubernetes.io/docs/reference/command-line-tools-reference/feature-gates/)
to manage alpha and experimental functionality. Feature gates let you enable or
disable specific features at controller startup without code changes.

## Configuring Feature Gates

Enable feature gates in your Helm values:

```yaml
config:
  featureGates:
    CELOmitFunction: true
```

Or pass the flag directly to the controller binary:

```bash
--feature-gates=CELOmitFunction=true,InstanceConditionEvents=true
```

## Available Feature Gates

| Feature Gate                       | Default | Stage | Since   | Description                                                                             |
| ---------------------------------- | ------- | ----- | ------- | --------------------------------------------------------------------------------------- |
| `CELOmitFunction`                  | `false` | Alpha | v0.9.0  | Enables the `omit()` CEL function for conditional field omission in resource templates. |
| `InstanceConditionEvents`          | `false` | Alpha | v0.9.0  | Emits Kubernetes Events on instance status condition transitions.                       |
| `InstanceConditionMetrics`         | `false` | Alpha | v0.9.3  | Exports per-instance condition status as Prometheus metrics.                            |
| `GraphKind`                        | `false` | Alpha | v0.10.0 | Starts the controller for the `Graph` API (`kro.run/v1alpha1`).                         |
| `ConservativeCRDComparison`        | `false` | Alpha | v0.10.0 | Enables conservative checks for additional and unclassified CRD schema changes.         |
| `DeletionPolicy`                   | `false` | Alpha | v0.10.0 | Enables the per-resource `kro.run/deletion-policy` template annotation.                 |
| `GraphRevisionPinning`             | `false` | Alpha | v0.11.0 | Enables `spec.rollout.strategy` and pinning an instance to a graph revision.            |
| `MultiVersionSchema`               | `false` | Alpha | v0.11.0 | Enables `schema.previousVersions` and moving `schema.apiVersion` forward.               |

### CELOmitFunction

When enabled, CEL expressions in resource templates can return `omit()` to
remove the containing field from the rendered object instead of writing a value.
This is useful for CRDs that distinguish between field absence and an explicit
null or empty value.

```yaml
spec:
  resources:
    - id: deployment
      template:
        spec:
          replicas: '${schema.spec.replicas > 0 ? schema.spec.replicas : omit()}'
```

Since kro uses Server-Side Apply, an omitted field is no longer managed by kro.
Any external changes to that field will not be detected or reverted.

When this gate is disabled, any RGD that uses `omit()` is rejected at build
time.

### InstanceConditionEvents

When enabled, kro emits Kubernetes Events on the instance object whenever a
status condition transitions (e.g. `ResourcesReady` from `False` to `True`).
These events are visible via `kubectl describe` and can be used for alerting or
debugging.

### InstanceConditionMetrics

When enabled, kro exports the `instance_condition_current_status_seconds` metric
described in [Controller Metrics](./04-metrics.md#instance-condition-metrics),
which records how long each instance has held its current status for each
condition type. The metric has one series per instance and condition, so it is
gated to avoid unbounded cardinality on clusters with many instances.

### GraphKind

When enabled, kro starts the controller for the
[`Graph`](../concepts/graph/01-overview.md) API. The gate controls only the
Graph controller; ResourceGraphDefinitions and their instances behave the same
whether it is on or off.

Enabling `GraphKind` has prerequisites beyond setting the gate:

- The `graphs.kro.run` CRD must be installed. Helm does not install CRDs on
  upgrade; see [Upgrading](../upgrading/00-overview.md#custom-resource-definitions).
- In `rbac.mode: aggregation`, the chart grants the controller the `impersonate`
  verb on ServiceAccounts when the gate is on. This is a privileged grant; read
  [Access Control](./01-access-control.md#graph-and-serviceaccount-impersonation).
- In `rbac.mode: aggregation`, the controller also needs `list` and `watch` on
  every resource type your Graphs manage, which the chart cannot grant for you.
  See [What the kro controller itself needs](./01-access-control.md#what-the-kro-controller-itself-needs).
- When kro is deployed without the Helm chart, the controller must be started
  with `--controller-namespace` and `--controller-service-account`. If the gate
  is on and either is missing, the controller exits at startup.

See [Enabling Graphs](../concepts/graph/01-overview.md#enabling-graphs) for the
full procedure.

### CRD compatibility checks

By default, kro checks definitive schema changes such as adding or narrowing an
enum constraint, removing nullable support, and removing unknown-field
preservation.

Enable `ConservativeCRDComparison` to check additional schema facets,
including map value schemas, formats, Kubernetes list and map topology, and CEL
validation rules. The gate also treats changes to schema fields without an
explicit compatibility classification as breaking. This can block compatible
changes, but prevents unsupported schema changes from passing unnoticed.

```yaml
config:
  featureGates:
    ConservativeCRDComparison: true
```

For instructions on applying an intentional breaking schema change, see
[Breaking Changes](../concepts/rgd/01-overview.md#breaking-changes).

### DeletionPolicy

When enabled, a resource template in a ResourceGraphDefinition can set the
[`kro.run/deletion-policy`](../concepts/reconciliation/06-deletion-policy.md)
annotation to `Orphaned` so kro releases it instead of deleting it.

```yaml
config:
  featureGates:
    DeletionPolicy: true
```

When this gate is disabled, any RGD whose template sets the annotation is
rejected at build time.

:::warning Disabling the gate

With the gate off kro ignores the policy already recorded on managed resources.
Resources that were declared `Orphaned` are deleted again when their instance is
deleted.

:::

### GraphRevisionPinning

When enabled, a ResourceGraphDefinition can declare how its instances adopt new
graph revisions:

```yaml
spec:
  rollout:
    strategy: Manual # or Latest (the default)
```

With `Manual`, an instance keeps reconciling against the revision it last
reconciled against; a new instance adopts the latest issued revision. Moving an
instance is explicit:

```bash
kubectl annotate myapp my-instance kro.run/graph-revision=3 --overwrite
```

The annotation also works under the `Latest` strategy, and accepts `latest` to
return an instance to following the newest revision.

Every instance then reports where it stands:

```yaml
status:
  graphRevision: 2 # the revision it last reconciled against
  targetGraphRevision: 3 # the revision it is moving to
```

`graphRevision` moves to the target once a reconcile applies or patches at
least one resource of that revision, or completes without error. It does not
mean every resource has converged, and a reconcile that fails before anything
of the target is applied leaves it unchanged.

Both fields are owned by kro: an RGD that declares `graphRevision` or
`targetGraphRevision` in `schema.status` is rejected at build time. Revision
garbage collection (`--rgd-max-graph-revisions`) keeps any revision an instance
still references, regardless of the retention limit, and a default change in the
instance schema is rejected while the strategy is `Manual`, because pinned
instances would silently pick it up.

:::warning Disabling the gate

With the gate off kro no longer adds `graphRevision` and `targetGraphRevision`
to the instance CRD. For an RGD that was served with the gate on, that is a
breaking schema change: its CRD update is rejected with `breaking changes
detected` until the RGD carries the
[`kro.run/allow-breaking-changes`](../concepts/rgd/01-overview.md#breaking-changes)
annotation. An RGD that sets `spec.rollout` is rejected, pins are ignored, and
every instance follows the latest revision again.

:::

### MultiVersionSchema

When enabled, `schema.apiVersion` may move forward in Kubernetes version
priority, and the versions it leaves behind are declared under
`schema.previousVersions`:

```yaml
spec:
  schema:
    apiVersion: v1beta1
    kind: MyApp
    spec:
      value: string
    previousVersions:
      - apiVersion: v1alpha1
        deprecated: true
        spec:
          value: string
```

kro serves every declared version from one stored object (CRD conversion
strategy `None`), so a previous version's schema must accept what the hub
version stores; kro rejects a previous version that cannot. After the hub moves,
kro migrates the stored objects — through the cluster's
`StorageVersionMigration` API where it exists, otherwise by rewriting the
objects itself — and then trims `status.storedVersions` to the new hub. A
cluster can serve that API without running the migrator: when nothing picks the
migration up within `--rgd-storage-migration-timeout` (default 2 minutes), kro
rewrites the objects itself. It does the same when a migration that was picked
up has not finished after one hour.

Moving the hub takes two edits. The first moves `schema.apiVersion` and lists
the old hub under `schema.previousVersions`. The API server refuses an edit that
changes `schema.apiVersion` without listing the old value there: the old hub is
always in the CRD's `status.storedVersions` at that point, so it could not be
retired yet. The second edit removes the previous version.

A version may not stop being served while it is still listed in the CRD's
`status.storedVersions` or still used by a graph revision an instance is pinned
to; kro reports `KindReady=False` with reason `VersionRemovalBlocked` and keeps
serving it. The second edit may follow the first right away: it is rejected at
first and applied by itself once the migration has rewritten the stored objects,
because the migration runs even while the edit is blocked. Moving
`schema.apiVersion` backwards is always rejected.

An edit that kro rejected can be taken back: `schema.apiVersion` may return to
a version the rejected spec listed under `schema.previousVersions`. Until then,
instances that follow the latest revision stop reconciling if the rejected edit
moved the hub.

With `rbac.mode: aggregation`, the chart grants the controller the extra
permissions this needs (`customresourcedefinitions/status` and
`storageversionmigrations`) only when the gate is on.
