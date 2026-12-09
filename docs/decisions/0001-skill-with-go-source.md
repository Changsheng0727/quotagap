# 1. A skill with Go source, not an MCP server

Status: accepted, 2026-12-09

The check reads files and prints a report. An agent can run it from a skill with `scripts/run.sh`, and people and CI jobs can run it with `go run`. An MCP server would add a process and a protocol without giving the agent anything a script can't. The repository root is the plugin, so the installed plugin has `go.mod` and the vendored YAML parser and builds without the network.
