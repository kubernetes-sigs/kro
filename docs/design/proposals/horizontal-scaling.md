# KREP-007: Horizontal Scaling via a Scale Subresource

## Summary

kro generates a `CustomResourceDefinition` for every `ResourceGraphDefinition`
(RGD), and today that generated CRD exposes only a `status` subresource. There
is no `scale` subresource, so none of `kubectl scale`, the
HorizontalPodAutoscaler (HPA), or KEDA can drive an instance's replica count.
A platform team can define a composition that *could* scale — for example an
RGD that expands a `forEach` into N copies of a workload — but the number of
copies can only be changed by editing the instance's spec by hand.

This proposal adds an **opt-in** `scale` subresource to kro-generated CRDs. An
RGD author declares a `scale` block on the schema that names three JSON paths:

```yaml
schema:
  spec:
    count: integer | default=1 minimum=0 maximum=50
  status:
    replicas: ${size(tenants)}
  scale:
    specReplicasPath: .spec.count
    statusReplicasPath: .status.replicas
    # labelSelectorPath: .status.selector   # optional, for HPA pod discovery
```

With this block present, the kube-apiserver serves the standard `/scale`
endpoint for every instance of the generated CRD, so `kubectl scale`, an HPA,
or a KEDA `ScaledObject` can read and write the replica count. The canonical
pattern feeds the scaled spec field into a `forEach`, so scaling a single
instance fans it out into N whole compositions.

The angle that makes this powerful is treating **the kro composition as the
unit of tenancy and isolation**, not just the unit of deployment. When an RGD
bundles a `Namespace`, a `ResourceQuota`, and a dedicated Karpenter `NodePool`,
a single instance of that composition *is* a tenant — an isolated,
quota-bounded, dedicated-capacity slice of a cluster with a tenancy boundary
and a one-command lifecycle. A scale subresource then turns "how many tenants
do we run" into a first-class, autoscalable number: the composition is the
replica, and the replica is a fully isolated tenant. That is the capability
this proposal unlocks, and it is the primary use case below.

The proposal keeps kro's role focused and consistent with its existing
primitives. kro exposes a generic, Kubernetes-native scale endpoint and lets
the RGD author connect the replica count to composition multiplicity with the
mechanisms that already exist (`forEach` for fan-out, CEL for status
projection) — the same division of responsibility kro already uses everywhere
else, where the author declares intent and kro orchestrates it. kro does not
add a separate "fleet" or "replicas" type, because that would duplicate
`forEach` and force kro to pick one fixed meaning of "a replica" for every
composition; instead the meaning is whatever the author's `forEach` expands,
which — as the multi-tenant example below shows — is often a whole tenant
stack, not a pod. The entire feature is declarative CRD configuration plus
admission-time validation; it adds no new reconcile-path or `/scale`-serving
code.

## Motivation

Compositions frequently contain a quantity that a user or an autoscaler wants
to change at runtime: the number of workers, shards, regional replicas, or —
with `forEach` (KREP-2, collections) — the number of whole sub-compositions an
instance manages. kro already lets an author express this quantity as a spec
field and expand it with `forEach`:

```yaml
resources:
  - id: tenants
    forEach:
      - i: ${lists.range(schema.spec.count)}
    template:
      apiVersion: kro.run/v1alpha1
      kind: Tenant              # a whole tenant stack: Namespace + ResourceQuota + NodePool
      metadata:
        name: ${schema.metadata.name + '-' + string(i)}
      spec:
        plan: ${schema.spec.plan}
```

What is missing is a Kubernetes-native way for *external* systems to drive that
quantity. The entire Kubernetes autoscaling ecosystem — `kubectl scale`, the
HPA, KEDA, and anything else that speaks the `autoscaling/v1` Scale API — reads
and writes a single object's `/scale` subresource. Without that subresource on
the generated CRD, none of them can target a kro instance, and the replica
count can only change through a manual `kubectl edit` or a bespoke controller.

Two concrete use cases motivate the design:

1. **Scaling resources inside one composition.** An RGD defines a service plus
   N worker pods; a user runs `kubectl scale myservice/web --replicas=8`, or an
   HPA raises the count based on CPU, and kro's `forEach` creates or removes the
   workers.

