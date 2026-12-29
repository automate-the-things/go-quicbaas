### Removed

- The certificate API takes no TLS version (#3912). `min_version` and the
  `TLSVersion` enum are gone from REST, gRPC, MCP, the embedded transport and
  the Go and JavaScript SDKs. The configuration returned is TLS 1.3. REST,
  gRPC and MCP refuse a request that still carries the field.
- The registry's `tls.min_version` setting is gone (#3912).

### Fixed

- The fleet node's clients, the deploy preflight and the signal bridge accept
  TLS 1.3 only (#3912). They accepted TLS 1.2.
- A fleet node's event stream does not start, and the signal bridge does not
  connect, when a configured certificate, key or CA file cannot be used
  (#3912). The event stream went on without its client certificate.
