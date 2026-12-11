# KREP-007: Generic CRD subresource marker (Horizontal Scaling as the first consumer)

## Summary

kro-generated CRDs can only ever carry a `status` subresource today — an RGD
author has no way to attach the other Kubernetes CRD subresources the apiserver
supports. This proposal adds a **generic mechanism** for mapping schema fields
onto CRD **subresource** paths, via a single SimpleSchema marker. It is
deliberately *not* a scale-specific keyword: the schema language learns about
"CRD subresources" once, and `scale` is simply the first consumer — any
subresource added later is expressed the same way, with no new keyword.

An author marks which fields supply which subresource paths:

```yaml
schema:
  spec:
    count: integer | default=1 minimum=0 subresource="autoscaling/v1.Scale:specReplicasPath"
  status:
    replicas: integer | subresource="autoscaling/v1.Scale:statusReplicasPath"
    # selector: string | subresource="autoscaling/v1.Scale:labelSelectorPath"   # optional, for HPA
```

Scale is the motivating first consumer: with those markers the apiserver serves
`/scale` for every instance, so `kubectl scale`, the HorizontalPodAutoscaler, and
KEDA can drive the replica count. The author connects that count to multiplicity
with mechanisms that already exist — `forEach` for fan-out, CEL for the status
projection — so the feature is declarative CRD configuration plus admission-time
validation, with no new reconcile-path or `/scale`-serving code.

## Motivation

Compositions often carry a quantity someone wants to change at runtime (workers,
shards, regions) — and with `forEach`, that quantity can be the number of whole
sub-compositions an instance manages. What's missing is a Kubernetes-native way
for external systems to drive it: the autoscaling ecosystem reads and writes an
object's `/scale` subresource, which kro-generated CRDs don't have.

The motivating use case is **the kro composition as the unit of tenancy**: a
`Tenant` RGD bundling a `Namespace`, a `ResourceQuota`, and a dedicated Karpenter
`NodePool`, so one instance is an isolated, quota-bounded tenant created and torn
down as a unit. A `TenantPool` RGD whose single `forEach` member is a `Tenant`
then makes `.spec.count` the number of live tenants — `kubectl scale
tenantpool/acme --replicas=12` provisions twelve complete tenant stacks, and
scale-to-zero drains the pool. Each replica is a whole isolated tenant, not a
pod.

```mermaid
flowchart LR
  AS["kubectl scale, HPA, or KEDA"] -->|"writes .spec.count"| TP["TenantPool instance<br/>(CRD with scale subresource)"]
  TP -->|"forEach i in range(count)"| T0["Tenant acme-0"]
  TP --> T1["Tenant acme-1"]
  TP --> Tn["Tenant acme-N"]
  T0 --> NS0["Namespace"]
  T0 --> RQ0["ResourceQuota"]
  T0 --> NP0["NodePool"]
```

(Namespace and quota are hard isolation boundaries; dedicated-node compute
isolation holds against the scheduler but needs a `ValidatingAdmissionPolicy` to
be hostile-tenant-proof — orthogonal to scaling.)

## Proposal

### Generic `subresource` marker

