# Examples

- `shop/`: a made-up namespace with a LimitRange, a ResourceQuota and a rendered chart. quotagap reports one of each: REJECTED (a container whose request is above the LimitRange's default limit), STUCK (a one-replica worker with no surge room), HPA (the autoscaler can't reach `maxReplicas`) and NOROOM (the nightly CronJob doesn't fit).
- `healthy/`: the same shop with a memory limit on the exporter and a quota with room. quotagap must stay quiet.
- `atlantis/`: the atlantis Helm chart 7.9.0 rendered with `initConfig.enabled=true` (Apache-2.0, license in the folder) and a quota on memory limits, as in runatlantis/helm-charts issue 633.
- `podinfo/`: the podinfo Helm chart 7.0.0 with its autoscaler and Redis (Apache-2.0, license in the folder) and a typical team policy. quotagap must stay quiet.
- `live/`: `kubectl get resourcequota,limitrange -o yaml` output, with `status.used`, from a kube-apiserver where the healthy shop runs next to one more pod. Use it with `-used running examples/healthy/app.yaml`.
- `testdata/cut/`: the first 1500 bytes of `shop/app.yaml`, to show exit 3 on a file cut off partway.

Every example except `live` and `testdata` is also a case for `make oracle`, which checks quotagap's report against a real kube-apiserver.
