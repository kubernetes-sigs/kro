---
sidebar_position: 7
---

# Scale Subresource

kro can add a [scale subresource](https://kubernetes.io/docs/tasks/extend-kubernetes/custom-resources/custom-resource-definitions/#scale-subresource)
to the CRD it generates for an RGD. The scale subresource is the standard
Kubernetes interface that `kubectl scale`, the HorizontalPodAutoscaler (HPA),
and KEDA use to read and write a replica count. Enabling it lets those tools
scale your custom resource exactly as they would a `Deployment`.

The scale subresource is **opt-in**. Without a `scale` block, the generated CRD
has no `/scale` endpoint and instances cannot be scaled through it.

## Enabling scale on a schema

Add a `scale` block under `spec.schema`. It names the spec and status fields
that kro wires into the subresource:

```kro
apiVersion: kro.run/v1alpha1
kind: ResourceGraphDefinition
metadata:
  name: webapp-fleet
spec:
  schema:
    apiVersion: v1alpha1
    kind: WebAppFleet
    spec:
      image: string | default="nginx:1.27"
      count: integer | default=1 minimum=0 maximum=50
    status:
      replicas: ${size(apps)}
    scale:
      specReplicasPath: .spec.count
      statusReplicasPath: .status.replicas
```

## The three paths

| Path | Required | Points at | Type |
|------|----------|-----------|------|
| `specReplicasPath` | yes | A field in the instance `spec` holding the desired replica count. Writes through `/scale` land here. | integer |
| `statusReplicasPath` | yes | A field in the instance `status` reporting the current replica count. `/scale` reads this. | integer |
| `labelSelectorPath` | no | A field in the instance `status` holding a label selector string. HPA uses it to discover pods for CPU/memory metrics. | string |

kro validates these paths against the schema when the RGD is created:

- `specReplicasPath` must resolve to an **integer** field in `spec`.
- `statusReplicasPath` must resolve to an **integer** field in `status`.
- `labelSelectorPath`, if set, must resolve to a **string** field in `status`.

A path that is missing, or that resolves to a field of the wrong type, is
rejected at RGD creation time rather than failing silently later.

## Projecting the status replica field

The status replica field is a normal kro status field, so you must project a
value into it with a CEL expression. For the fleet pattern below, the count of
managed compositions is the natural value:

```kro
status:
  replicas: ${size(apps)}
```

`/scale` reports whatever this expression evaluates to, so `kubectl scale`,
HPA, and KEDA always see the real, observed replica count.

## The forEach-for-fleets pattern

The canonical use of the scale subresource is to scale **whole compositions**,
not just the replica count of a single workload. Feed the scaled spec field
into a [`forEach`](../reconciliation/03-collections.md) so that each unit of
scale fans the instance out into another full composition:

```kro
spec:
  resources:
    - id: apps
      forEach:
        - i: ${lists.range(schema.spec.count)}
      template:
        apiVersion: kro.run/v1alpha1
        kind: WebApp
        metadata:
          name: ${schema.metadata.name + '-' + string(i)}
        spec:
          image: ${schema.spec.image}
```

Scaling the `WebAppFleet` to `5` now creates five `WebApp` compositions
(`shop-0` … `shop-4`); scaling to `0` tears them all down. The runnable
`webapp-fleet` example in the kro repo demonstrates this end to end.

## Using kubectl scale, HPA, and KEDA

Once the subresource is enabled, standard tooling works against the instance:

```bash
# Scale directly
kubectl scale webappfleet/shop --replicas=5
kubectl get webapp   # expect shop-0 .. shop-4

# Observe the status replica count
kubectl get webappfleet shop -o jsonpath='{.status.replicas}{"\n"}'

# Scale back to zero
kubectl scale webappfleet/shop --replicas=0
```

An HPA or KEDA `ScaledObject` points its `scaleTargetRef` at the instance and
writes the desired count through `/scale`:

```yaml
scaleTargetRef:
  apiVersion: kro.run/v1alpha1
  kind: WebAppFleet
  name: shop
```

For CPU/memory-based HPA, set `labelSelectorPath` to a string status field that
exposes a label selector matching the managed pods, so the HPA can discover
them.

:::note
The scaled spec field (`specReplicasPath`) is mutable — `/scale` writes to it on
every scaling event. Keep any `minimum`/`maximum` markers on that field in sync
with the range your autoscaler is allowed to request.
:::

## Next Steps

- **[Collections (forEach)](../reconciliation/03-collections.md)** — how `forEach` fans an instance out into multiple resources
- **[Schema Definition](./02-schema.md)** — defining the spec and status fields the scale paths reference
