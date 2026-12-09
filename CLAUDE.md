# quotagap

Claude Code skill and Go CLI that reads rendered Kubernetes manifests and a namespace's ResourceQuota and LimitRange objects, without a cluster, and reports pods admission will refuse, quotas the workloads don't fit in, rolling updates that can't get a surge pod, autoscalers the quota stops early, and Jobs or Helm hooks with no room.

## Architecture
The repository root is both the Go module and the Claude Code plugin (`.claude-plugin/`, `skills/checking-namespace-quotas/SKILL.md`, `scripts/run.sh`). `load.go` reads files, directories and standard input with the vendored YAML parser and refuses input it can't trust. `model.go` has the Kubernetes fields it reads. `admit.go` does what the API server does with one pod: Pod defaulting, LimitRanger defaults and checks, the request-not-above-limit rule, quota `must specify`, and pod totals with init containers and sidecars. `check.go` groups objects by namespace, adds up the steady state per quota and checks surge pods, autoscaler maximums and Jobs on top. `report.go` prints text and JSON, `main.go` has flags and exit codes. See `docs/architecture.md`.

## Commands
- `make test`: gofmt, vet, unit tests and integration tests in `tests/` (with `-race`)
- `make oracle`: the predictions against a real kube-apiserver (downloads envtest; needs curl, openssl and network)
- `make lint`: plugin and marketplace validation
- `make demo`: run on the examples

## Conventions
- One dependency, `go.yaml.in/yaml/v3`, vendored. No client-go, no network, no cluster access.
- The API server decides. Every rule and message comes from a case in `tests/testdata/oracle/` that `make oracle` checks against a real kube-apiserver. Don't add a rule from memory or from reading Kubernetes source alone.
- Unknown is never clean: an empty, garbage or cut-off file, error output instead of YAML, no policy, no workloads in the policy's namespace, an unsupported kind or scope exits 3 with no result. Every new input needs tests for empty, garbage, cut-off and error-output versions.
- When quotagap can't count something exactly, it refuses (exit 3) if the count could hide a problem, or adds a NOTE if it can't.
- `examples/healthy` and `examples/podinfo` must stay quiet.
- Exit codes are part of the interface: 0, 1 with `-fail`, 2 usage, 3 untrusted.

## Do and don't
- Do quote the API server's own error text.
- Don't claim a finding on a real chart in the README without checking it against the API server.

## Definition of done
`make test`, `make oracle` and `make lint` pass, and `ROADMAP.md`, `CHANGELOG.md` and docs are updated when relevant.
