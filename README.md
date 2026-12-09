# quotagap: check Kubernetes manifests against ResourceQuota and LimitRange before you deploy

[![CI](https://github.com/GillMacedo/quotagap/actions/workflows/ci.yml/badge.svg)](https://github.com/GillMacedo/quotagap/actions/workflows/ci.yml) [![MIT license](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

**A Claude Code skill and Go CLI for teams that deploy into Kubernetes namespaces with a ResourceQuota or LimitRange. It reads the rendered manifests (`helm template`, `kustomize build`, plain YAML) and the namespace's policy, without a cluster, and reports pods the API server will refuse ("failed quota: must specify limits.memory", "maximum cpu usage per Container"), quotas the workloads don't fit in, rolling updates that can't get a surge pod, autoscalers the quota stops below `maxReplicas`, and Jobs or Helm hooks with no room.**

`kubectl apply` and `helm upgrade` succeed even when every pod will be refused, because controllers create the pods later. The failure shows up as `FailedCreate` events on a ReplicaSet, StatefulSet or Job, and the release waits until it times out. Two recent reports: in runatlantis/helm-charts issue 633, turning on `initConfig` adds an init container without resources, and every pod is refused in a namespace with a memory quota (`failed quota: compute: must specify limits.memory for: init-config`). In YotamPeled/orbit issue 4, a worker whose memory limit is a large share of its quota deploys once, and every later rolling update hangs, because the new pod can't start next to the old one.

`quotagap` does what the API server does when each pod is created: Pod defaulting, LimitRanger defaults and its min, max and ratio checks, the request-not-above-limit rule, and quota admission with scopes, init containers and sidecars. Then it adds up what the namespace holds while everything runs, and checks each rollout's surge pods, each autoscaler's maximum and each Job or hook on top. It quotes the API server's own error text. It never contacts a cluster, and it refuses to give a result when it can't read the input.

## What you can ask Claude

- "Will this chart deploy into the `payments` namespace? Here's its quota and LimitRange."
- "Our rollout is stuck and the ReplicaSet says `exceeded quota`. Why, and what should change?"
- "Why does the HPA stay at 6 replicas when maxReplicas is 10?"
- "The pods say `must specify limits.memory`, but our container has limits. What's missing?"
- "Review this PR that raises the worker's memory limit."

## Install

As a Claude Code plugin:

    claude plugin marketplace add GillMacedo/quotagap
    claude plugin install quotagap@quotagap-marketplace

Or as a CLI with Go 1.22 or newer:

    go run github.com/GillMacedo/quotagap@v0.1.0 rendered.yaml policy.yaml

From a clone, use `go run .`, or `sh scripts/run.sh` from any folder. Its one dependency, a YAML parser, is vendored, so neither needs the network.

## Example

`examples/shop` is a made-up namespace: a LimitRange with default limits, a quota, and the output of a Helm chart with four Deployments, an autoscaler, a CronJob and a migration hook. Every finding below was checked against a real kube-apiserver (see "Tested on").

    $ go run . examples/shop
    quotagap: namespace shop: 1 ResourceQuota, 1 LimitRange, 4 workloads with 7
    pods, 2 Jobs, CronJobs or hooks. 4 problems.
    Objects without a namespace are checked in shop (from the ResourceQuota and
    LimitRange objects in the input; -n changes it).

    REJECTED  examples/shop/app.yaml:39  Deployment/search
      Every pod it creates is refused when it is created:
        spec.containers[1].resources.requests: Invalid value: "300Mi": must be less
        than or equal to memory limit of 256Mi

    STUCK     examples/shop/app.yaml:62  Deployment/worker
      A rolling update can't finish: it must add a pod before removing one (maxSurge
      1, maxUnavailable 0 at 1 replica), and the quota has no room for it. The old
      pods keep running and the rollout waits until it times out.
        exceeded quota: shop-quota, requested: requests.memory=3Gi, used:
        requests.memory=6656Mi, limited: requests.memory=8Gi

    HPA       examples/shop/app.yaml:3  Deployment/api
      HorizontalPodAutoscaler api can scale it to 8 replicas, but the quota stops it
      at 6.
        exceeded quota: shop-quota, requested:
        requests.cpu=500m,requests.memory=512Mi, used:
        requests.cpu=4,requests.memory=8Gi, limited:
        requests.cpu=4,requests.memory=8Gi

    NOROOM    examples/shop/app.yaml:100  CronJob/nightly-report
      Its pods (CronJob) don't fit next to the running workloads: no pod can be
      created.
        exceeded quota: shop-quota, requested: requests.memory=2Gi, used:
        requests.memory=6656Mi, limited: requests.memory=8Gi

    ResourceQuota shop-quota (examples/shop/policy.yaml:19)
      resource        hard steady free
      limits.memory   12Gi 7Gi    5Gi
      pods            20   6      14
      requests.cpu    4    2500m  1500m
      requests.memory 8Gi  6656Mi 1536Mi

The `search` Deployment's exporter container asks for 300Mi of memory and sets no limit, so the LimitRange gives it a 256Mi limit, and a request above its limit is invalid. The other three only show up when something is added on top of the running workloads.

### Healthy manifests stay quiet

`examples/healthy` is the same shop with a memory limit on the exporter and a quota with room for every surge pod, the autoscaler's maximum and the nightly report. `go run` turns every failing exit code into 1, so these use `run.sh` to show the real one:

    $ sh scripts/run.sh -fail examples/healthy; echo "exit $?"
    quotagap: namespace shop: 1 ResourceQuota, 1 LimitRange, 4 workloads with 7
    pods, 2 Jobs, CronJobs or hooks. No problems found.
    Objects without a namespace are checked in shop (from the ResourceQuota and
    LimitRange objects in the input; -n changes it).

    ResourceQuota shop-quota (examples/healthy/policy.yaml:19)
      resource        hard steady  free
      limits.memory   20Gi 11564Mi 8916Mi
      pods            20   7       13
      requests.cpu    8    3050m   4950m
      requests.memory 16Gi 11052Mi 5332Mi
    exit 0

### A real chart

`examples/atlantis` is the atlantis Helm chart 7.9.0 rendered with `initConfig.enabled=true`, next to a quota on memory limits, as in runatlantis/helm-charts issue 633. The first finding is that issue's error, word for word. The second is the chart's `helm test` pod, which has no resources either.

    $ go run . examples/atlantis
    quotagap: namespace ci: 1 ResourceQuota, 0 LimitRanges, 1 workload with 1 pod, 1
    Job, CronJob or hook. 2 problems.
    Objects without a namespace are checked in ci (from the ResourceQuota and
    LimitRange objects in the input; -n changes it).

    REJECTED  examples/atlantis/atlantis.yaml:117  StatefulSet/atlantis
      Every pod it creates is refused when it is created:
        failed quota: compute: must specify limits.memory for: init-config

    REJECTED  examples/atlantis/atlantis.yaml:275  Pod/atlantis-ui-test
      Every pod it creates (helm hook test) is refused when it is created:
        failed quota: compute: must specify limits.memory for: atlantis-ui-test

    ResourceQuota compute (examples/atlantis/quota.yaml:3)
      resource      hard steady free
      limits.memory 4Gi  0      4Gi
      pods          10   0      10

### A namespace that already runs things

Policy taken from a cluster with `kubectl get resourcequota,limitrange -n shop -o yaml` carries `status.used`. With `-used running`, the manifests are treated as an upgrade of what runs now, and only what comes on top is checked. `examples/live/shop-live.yaml` came from a kube-apiserver where the healthy shop runs next to a 3Gi `search-reindex` pod that isn't in the manifests:

    $ go run . -used running examples/healthy/app.yaml examples/live/shop-live.yaml
    quotagap: namespace shop: 1 ResourceQuota, 1 LimitRange, 4 workloads with 7
    pods, 2 Jobs, CronJobs or hooks. 3 problems.
    Objects without a namespace are checked in shop (from the ResourceQuota and
    LimitRange objects in the input; -n changes it).
    Using status.used as the current usage, with the workloads already running
    (-used running).

    STUCK     examples/healthy/app.yaml:40  Deployment/search
      A rolling update can't finish: it must add a pod before removing one (maxSurge
      1, maxUnavailable 0 at 1 replica), and the quota has no room for it. The old
      pods keep running and the rollout waits until it times out.
        exceeded quota: shop-quota, requested: requests.memory=4396Mi, used:
        requests.memory=14124Mi, limited: requests.memory=16Gi

    STUCK     examples/healthy/app.yaml:64  Deployment/worker
      A rolling update can't finish: it must add a pod before removing one (maxSurge
      1, maxUnavailable 0 at 1 replica), and the quota has no room for it. The old
      pods keep running and the rollout waits until it times out.
        exceeded quota: shop-quota, requested: requests.memory=3Gi, used:
        requests.memory=14124Mi, limited: requests.memory=16Gi

    HPA       examples/healthy/app.yaml:4  Deployment/api
      HorizontalPodAutoscaler api can scale it to 8 replicas, but the quota stops it
      at 7.
        exceeded quota: shop-quota, requested: requests.memory=512Mi, used:
        requests.memory=16172Mi, limited: requests.memory=16Gi

    ResourceQuota shop-quota (examples/live/shop-live.yaml:5)
      resource        hard used before steady  free
      limits.memory   20Gi 14636Mi     14636Mi 5844Mi
      pods            20   8           8       12
      requests.cpu    8    3450m       3450m   4550m
      requests.memory 16Gi 14124Mi     14124Mi 2260Mi

