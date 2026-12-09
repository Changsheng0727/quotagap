# 3. Unknown is never clean

Status: accepted, 2026-12-09

A tool that says "fits" when it read half a file, a helm error, or the wrong namespace's policy is worse than no tool. quotagap exits 3 with the reason and no result when a file is empty, binary, cut off mid-line or not YAML; when an object has no kind, name, pod template, container image, Service ports or HPA target; when there is no ResourceQuota or LimitRange; when the policy's namespace has no workloads; when a custom resource creates pods; or when a quota uses a scope it doesn't model. When something can't change the answer (RuntimeClass overhead, overlapping CronJob runs, the order of several LimitRanges), it is a NOTE. A file cut exactly at a line end can still look complete; the README says so.
