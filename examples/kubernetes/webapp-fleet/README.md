# WebAppFleet — scaling whole compositions with `kubectl scale` (KREP-007)

This example shows a kro-generated CRD with a **scale subresource**. Scaling the
`WebAppFleet` instance grows or shrinks the number of whole `WebApp`
compositions it manages, via `forEach`.

## Apply

```bash
kubectl apply -f webapp-rgd.yaml
kubectl apply -f webapp-fleet-rgd.yaml
kubectl apply -f instance.yaml
```

## Scale

```bash
kubectl scale webappfleet/shop --replicas=5
kubectl get webapp            # expect shop-0 .. shop-4
kubectl get webappfleet shop -o jsonpath='{.status.replicas}{"\n"}'  # tracks count
kubectl scale webappfleet/shop --replicas=0   # tears all compositions down
```

## HPA / KEDA

Point any autoscaler at `scaleTargetRef: {apiVersion: kro.run/v1alpha1, kind:
WebAppFleet, name: shop}`; it writes `.spec.count` through `/scale`. Add a
`labelSelectorPath` to the RGD's `scale` block (pointing at a string status
field) to enable CPU/memory HPA pod discovery.
