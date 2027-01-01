# KREP-007: Horizontal Scaling via a Scale subresource

## Summary

kro-generated CRDs carry only a `status` subresource today. Nothing in the
Kubernetes autoscaling ecosystem (`kubectl scale`, the HorizontalPodAutoscaler,
KEDA) can drive an instance's replica count. This proposal adds an opt-in
`scale` subresource to the generated CRD, configured by a `scale` block that
names the spec and status paths:

```yaml
spec:
  scale:
    specReplicasPath: .spec.count          # required, integer spec field
    statusReplicasPath: .status.replicas   # required, integer status field
    # labelSelectorPath: .status.selector  # optional, string status field (HPA)
  schema:
    spec:    { count: integer | default=1 minimum=0 }
    status:  { replicas: ${size(tenants)} }
```

The apiserver then serves `/scale`, so `kubectl scale`, the HPA, and KEDA can
drive the count. The author connects that count to multiplicity with existing
mechanisms: `forEach` for fan-out, CEL for the status projection. The feature is
declarative CRD config plus admission-time validation. It adds no reconcile-path
or `/scale`-serving code.

## Motivation

With `forEach`, a composition's replica count can be the number of whole
sub-compositions an instance manages. Nothing external can drive it, because the
autoscaling ecosystem speaks the `/scale` subresource, which kro CRDs lack.

One use case is the kro composition as the unit of tenancy. A `Tenant` RGD
bundles a `Namespace`, a `ResourceQuota`, and a dedicated Karpenter `NodePool`,
so one instance is one isolated tenant, created and deleted as a unit. A
`TenantPool` whose single `forEach` member is a `Tenant` makes `.spec.count` the
number of live tenants. `kubectl scale tenantpool/acme --replicas=12` provisions
twelve complete tenant stacks; scale-to-zero drains the pool. Each replica is a
whole isolated tenant, not a pod.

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

Namespace and quota are hard isolation boundaries. Dedicated-node compute
isolation holds against the scheduler but needs a `ValidatingAdmissionPolicy` to
hold against a hostile tenant. That hardening is separate from scaling.

## Proposal

### Placement and behavior

The `scale` block lives at `spec.scale`, beside `schema`. This matches KREP-009,
which puts feature behavior at `spec.rollout` rather than inside `schema`.
`schema` defines the instance's data shape; scale is behavior wiring. The block
is `nil` by default, so RGDs that don't opt in are unaffected. The three paths
map 1:1 onto Kubernetes' `CustomResourceSubresourceScale`.

The apiserver serves `/scale` from this config, so kro does three things: read
the block, emit the subresource on the generated CRD, and validate the paths at
admission. The rest already works. kro writes status via `UpdateStatus`, so a
CEL-projected `replicas` is readable through `/scale`. kro reconciles external
spec edits, so a `/scale` write to `.spec.count` is handled like a `kubectl
edit`, and `forEach` re-expands. `spec.count: 2` on first apply creates two
compositions immediately: the initial and scaled values are the same field.

### Admission-time validation

kro validates what it uniquely knows, as an RGD condition. It does not
reimplement JSONPath syntax; the apiserver does that.

- `specReplicasPath`: existing `integer` spec field, and mutable. An immutable
  field would make every `/scale` write fail at runtime.
- `statusReplicasPath`: existing `integer` status field.
- `labelSelectorPath` (optional): existing `string` status field. The scale API
  expects a serialized string selector, not `map[string]string`.

### Scale-down

Scaling down re-expands `forEach` to a smaller set and removes the surplus
compositions. Scale-to-zero drains the pool. A composition can own stateful
children, so scaling down deletes those children. Which members are removed is
positional: the highest `forEach` indices go first. Scale sets cardinality, not
which specific member to keep. Retiring a specific member is a direct delete.
This interacts with deletion policy (KREP-014).

### CRD compatibility

Adding or changing the subresource is non-breaking. Removing it is breaking,
because external `/scale` consumers depend on it, so it is gated by the existing
breaking-changes annotation, as status-subresource removal already is.

## Other solutions considered

### Placement of the scale declaration

Where and in what form the author declares the scale paths, across the full
option space:

