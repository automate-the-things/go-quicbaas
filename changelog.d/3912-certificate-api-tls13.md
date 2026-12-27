### Removed

- **`min_version` and the `TLSVersion` enum from the certificate API (#3912).**
  `GetTLSConfig` always answers a TLS 1.3 configuration, so the field chose
  nothing. A request that still names `min_version` is refused: gRPC with
  `InvalidArgument`, REST with 400 and MCP with an unknown-argument error; QUIC
  and the Unix socket reach the REST and gRPC servers and are refused the same
  way. The Go SDK drops `GetTLSConfigRequest.MinVersion`, and the JavaScript
  SDK drops `TLSVersion` and `minVersion`; `getTLSConfig` throws a
  `ValidationError` when `minVersion` is set.