Per the maintainer steer to avoid special-casing scale (@NicholasBlaskey on
[#1560](https://github.com/kubernetes-sigs/kro/issues/1560), @ellistarn on
[#866](https://github.com/kubernetes-sigs/kro/pull/866)), the surface is a
generic marker that projects a schema field onto a named CRD subresource path,
not a scale-specific keyword. The marker value is
`"<apiVersion>.<Kind>:<pathField>"` — the subresource and which of its paths the
field supplies. Scale is the first `(apiVersion, Kind)` supported; the same
marker extends to any other `subresources` entry without a new keyword.

@ellistarn's original sketch used a bare colon form
(`subresource:autoscaling/v1.Scale:specReplicasPath`); this keeps the idea but
writes it as a quoted `key="value"` marker so it fits kro's existing `key=value`
marker grammar with no parser change. Exact spelling is open for review.

### Behavior

The apiserver serves `/scale` from the declarative CRD config, so kro only:

1. collects the marked subresource paths while transforming SimpleSchema,
2. emits the `scale` subresource on the generated CRD, and
3. validates the paths at RGD admission (below).

Everything else already works: kro writes status via `UpdateStatus` (so a
CEL-projected `replicas` field is readable through `/scale`), and it reconciles
external spec edits (so an autoscaler writing `.spec.count` is handled like any
`kubectl edit`, with `forEach` re-expanding on the next reconcile). `spec.count:
2` on first apply creates two compositions immediately — the initial value and
the scaled value are the same field.

### Admission-time validation

kro validates what it uniquely knows, surfacing a clear RGD condition rather
than a cryptic CRD-apply failure (it does not reimplement JSONPath syntax —
that's left to the apiserver):

- `specReplicasPath` → an existing `integer` spec field, and it must be
  **mutable** (an immutable field would make every `/scale` write fail at
  runtime).
- `statusReplicasPath` → an existing `integer` status field.
- `labelSelectorPath` (optional) → an existing `string` status field. The scale
  API expects a *string* (serialized selector), not `map[string]string` — the
  correction reached on #866.

### CRD compatibility

Adding or changing the subresource is non-breaking (triggers a re-apply);
removing it is breaking (external `/scale` consumers depend on it) and is gated
by the existing breaking-changes annotation, mirroring status-subresource
handling.

## Other solutions considered

- **A first-class `replicas`/fleet type that auto-fans-out.** Rejected: it
  duplicates `forEach` and forces one fixed meaning of "a replica," and it would
  be strictly *less* capable than a plain spec field (which already supports
  day-one `count: N`, author-chosen name/min/max, and any `forEach` shape).
- **Let the apiserver reject bad paths instead of validating in kro.**
  Rejected: inconsistent with how kro surfaces other errors as RGD conditions.
- **Auto-injecting the status replica field.** Rejected: the number an
  autoscaler trusts should be a value the author deliberately projected, not one
  kro invented.

## Scoping

**In scope:** the generic `subresource` marker with scale as the first consumer;
emitting the subresource on the generated CRD; admission-time path/type/mutability
validation; add/remove compatibility; docs and a runnable example;
`kubectl scale` / HPA / KEDA compatibility including scale-to-zero.

**Out of scope:** a new fleet/replicas type or automatic fan-out (`forEach`
stays the mechanism); shipping a metric source; any `/scale`-serving code (the
apiserver serves it); policing that the status expression is semantically truthful.

## Testing strategy

- **Unit (envtest):** path/type/mutability validator; CRD synthesis (subresource
  emitted with/without selector, absent when not opted in); add/remove/path-change
  compatibility; builder wiring (valid RGD compiles with the subresource, bad
  paths fail clearly).
- **End-to-end (chainsaw, on kind):** apply a child + fleet RGD, assert both
  Active and the CRD carries the subresource, `kubectl scale` up and assert the
  expected child-composition count and projected `status.replicas`, then scale to
  zero and assert all are removed.

## Discussion and notes

- **Prior art:** revisits the original KREP-007 by @tjamet (#866) — Scale
  subresource plus an optional "RGD Set" for replicating instances and rollout —
  which was auto-closed as *stale*, not rejected; @jakobmoellerdev noted it could
  be revisited. This keeps the Scale half and realizes "replicate instances" via
  `forEach` rather than a Set type; the Set/rollout direction stays open.
- Builds on collections (`forEach`, KREP-2). Progressive per-item rollout relates
  to Propagation Control (KREP-006) and is future work.
- A narrow reference implementation (via an explicit `scale:` block) exists on a
  fork with full validation and a passing e2e test, proving the apiserver-served
  `/scale` approach; the generic marker is the proposed API direction.
- **Numbering:** retains KREP-007 (the roadmap's horizontal-scaling slot); the
  scope broadened to a generic subresource mechanism per maintainer feedback —
  deferring to maintainers on whether to keep it as 007 or renumber/split.
