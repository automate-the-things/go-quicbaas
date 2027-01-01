### Added

- **A failed service container is restarted as the manifest's `restartPolicy`
  says (go-quicbaas#3536).** `Always`, the default, restarts a container that
  exits or fails its startup or liveness probe; `OnFailure` leaves a service
  down after an exit with code 0; `Never` leaves it down after any failure,
  halted with the reason. The service leaves the registry first and returns
  once it runs again. Only the failed container is replaced, unless its
  sandbox is gone. Liveness probes now run.

### Changed

- A service whose manifest names no `restartPolicy` is restarted when it
  exits; before, it was left halted. Set `restartPolicy` to `Never` to keep
  that (#3536).