### Input it can't trust

A file cut off partway gives no result and exit 3, with or without `-fail`:

    $ sh scripts/run.sh -fail examples/testdata/cut examples/shop/policy.yaml; echo "exit $?"
    quotagap: can't check this input. No result:
      examples/testdata/cut/app.yaml: doesn't end with a newline, so it may have been cut off (helm, kustomize and kubectl always write one)
    exit 3

## Usage

    quotagap [-n NAMESPACE] [-used new|running|ignore] [-nodes N] [-fail] [-json] FILE|DIR|- ...

- Give the rendered manifests and the namespace's ResourceQuota and LimitRange objects as files, directories (every `.yaml`, `.yml` and `.json` below them) or `-` for standard input. `kind: List` output from `kubectl get -o yaml` works.
- Objects without a namespace go to `-n`, or to the namespace of the ResourceQuota and LimitRange objects when they all share one, or to `default`.
- `-used` is required when a ResourceQuota has `status.used`: `running` when the workloads in the manifests already run and are counted in it, `new` to add them on top of it, `ignore` to check the manifests alone.
- `-nodes N` says how many nodes DaemonSets run on. A DaemonSet in a namespace with a quota needs it.
- `-fail` exits 1 when there are findings. NOTE lines never fail the run.
- `-json` prints each namespace's quotas (hard, used before, steady), workloads (pods, surge, pod requests and limits after defaults, what LimitRanger filled in, why pods are refused, how many extra pods fit), the findings and the notes.
- Exit code 2 means bad usage. **Exit code 3 means the input can't be trusted**, with or without `-fail`: an empty, binary or cut-off file, text that isn't YAML or JSON (such as a helm or kubectl error), a document that isn't a Kubernetes object, an object without a name, a LimitRange item that sets nothing, the same object twice, an unreadable quantity, a workload without a pod template or containers, no ResourceQuota or LimitRange, no workloads in their namespace, a custom resource that creates pods, pod-level resources, or a quota scope it doesn't support. It prints why and no result.

