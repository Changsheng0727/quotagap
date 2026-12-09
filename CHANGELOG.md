# Changelog

All notable changes are documented here, in [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) format. This project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.1.0] - 2026-12-09
### Added
- Reads rendered manifests and ResourceQuota and LimitRange objects from files, directories, standard input and `kubectl get -o yaml` lists, without a cluster
- Applies Pod defaulting and LimitRanger defaults, and checks LimitRange min, max and `maxLimitRequestRatio` for containers, pods and claims, requests above limits, and quota `must specify`, with the API server's wording
- Adds up each quota's steady state, with init containers, sidecars, scopes (`Terminating`, `NotTerminating`, `BestEffort`, `NotBestEffort`, `PriorityClass`), claims, services and object counts
- `REJECTED`, `OVERQUOTA`, `STUCK` (rolling updates with no surge room and `maxUnavailable` 0), `HPA` (autoscaler maximum over quota) and `NOROOM` (Jobs, CronJobs and Helm hooks) findings
- `-used running|new|ignore` for quotas with `status.used`, `-nodes` for DaemonSets, `-n`, `-fail` and `-json`
- Exit code 3 for input that can't be trusted
- `scripts/oracle.sh`, which checks the predictions against a real kube-apiserver
- Claude Code plugin with the `checking-namespace-quotas` skill
