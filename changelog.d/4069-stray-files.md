### Removed

- The generated output of the orchestration examples
  (`examples/orchestration/*/output`) is no longer in the repository; each
  example's `run.sh` writes it again (#4069).
- `api/openapi/vector.yaml`, a hand-written document whose paths the server
  does not serve. The vector routes are in the generated
  `api/openapi/quicbaas-v1.yaml` (#4069).

### Changed

- The test of the embedded server's secret registry moves from the module root
  to `pkg/server` (#4069).
