# 2. The API server decides, through the oracle

Status: accepted, 2026-12-09

LimitRanger and quota admission have details that are easy to get wrong from documentation: a LimitRange with only `max` also sets the default request, `max` is checked against limits only, init containers must satisfy `must specify`, several failing quotas produce one error, and sidecars change pod totals. Each rule in `admit.go` is backed by a case in `tests/testdata/oracle/` that `make oracle` replays on a real kube-apiserver (envtest binaries, pinned and hash-checked), comparing acceptance, the number of extra pods that fit and the error text. quotagap doesn't import Kubernetes code: client-go and the API server packages would bring a large dependency tree into a tool that only reads files, and the oracle checks the behaviour that matters.
