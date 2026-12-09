---
name: checking-namespace-quotas
description: Checks rendered Kubernetes manifests against a namespace's ResourceQuota and LimitRange without a cluster. Use when the user asks why pods aren't created and events say "exceeded quota", "failed quota", "must specify limits.memory", "must specify requests.cpu", "maximum cpu usage per Container", "minimum memory usage per Container", "max limit to request ratio" or "must be less than or equal to memory limit"; why a rolling update hangs or hits ProgressDeadlineExceeded in a namespace with a quota; why an HPA stays below maxReplicas; why a Job, CronJob or Helm hook pod never starts; or wants a review of a Helm chart, kustomize overlay or pull request that changes replicas, resources, rollout strategy or autoscaling for a namespace with quotas.
---

# Checking manifests against a namespace's quota and LimitRange

The API server checks every pod when it is created. LimitRanger fills in default requests and limits and refuses pods outside min, max or the limit-to-request ratio; a request above its (possibly defaulted) limit is invalid; and ResourceQuota refuses pods that don't set a resource the quota tracks, including init containers, or that would go over the quota. Controllers create the pods, so `kubectl apply` succeeds and the failure only shows up as `FailedCreate` events on the ReplicaSet, StatefulSet or Job. A rolling update needs room for its surge pods next to the old ones; with `maxUnavailable: 0` and no room it never finishes.

## Run the tool

It needs the rendered manifests and the namespace's ResourceQuota and LimitRange objects, as files, directories or `-` for standard input:

    helm template RELEASE CHART -f values.yaml > /tmp/rendered.yaml
    sh "${CLAUDE_PLUGIN_ROOT}/scripts/run.sh" /tmp/rendered.yaml policy.yaml

If the policy lives in the cluster, ask the user before running anything against it, then use `kubectl get resourcequota,limitrange -n NAMESPACE -o yaml > policy.yaml`. Those objects carry `status.used`, so quotagap asks how to read it: `-used running` when the manifests are an upgrade of what runs now, `-used new` for a first install, `-used ignore` to check the manifests alone. DaemonSets need `-nodes N`. Objects without a namespace go to `-n NAMESPACE`, or to the namespace of the policy objects when they share one. Add `-json` for structured output.

`run.sh` builds quotagap from the plugin's Go source with Go 1.22 or newer; it downloads nothing and never contacts a cluster.

Exit codes: 0 done, 1 with `-fail` when there are findings, 2 bad usage, 3 the input can't be trusted. With exit 3, show the user the reason (an empty or cut-off file, helm or kubectl error output instead of YAML, no policy, no workloads in the policy's namespace, a custom resource that creates pods, an unsupported quota scope) and stop. Never report a clean result from an exit 3 run.

## Read the result

- `REJECTED`: every pod of that workload is refused, with the API server's own message: a `must specify` from a quota, a LimitRange min, max or ratio, or a request above a defaulted limit. Claims refused by a PersistentVolumeClaim LimitRange are here too.
- `OVERQUOTA`: the workloads together need more than the quota allows, so some pods or objects are never created.
- `STUCK`: a Deployment or DaemonSet rollout must add a pod before removing one (`maxUnavailable` 0) and the quota has no room for that pod.
- `HPA`: the autoscaler's `maxReplicas` doesn't fit; the finding says where the quota stops it.
- `NOROOM`: a Job, CronJob run or Helm hook doesn't fit next to the running workloads.
- The table per ResourceQuota shows hard, steady-state usage and what's free. `NOTE` lines say what wasn't counted.

## Then

1. For REJECTED, open the container in the manifest and say which value to set: a limit for the resource the quota tracks, a request inside the LimitRange min and max, or a limit above the request when a LimitRange default limit is lower.
2. For STUCK, the choices are room in the quota for one pod of that workload, `maxUnavailable: 1` (or a percentage), or `strategy: Recreate` for a single-replica worker that can stop briefly.
3. For HPA and NOROOM, say how much more the quota needs, from the "exceeded quota" line.
4. To confirm on a live cluster, the same text appears in `kubectl get events -n NAMESPACE` as `FailedCreate`.

## Don't

- Don't change the manifests or the cluster unless the user asks.
- Don't say a deployment is safe because quotagap found nothing. It checks quota and LimitRange admission only, not node capacity, scheduling, admission webhooks or policy engines, and it can't tell which pods of an upgrade are bigger than the ones running now.
