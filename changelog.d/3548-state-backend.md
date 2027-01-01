### Added

- `docs/state-backend/`: how to use the OpenTofu http state backend, its API and its engineering contract (#3548).

### Changed

- State backend: a request without a client certificate the listener verified is refused with 403, a valid bearer token included (#3548).
- `pkg/api/rest`: `MethodLock`, `MethodUnlock`, `StateBackendName` and `StateBackendTenant` are no longer exported (#3548).

### Fixed

- State backend: a stopping node grants no lock once its catalog begins to shut down; it answers 503 (#3548).
- State backend: a state the server's own upload body limit cuts off answers 413 instead of 500, and a request canceled by the server answers 503 (#3548).
- REST: the metrics and console mounts no longer answer LOCK and UNLOCK (#3548).