## What it reports

| Kind | Effect | Meaning |
|---|---|---|
| REJECTED | no pod starts | Every pod of the workload is refused: a quota's `must specify` (init containers included), a LimitRange min, max or `maxLimitRequestRatio` for containers or the whole pod, or a request above a limit that LimitRange filled in. Also claims outside a PersistentVolumeClaim LimitRange |
| OVERQUOTA | some never created | The workloads, claims, services and object counts together need more than the quota allows |
| STUCK | rollout hangs | A Deployment or DaemonSet rolling update must add a pod first (`maxUnavailable` 0, which is the default for one to three replicas) and the quota has no room for it |
| HPA | stops early | The HorizontalPodAutoscaler's `maxReplicas` doesn't fit; says where the quota stops it |
| NOROOM | Job waits | A Job, a CronJob run or a Helm hook doesn't fit next to the running workloads, or only some of its parallel pods do |

All kinds count for `-fail`. Quota resources it counts: `pods`, `requests.*` and `limits.*` (cpu, memory, ephemeral-storage, extended resources, hugepages), `cpu` and `memory`, `requests.storage`, `persistentvolumeclaims`, per-StorageClass storage and claims, `services`, `services.loadbalancers`, `services.nodeports`, `configmaps`, `secrets` and `count/<resource>` for built-in kinds. Scopes: `Terminating`, `NotTerminating`, `BestEffort`, `NotBestEffort` and `PriorityClass`.

