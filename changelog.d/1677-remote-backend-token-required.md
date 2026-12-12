### Fixed

- A remote orchestration backend that dials the network always carries a
  bearer token source. `NewRemoteACPBackend` refuses one built without a
  `TokenSource` and without a `ConnDialer` with
  `ErrRemoteBackendNoTokenSource`, so no daemon RPC is sent without a bearer;
  only the in-process `ConnDialer` path (embedded agents, tests) may omit it
  (#1677).
