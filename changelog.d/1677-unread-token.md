### Changed

- A call from the control plane to a fleet node carries no bearer token. No
  node read it: a node authenticates the control plane by the client
  certificate of the mutual TLS connection. `NewRemoteACPBackend` refuses a
  network backend without that certificate with
  `RemoteBackendTLSRequiredError`, one with a custom `ConnDialer` included;
  only a backend given an `InProcessListener` needs none. This replaces the
  requirement for a `TokenSource` on such a backend (#1677).

### Removed

- `RemoteTokenSource`, `RemoteACPBackendDeps.TokenSource`,
  `RemoteBackendTokenError`, `ErrRemoteBackendToken` and
  `ErrRemoteBackendNoTokenSource` in `pkg/orchestration` (#1677).
- The control plane's own OAuth2 client for its fleet. The server no longer
  registers it at start, and dispatch to remote nodes no longer depends on
  it. An upgrade deletes nothing an earlier version stored. An operator can
  remove both by hand: the application `quicbaas-orchestrator-daemon-client`
  in the system tenant (`quicbaas iam app list`, then
  `quicbaas iam app delete <client-id>`), and the file
  `orchestrator_daemon_client.json` in the data directory (#1677).