A rollout with no surge room but `maxUnavailable` above 0 still finishes by removing old pods first, so it is reported as a NOTE.

## Limits

- **Admission for quota and LimitRange only.** Node capacity, scheduling, PodSecurity, admission webhooks and policy engines such as Kyverno or Gatekeeper aren't checked.
- **Upgrades where pods grow.** With `-used running`, quotagap assumes the running pods are the size the manifests say. If the new version asks for more, the steady state after the rollout needs more than it shows.
- **Steady state is replicas, or the autoscaler's `minReplicas` if larger.** Terminating pods count against a quota until they are gone, so a real rollout can need more room than the surge alone.
- **One run of a CronJob.** Overlapping runs (`concurrencyPolicy: Allow`) are a NOTE.
- **Not supported yet, refused with exit 3:** pod-level resources (`spec.resources` on the pod), the `CrossNamespacePodAffinity` and `VolumeAttributesClass` scopes, and custom resources that create pods (Argo Rollouts, operators). RuntimeClass overhead isn't counted (a NOTE).
- **Several LimitRanges setting the same default.** The API server's order decides; quotagap uses name order and says so in a NOTE.
- **A file cut exactly at the end of a line** can't be told from a shorter file when what remains is valid YAML. quotagap refuses files that don't end with a newline, objects without a name, kind, pod template, container image, Service ports or HorizontalPodAutoscaler target, and a policy namespace without workloads, which catches most cuts, but a manifest cut after a complete object, or inside the last container after its image, is read as it is.

## FAQ

**What does "failed quota: must specify limits.memory" mean?** The namespace has a ResourceQuota on `limits.memory`, so every container in the pod, init containers included, must set a memory limit, either itself or through a LimitRange default. The pod is refused before it exists, so `kubectl get pods` shows nothing; the error is in the ReplicaSet's or StatefulSet's events.

**Why does my Deployment rollout hang with "exceeded quota"?** A rolling update starts new pods before it stops old ones. With one to three replicas the default `maxUnavailable` (25%) rounds down to 0, so the rollout can't proceed until the quota has room for one more pod. Give the quota that room, set `maxUnavailable: 1`, or use `strategy: Recreate` for a worker that can stop briefly.

**Why is my request "must be less than or equal to memory limit"?** A container that sets a request and no limit gets the LimitRange's default limit. If the request is above that default, the pod is invalid.

**Why doesn't the HPA reach maxReplicas?** The quota decides how many pods can exist. The HPA asks for more replicas, the ReplicaSet can't create them, and its events say `exceeded quota`.

**Does `kubectl apply --dry-run=server` catch this?** Only for objects you apply directly. Pods that controllers create later, surge pods and autoscaled replicas aren't part of a dry run, and LimitRange defaults only apply to pods.

**Does it need cluster access?** No. Give it the policy as a file. If it lives in the cluster, `kubectl get resourcequota,limitrange -n NAMESPACE -o yaml` gets it, with the current usage.

**Is it an MCP server?** No. It's a skill with Go source and a CLI, so Go is all it needs.

## Tested on

