### Added

- **Readiness and startup probes gate a service's registration
  (go-quicbaas#3536).** A service whose manifest sets one enters the registry
  at its first ready report, leaves it while it is not ready and returns when
  it is ready again. `httpGet` and `tcpSocket` probes work on the manifest's
  first port. Liveness probes, restart policies and probes of jobs are still
  refused.
