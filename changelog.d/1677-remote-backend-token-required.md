### Fixed

- A remote orchestration backend that dials the network always carries a
  bearer token source. `NewRemoteACPBackend` refuses one built without a
  `TokenSource` with `ErrRemoteBackendNoTokenSource`, so no daemon RPC is
  sent without a bearer. A custom `ConnDialer` is no exemption, even one that
  dials bufconn: only a backend given an `InProcessListener` (embedded agents,
  tests) may omit the token source, and naming both an `InProcessListener` and
  a `ConnDialer` is refused with `ErrRemoteBackendDialerConflict` (#1677).
