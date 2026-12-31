### Fixed

- The fleet node link uses mutual TLS, as documented. The control plane dials
  a fleet node with its own certificate and the cluster CA, and checks that
  the node's certificate names the identity its registration records before
  it sends any call; `orchestration.NewRemoteACPBackend` returns a
  `*RemoteBackendTLSRequiredError` when given neither a TLS configuration nor
  an in-process dialer. The fleet node's event forwarder likewise requires a
  TLS configuration (`fleet.ErrForwarderTLSRequired`). A node certificate
  issued at enrollment now serves the link as well as authenticating the
  node: it carries both the client and the server extended key usage, and the
  control plane dials with its own server certificate. A node enrolled before
  this change holds a certificate that cannot serve the link; enrol that node
  again to receive one that can (#3651).
