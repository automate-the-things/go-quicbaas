### Fixed

- Ten compose healthchecks probed `/v1/health/live`, which the REST router does not serve, so those containers never reported healthy; they now call `https://localhost:8080/api/v1/health/live` (the REST listener is TLS-only; the loopback probe skips certificate verification, as the integration compose files do), and `health_paths_test.go` checks every compose healthcheck path against the REST route table and also refuses a plaintext or verifying probe (#2228).
