#!/bin/sh
# Builds quotagap from the Go source in this repository (or installed plugin)
# and runs it with the given arguments from the caller's directory. It needs
# Go 1.22 or newer and nothing else: the one dependency, a YAML parser, is
# vendored, and nothing is downloaded.
set -eu
dir=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d "${TMPDIR:-/tmp}/quotagap.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
(cd "$dir" && GOWORK=off GOFLAGS=-mod=vendor GOPROXY=off GOTOOLCHAIN=local go build -o "$tmp/quotagap" .)
set +e
"$tmp/quotagap" "$@"
code=$?
exit $code
