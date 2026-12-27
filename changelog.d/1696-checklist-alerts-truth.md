### Fixed

- The production checklist and `deployments/prometheus/alerts.yml` name only configuration keys, commands, routes, ports and metrics that exist. Alerts on metrics no node emits are removed, `ClusterQuorumLost` no longer fires while a majority is up, and tests hold both files to the code (#1696)
