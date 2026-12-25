### Removed

- The registry's `tls.min_version` setting is gone (#3912).

### Fixed

- The fleet node's clients, the deploy preflight and the signal bridge accept
  TLS 1.3 only (#3912). They accepted TLS 1.2.
- A fleet node's event stream does not start, and the signal bridge does not
  connect, when a configured certificate, key or CA file cannot be used
  (#3912). The event stream went on without its client certificate.
- The signal bridge refuses a plaintext go-signal or QuicBaaS address and a
  redirect to plaintext (#3912).
- The signal bridge presents its QuicBaaS certificate to QuicBaaS and no longer
  to the go-signal server (#3912). A go-signal server with a private CA needs
  that CA in the system trust store.
- A fleet node's enrollment stops with an error when the control plane does not
  speak TLS 1.3 (#3912). It is not retried.