2. **Scaling the number of whole, isolated tenants — the kro-as-unit-of-tenancy
   platform (the primary motivation).** A platform team treats the kro
   composition as the unit of tenancy: a `Tenant` RGD whose members are a
   `Namespace`, a `ResourceQuota`, and a dedicated Karpenter `NodePool`. One
   `Tenant` instance is therefore a tenancy boundary — its own namespace for
   API-object and RBAC isolation, its own quota for resource isolation, and its
   own node pool for soft compute isolation — provisioned as a unit and torn
   down as a unit (in practice a single `kubectl delete tenant …` removes the
   namespaces, the cluster-scoped NodePools, and drains the tenant nodes in
   under a minute, a figure measured end to end). The namespace and quota are
   hard boundaries; dedicated-node compute isolation holds against the
   scheduler but is not a hard boundary against a hostile tenant on its own — a
   pod that omits the node affinity or tolerates another tenant's taint can
   escape to shared or neighbouring nodes — so a production deployment pairs the
   composition with a `ValidatingAdmissionPolicy` that pins workloads to their
   tenant's nodes. That hardening is orthogonal to this proposal; the point here
   is that the whole tenancy unit, whatever its exact isolation posture, scales
   as one object. Today the number of tenants is changed only by hand-applying
   or deleting `Tenant` instances. With a scale subresource on a
   `TenantPool` RGD whose single `forEach` member is a `Tenant` instance, the
   fleet's `.spec.count` becomes the number of live, isolated tenants:
   `kubectl scale tenantpool/acme --replicas=12` provisions twelve complete
   tenant stacks, scaling down reclaims whole tenants, and scaling to zero
   drains the pool. Each replica is an entire isolated tenant — namespace,
   quota, and nodes — not a pod. This is exactly the quantity a capacity or
   billing controller should own, and it is only reachable today by scripting
   `kubectl apply`/`delete`.

The second case is the architecture this proposal targets:

```mermaid
flowchart LR
  AS["kubectl scale, HPA, or KEDA"] -->|"writes .spec.count via scale endpoint"| TP["TenantPool instance<br/>(generated CRD with scale subresource)"]
  TP -->|"forEach i in range(count)"| T0["Tenant acme-0"]
  TP --> T1["Tenant acme-1"]
  TP --> Tn["Tenant acme-N"]
  T0 --> NS0["Namespace"]
  T0 --> RQ0["ResourceQuota"]
  T0 --> NP0["NodePool (Karpenter)"]
  TP -.->|"status.replicas = size(tenants)"| AS
```

Because the Scale API is standard, satisfying it once unlocks the whole
ecosystem: `kubectl scale`, CPU/memory HPA (via the optional label selector),
and KEDA event-driven scaling (including scale-to-zero) all work without any
kro-specific integration code.

## Proposal

### Overview

The kube-apiserver serves the `/scale` endpoint for a CRD purely from
declarative configuration: a `scale` block under the CRD version's
`subresources`, naming a `specReplicasPath`, a `statusReplicasPath`, and an
optional `labelSelectorPath`. kro therefore needs only to:

1. let an RGD author opt in and supply those paths,
2. emit the `scale` subresource on the generated CRD, and
3. validate — at RGD admission — that the named paths exist and have the types
   the apiserver requires.

Everything else is already in place. kro already writes an instance's status
via `UpdateStatus`, so an author-defined integer status field (projected with
CEL, e.g. `replicas: ${size(tenants)}`) is persisted and readable through
`/scale`. kro already reconciles external edits to an instance's spec, so an
autoscaler writing `.spec.count` through `/scale` is handled by the same path
as a user `kubectl edit`, and `forEach` re-expands on the next reconcile.

### Design details

#### API

A new optional field on the RGD `Schema`:

```go
// Scale, when set, adds a scale subresource to the generated CRD.
Scale *ScaleSubresource `json:"scale,omitempty"`

type ScaleSubresource struct {
    // Required. Dot-path to an integer spec field (e.g. ".spec.count").
    SpecReplicasPath string `json:"specReplicasPath"`
    // Required. Dot-path to an integer status field (e.g. ".status.replicas").
    StatusReplicasPath string `json:"statusReplicasPath"`
    // Optional. Dot-path to a string label-selector status field for HPA.
    LabelSelectorPath string `json:"labelSelectorPath,omitempty"`
}
```

The field maps one-to-one onto Kubernetes'
`CustomResourceSubresourceScale`. It is `nil` by default, so RGDs that do not
opt in are entirely unaffected. Each path carries a kubebuilder pattern marker
(`^\.spec(\.field)+$` / `^\.status(\.field)+$`) so malformed paths are rejected
by the apiserver's own CRD validation.

#### CRD synthesis

When `Scale` is set, the synthesized CRD version's `subresources` gains a
`scale` block alongside the existing `status` block. `labelSelectorPath` is
populated only when the author provides it. When `Scale` is nil the output is
byte-for-byte identical to today's status-only CRD.

#### Admission-time validation

kro validates what it uniquely knows — that the referenced fields exist and
carry the correct OpenAPI type — against the schema it is about to synthesize,
surfacing a clear condition on the RGD rather than deferring to a cryptic
CRD-apply rejection. kro does **not** reimplement JSONPath syntax validation;
path syntax is left to the kubebuilder pattern marker and the apiserver.

- `specReplicasPath` must resolve to an `integer` field in the instance spec
  schema (checked while the spec schema is being synthesized).
- `statusReplicasPath` must resolve to an `integer` field in the CEL-inferred
  status schema (checked after status inference completes).
- `labelSelectorPath`, if set, must resolve to a `string` status field.
- The spec field named by `specReplicasPath` must be **mutable**. The apiserver
  will accept a CRD whose scaled field carries an immutability rule
  (`self == oldSelf`), but every subsequent `/scale` write would then be
  rejected at runtime. kro rejects this at RGD admission so the trap surfaces at
  author time, not at scale time.

#### CRD compatibility

