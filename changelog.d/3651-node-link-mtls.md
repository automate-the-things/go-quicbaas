### Fixed

- The fleet node link uses mutual TLS, as documented. The control plane dials
  a fleet node with its own certificate and the cluster CA, and checks that
  the node's certificate names the identity its registration records before
  it sends any call; `orchestration.NewRemoteACPBackend` returns a
  `*RemoteBackendTLSRequiredError` when given neither a TLS configuration nor
  an in-process dialer. The fleet node's event forwarder likewise requires a
  TLS configuration (`fleet.ErrForwarderTLSRequired`) (#3651).