- **A real kube-apiserver, as the oracle.** `make oracle` (`scripts/oracle.sh`) downloads the envtest binaries (kube-apiserver, etcd and kubectl v1.37.0, SHA-512 checked), starts an API server with the LimitRanger and ResourceQuota admission plugins, and for 18 cases (14 under `tests/testdata/oracle/` plus `examples/shop`, `healthy`, `atlantis` and `podinfo`) creates the policy and objects, then every pod the workloads would create, then each rollout's surge pods, autoscaler maximum and Job run. It compares which the API server accepts, and its error text, with quotagap's report. All 18 agree on Linux arm64. The cases cover LimitRange defaulting from `max`, default requests, Container and Pod min, max and ratio, request above a defaulted limit, `must specify` with init containers and the `cpu` and `memory` names, steady overflow, surge with percentages and `maxUnavailable` 0, Recreate, HPA, Jobs, CronJobs and hooks, all five scopes, sidecars, StatefulSet claims, a PersistentVolumeClaim LimitRange, per-StorageClass storage, service and object counts, decimal and binary quantities, and a DaemonSet with surge.
- **No controller-manager.** The oracle has no controllers, so the test writes quota status itself and resets `status.used` after each batch of extra pods. The API server's admission is real. Rollouts, the HPA and the Job controller don't run there, so how many extra pods each one creates comes from quotagap's model.
- **`-used running`:** `examples/live/shop-live.yaml` is real `kubectl get` output from that API server with the healthy shop and one more pod running. Creating the surge pods of `worker` and `search` there gave the two errors shown above, and 4 of 5 extra `api` pods were accepted, as reported.
- **Real charts, 2026-12-09:** atlantis 7.9.0 (runatlantis/helm-charts `0d7ce07`) reproduces issue 633's error, and podinfo 7.0.0 (stefanprodan/podinfo `1846c91`) with its autoscaler and Redis stays quiet under a typical team policy. Both renders are in `examples/` with their Apache-2.0 license, and both are oracle cases.
- **Bad input exits 3:** each input of the four examples, with the other one real, replaced by an empty file, binary garbage, its first half, the file cut in its last line, real `helm template` error output, real `kubectl` error output (unauthorized, unknown resource type), an empty `kubectl get` list, the file twice, and the other input instead, with and without `-fail`; plus empty and missing paths, an empty directory, standard input with a helm error, and the cases in "Limits" that are refused. A sweep that cut each example file after every line found the gaps described in "Limits".
- The unit and integration tests pass with Go 1.27.4 (with `-race`) and Go 1.22.12 on Linux arm64.

Not tested: Windows and macOS, Kubernetes versions other than 1.37, a real cluster with controllers, OpenShift's ClusterResourceQuota, a fresh Claude session using the skill, and `go run ...@v0.1.0`, which needs the published tag.

## Contributing

Contributions are welcome, from people and from people working with AI agents. See [CONTRIBUTING.md](CONTRIBUTING.md). Good first issues are [listed here](https://github.com/GillMacedo/quotagap/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22).

### How pull requests work

1. **Open a PR.** Fork the repo, work on a branch, and keep it to one change. Write a title that says what changes for users, because it becomes the changelog line: `feat:` goes under Added and `fix:` under Fixed.
2. **Automatic check.** Code changes need tests, and `make test` must pass. Changes over 30 lines need a linked open issue (`Closes #<number>`), and a PR can have at most 800 changed lines. If something is missing, a comment tells you what to fix.
3. **Review.** Claude reviews each PR automatically. Code PRs also get a security review and are tested in a sandbox. The review then merges the PR or asks for changes, and a small problem may become a follow-up issue instead. A PR with no new commit 14 days after a change request is closed, and you can reopen it. PRs that change CI, agent settings, npm or Python dependencies, vendored code or build files can't be merged this way, and a comment says so. The same goes for anything the security review doesn't clear.
4. **Release.** A merge that changes what users install becomes a new version within about two hours, with a GitHub Release and, if the project has one, its npm package. Docs and CI changes wait for the next release.

## AI disclosure

This project was largely generated with Claude Code and reviewed by its maintainer.

## About me

I'm Giulliano Macedo, and I build developer tools at GoTech Solutions. Follow along or get in touch:

- GitHub: [GillMacedo](https://github.com/GillMacedo)
- LinkedIn: [giulliano](https://www.linkedin.com/in/giulliano/)
- X: [@giumacedo](https://x.com/giumacedo)

If `quotagap` saved you some prompts, a star helps others find it.

---

Built by [Giulliano Macedo](https://github.com/GillMacedo), GoTech Solutions · [LinkedIn](https://www.linkedin.com/in/giulliano/) · [X](https://x.com/giumacedo)
