Add this case to what quotagap reports: $ARGUMENTS

1. Show what the API server does first: add a case under `tests/testdata/oracle/` with the LimitRange or ResourceQuota and the workloads, and run `make oracle`. Write down the exact error text the API server returns.
2. Change `admit.go` (what admission does with one pod) or `check.go` (what the namespace adds up to). Quote the API server's wording in messages.
3. Add unit tests in `quotagap_test.go`, including a version that fits and must stay quiet, and update `tests/examples_test.go` if an example changes.
4. Run `make oracle` again: quotagap's prediction must match the API server for every case.
5. Add the kind to the README table and to `CHANGELOG.md`, then run `make test`.