| Option | Verdict | Reason |
|--------|---------|--------|
| `spec.scale` block (beside `schema`) | Chosen | Matches the `spec.rollout` precedent (KREP-009): behavior config sits beside `schema`, not inside it |
| `spec.schema.scale` block (inside `schema`) | Viable | Keeps paths next to the fields, but mixes behavior into the data-shape block; open question vs. `spec.scale` |
| Three explicit paths (`specReplicasPath`/`statusReplicasPath`/`labelSelectorPath`) | Chosen | Mirrors K8s `CustomResourceSubresourceScale`; directly validatable |
| Per-field markers (`count: integer \| subresource="…"`) | Rejected | kro status fields are CEL expressions, not typed fields that can carry a marker |
| Generic `subresources:` mechanism | Rejected | `CustomResourceSubresources` is a closed two-field struct; `scale` is the only configurable subresource (one consumer) |
| Single CEL/string expression encoding paths | Rejected | Opaque, hard to validate |
| High-level mode enum (`scale: HorizontalPodAutoscaler`) | Rejected | Hides the paths, forces field-naming conventions |
| Annotation on the RGD (`kro.run/scale-spec-path`) | Rejected | Stringly-typed, off to the side, not schema-validated |
| Implicit inference (field named `replicas`/`count`) | Rejected | Relies on naming convention; kro is explicit by design |

Who and when are forced, not design choices: the RGD author declares it, because
it shapes the generated CRD, and it is resolved once at admission.

### Other alternatives

- Generic `subresources:` mechanism, expanded. New built-in subresources such as
  Pod `/resize` do not accrue to CRDs. Scale is also the only subresource whose
  contract (one integer count) matches what a composition is. "Resize a
  composition" has no single-number meaning.
- A first-class fleet or `replicas` type. Rejected: it duplicates `forEach` and
  is less capable than a plain spec field.
- Letting the apiserver reject bad paths, or auto-injecting the status field.
  Rejected: inconsistent with kro's up-front validation, and the count should be
  an author-projected value, not one kro invents.

## Scoping

In scope: the `spec.scale` block; emitting the subresource; admission-time
path, type, and mutability validation; add/remove compatibility; a runnable
example; `kubectl scale`, HPA, and KEDA support including scale-to-zero.

Out of scope: a fleet type or automatic fan-out (`forEach` stays the mechanism);
a metric source; any `/scale`-serving code; checking that the status expression
reports a truthful count.

Non-goals: rollout is an explicit non-goal. This proposal sets the replica
count (cardinality); it does not govern how replicas change over time: the
ordering, batching, pacing, health-gating, or pausing of compositions as the
count changes. Scale answers "how many"; rollout answers "in what order and how
fast". That behavior belongs to KREP-009 (`spec.rollout`) and KREP-006
(Propagation Control), and this proposal does not depend on or block either.

## Testing strategy

- Unit (envtest): the validator (path, type, mutability); CRD synthesis (with
  and without selector, absent when unset); add/remove/path-change
  compatibility; builder wiring (valid RGD compiles, bad paths fail clearly).
- E2E (chainsaw, kind): apply a child and fleet RGD, assert both Active and the
  CRD carries the subresource, `kubectl scale` up and assert child count and
  `status.replicas`, scale to zero and assert all removed.

## Discussion and notes

- Open question: `spec.scale` (recommended, per the `spec.rollout` precedent) vs.
  `spec.schema.scale`.
- Prior art: this revisits KREP-007 by @tjamet (#866), which proposed the Scale
  subresource plus an optional "RGD Set". That PR was auto-closed as stale, not
  rejected; @jakobmoellerdev invited a revisit. This proposal keeps the Scale
  subresource and realizes "replicate instances" via `forEach`; the Set/rollout
  direction stays open. It follows @NicholasBlaskey's steer on #1560 away from a
  generic mechanism.
- Builds on `forEach` (KREP-2). Progressive rollout relates to KREP-006 (future
  work).
- A reference implementation with full validation and a passing e2e test exists
  on a fork.
- Numbering: retains KREP-007; deferring to maintainers on keep vs. renumber.