Graph revisions compare successive generated CRDs. Adding a scale subresource
(or changing its paths) is a non-breaking change that still triggers a CRD
re-apply. Removing a scale subresource is breaking — external HPA/KEDA/`kubectl
scale` consumers depend on `/scale` — and is gated by the existing
breaking-changes annotation, mirroring how status-subresource removal is
already handled.

#### Status contract

The status replica field is author-maintained via CEL and is the number the
autoscaler trusts. The canonical projection for the fleet pattern is
`replicas: ${size(tenants)}`, where `tenants` is the id of the `forEach`
resource, so `.status.replicas` reflects the observed number of compositions.
kro validates the field's existence and type but does not police the
truthfulness of the expression — that is the author's contract, consistent with
how all kro status fields work.

## Other solutions considered

**Let the apiserver reject bad paths instead of validating in kro.** Simpler,
but inconsistent with how kro validates everything else up front, and it turns
an author mistake into an opaque CRD-apply failure rather than a clear RGD
condition. Rejected in favor of schema-fact validation (while deliberately
*not* reimplementing path syntax, to avoid drift from the apiserver).

**A first-class `replicas`/fleet construct that auto-fans-out.** kro could own
a dedicated scaling concept that automatically multiplies an instance's whole
resource set. This was rejected as overreach: it duplicates `forEach`, which
already expresses multiplicity, and it would force kro to fix one meaning of "a
replica" for every composition. Keeping the subresource generic lets the
author's `forEach` define what a replica is — a worker pod in one RGD, an
entire tenant stack (namespace + quota + NodePool) in another — rather than
baking a single interpretation into kro.

A built-in `replicas` field would also be strictly *less* capable than the
generic approach, not more. Everything a dedicated field would provide is
already available, including day-one provisioning: because the replica count is
an ordinary spec field, an author starts at any number simply by setting it —
`spec.count: 2` on first apply creates two compositions immediately, with no
`kubectl scale` step and no special "fleet" object. The same field is then the
one `kubectl scale`, an HPA, or KEDA writes, so the initial value and the
scaled value are one and the same. On top of that, the generic field can be
named for the domain (`count`, `tenants`, `shards`, `regions`), can carry
author-chosen `minimum`/`maximum`/`default`, and can expand through any
`forEach` shape (a single kind, several kinds, or a multi-axis cartesian
product). A hardcoded `replicas` field could offer none of those while adding a
second, redundant way to express multiplicity.

**Auto-injecting the status replica field and selector.** kro could synthesize
the status field if the author omits it. Rejected to keep status honest and
observed: the replica count an autoscaler reads should be a value the author
deliberately projected from real resources, not a number kro invented.

## Scoping

#### What is in scope for this proposal?

- An opt-in `scale` block on the RGD schema with `specReplicasPath`,
  `statusReplicasPath`, and optional `labelSelectorPath`.
- Emitting the scale subresource on the generated CRD.
- Admission-time validation of path existence, field types, and spec-field
  mutability.
- Non-breaking/breaking classification of adding/removing the subresource.
- Documentation and a runnable example of the fleet-of-compositions pattern.
- `kubectl scale`, HPA (via the optional label selector), and KEDA
  compatibility, including scale-to-zero.

#### What is not in scope?

- A new kro "fleet"/"replicas" type or any automatic fan-out. Multiplicity
  stays expressed through `forEach`.
- Shipping a metric source. Attaching CPU/memory (HPA) or event-driven (KEDA)
  triggers is the user's responsibility; kro only exposes the endpoint they
  target.
- Any new reconcile-path or `/scale`-serving code. The apiserver serves
  `/scale` from the declarative CRD configuration.
- Enforcing that the status replica expression is semantically correct beyond
  its existence and type.

## Testing strategy

#### Requirements

- Unit coverage needs no cluster; envtest (a real apiserver + etcd) backs the
  builder tests.
- End-to-end coverage needs a cluster running the kro controller (kind is
  sufficient) and the `chainsaw` test runner.

#### Test plan

- **Unit:** the path/type validator (field exists, correct type, immutability
  rejection, unresolvable paths); CRD synthesis (scale emitted with/without
  selector, absent when not opted in); compatibility (add = non-breaking,
  remove = breaking, path change = non-breaking); and the builder wiring (a
  valid RGD compiles and the CRD carries the subresource; bad paths fail with a
  clear error).
- **End-to-end (chainsaw):** apply a child RGD and a fleet RGD, assert both
  become `Active` and the generated fleet CRD carries the scale subresource,
  create an instance, run `kubectl scale` up and assert the expected number of
  child compositions plus the projected `status.replicas`, then scale to zero
  and assert all child compositions are removed.

## Discussion and notes

- The fleet pattern builds directly on collections (`forEach`, KREP-2).
- Progressive scale-up/down rollout interacts with Propagation Control
  (KREP-006); controlled per-item rollout is future work, not part of this
  proposal.
- HPA requires the optional `labelSelectorPath` to point at a string label
  selector so the HPA can discover the pods whose metrics drive scaling;
  `kubectl scale` and KEDA's scale-target mode do not need it.
