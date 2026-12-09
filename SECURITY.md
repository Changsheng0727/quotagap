# Security

Report vulnerabilities through [GitHub's private vulnerability reporting](https://github.com/GillMacedo/quotagap/security/advisories/new), not in a public issue.

`quotagap` reads YAML and JSON files and prints a report. It never contacts a cluster, runs no commands and downloads nothing. Please report privately if a crafted file could make it do anything else, such as run code, reach the network, or hang. A wrong or missed finding is a normal bug, unless it makes broken input look clean. If it does, report it privately too. `quotagap` is a diagnostic aid and doesn't enforce anything.
