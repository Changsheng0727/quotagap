# Roadmap

## Next
- Pod-level resources (`spec.resources` on the pod), once the oracle shows how LimitRanger and quota treat them
- Argo Rollouts: canary and blue-green surge from `kind: Rollout`
- A Markdown output for pull request comments
- Read `kubectl get pods -o yaml` to know the size of the running pods, so `-used running` can tell when an upgrade makes pods bigger

## Later
- OpenShift `ClusterResourceQuota`
- The `CrossNamespacePodAffinity` and `VolumeAttributesClass` scopes
- RuntimeClass overhead from `RuntimeClass` objects in the input
