### Fixed

- The Prometheus configurations of the compose stacks scrape `/api/v1/metrics/` over HTTPS as one job, `quicbaas`, which is the job `deployments/prometheus/alerts.yml` selects, and load those rules. The three-node configuration no longer lists a standalone node its stack does not run, and `test/integration/docker-compose.standalone.yml` mounts the files that exist (#4774)
