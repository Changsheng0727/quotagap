# Architecture

    FILE, DIR, - --> load.go: read bytes; refuse empty, binary, no final newline
                     YAML/JSON documents (vendored go.yaml.in/yaml/v3); List items
                     refuse documents that aren't objects or have no name
        --> check.go: objects by namespace (-n, or the policy's namespace, or default)
                     duplicates, unknown pod-creating kinds, missing fields --> exit 3
                     LimitRanges (defaulted as the API server does), ResourceQuotas, HPAs
                     workloads: pods at steady state, surge, maxUnavailable, HPA max, Job parallelism
        --> admit.go: per workload, one pod as the API server sees it
                     Pod defaulting (request = limit), LimitRanger defaults
                     validation (request <= limit), LimitRanger min/max/ratio, quota must-specify
                     pod requests and limits (init containers, sidecars, overhead)
        --> check.go: per quota: used before (status.used with -used) + objects + steady pods
                     OVERQUOTA; then surge (STUCK), HPA max (HPA), Jobs and hooks (NOROOM)
        --> report.go: text and JSON; main.go: flags and exit codes

- **One pod per workload.** Every pod of a workload comes from the same template, so admission is decided once per workload. Rejected workloads add nothing to the steady state.
- **Steady state.** Deployments, StatefulSets and ReplicaSets count `replicas` (1 when unset), or the HPA's `minReplicas` if larger. DaemonSets count `-nodes`. Jobs, CronJob runs and Helm hooks don't count; they are checked on top.
- **Extra pods.** For a rolling update, `maxSurge` and `maxUnavailable` are resolved like the Deployment controller does (surge rounds up, unavailable rounds down, defaults 25%). The number of extra pods that fit is the smallest `free / per-pod` over every matching quota and resource. The "exceeded quota" message is built for the first pod that doesn't fit, with the same fields as the API server's.
- **Quotas.** A pod counts against a quota when every scope matches. Unscoped quotas also count claims (including StatefulSet `volumeClaimTemplates` times replicas), services, node ports, load balancers and `count/<resource>`.
- **Live usage.** With `-used running`, `status.used` is the steady state and only extra pods are added. With `-used new`, the manifests are added to it.
- **The oracle.** `tests/oracle_test.go` replays each case on a real kube-apiserver with LimitRanger and ResourceQuota admission, with no controllers: it writes quota status itself, creates the steady pods, then each batch of extra pods, and resets `status.used` after each batch.
- **Exit codes.** 0 done, 1 with `-fail` when there are findings, 2 usage (including `status.used` without `-used`), 3 any input that can't be trusted.

Key choices are in `decisions/`.
